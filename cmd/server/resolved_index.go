package main

// Lock ordering contract (MUST be followed everywhere):
//
//   s.mu  →  s.lruMu   (s.mu is the outer lock, lruMu is the inner lock)
//
// • Never acquire s.lruMu while holding s.mu.
// • fetchResolvedPathForObs takes lruMu independently — callers under s.mu
//   must NOT call it directly; instead collect IDs under s.mu, release, then
//   do LRU ops under lruMu separately.

import (
	"database/sql"
	"hash/fnv"
	"log"
	"slices"
	"sort"
	"strings"

	"github.com/meshcore-analyzer/packetpath"
)

// resolvedPubkeyHash computes a fast 64-bit hash for membership index keying.
// Uses FNV-1a from stdlib — good distribution, no external dependency.
func resolvedPubkeyHash(pk string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(strings.ToLower(pk)))
	return h.Sum64()
}

// addToResolvedPubkeyIndex adds a txID under each resolved pubkey hash.
// Deduplicates both within a single call AND across calls — won't add the
// same (hash, txID) pair twice even when called multiple times for the same tx.
// Must be called under s.mu write lock.
func (s *PacketStore) addToResolvedPubkeyIndex(txID int, resolvedPubkeys []string) {
	if !s.useResolvedPathIndex {
		return
	}
	seen := make(map[uint64]bool, len(resolvedPubkeys))
	for _, pk := range resolvedPubkeys {
		if pk == "" {
			continue
		}
		h := resolvedPubkeyHash(pk)
		if seen[h] {
			continue
		}
		seen[h] = true

		// Cross-call dedup: is (h, txID) already indexed? Checked on the
		// tx's short reverse list, not h's forward list (see txHasResolvedHash).
		if s.txHasResolvedHash(txID, h) {
			continue
		}

		s.resolvedPubkeyIndex[h] = append(s.resolvedPubkeyIndex[h], txID)
		s.resolvedPubkeyReverse[txID] = append(s.resolvedPubkeyReverse[txID], h)
	}
}

// txHasResolvedHash reports whether (h, txID) is in the index. It reads the
// tx's own reverse list (a handful of hashes, one per resolved hop) rather
// than h's forward list, which for a busy repeater holds most txIDs in the
// store. The two maps are only written together (add/remove below), so the
// answers are the same. Must be called under s.mu (read or write).
func (s *PacketStore) txHasResolvedHash(txID int, h uint64) bool {
	for _, x := range s.resolvedPubkeyReverse[txID] {
		if x == h {
			return true
		}
	}
	return false
}

// removeBatchFromResolvedPubkeyIndex removes all index entries of an eviction
// batch in one pass over the affected buckets. Removing the transmissions one
// by one scans a busy relay's bucket once per evicted packet.
// Must be called under s.mu write lock.
func (s *PacketStore) removeBatchFromResolvedPubkeyIndex(txIDs map[int]struct{}) {
	if !s.useResolvedPathIndex {
		return
	}
	affected := make(map[uint64]struct{})
	for txID := range txIDs {
		for _, h := range s.resolvedPubkeyReverse[txID] {
			affected[h] = struct{}{}
		}
		delete(s.resolvedPubkeyReverse, txID)
	}
	for h := range affected {
		list := slices.DeleteFunc(s.resolvedPubkeyIndex[h], func(id int) bool {
			_, evicted := txIDs[id]
			return evicted
		})
		if len(list) == 0 {
			delete(s.resolvedPubkeyIndex, h)
		} else {
			s.resolvedPubkeyIndex[h] = list
		}
	}
}

// removeFromResolvedPubkeyIndex removes all index entries for a txID using the reverse map.
// Must be called under s.mu write lock.
func (s *PacketStore) removeFromResolvedPubkeyIndex(txID int) {
	s.removeBatchFromResolvedPubkeyIndex(map[int]struct{}{txID: {}})
}

// extractResolvedPubkeys extracts all non-nil, non-empty pubkeys from a resolved path.
func extractResolvedPubkeys(rp []*string) []string {
	if len(rp) == 0 {
		return nil
	}
	result := make([]string, 0, len(rp))
	for _, p := range rp {
		if p != nil && *p != "" {
			result = append(result, *p)
		}
	}
	return result
}

// mergeResolvedPubkeys collects unique non-empty pubkeys from multiple resolved paths.
func mergeResolvedPubkeys(paths ...[]*string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, rp := range paths {
		for _, p := range rp {
			if p != nil && *p != "" && !seen[*p] {
				seen[*p] = true
				result = append(result, *p)
			}
		}
	}
	return result
}

// nodeInResolvedPathViaIndex checks whether a transmission is associated with
// a target pubkey using the membership index + collision-safety SQL check.
// Must be called under s.mu RLock at minimum.
func (s *PacketStore) nodeInResolvedPathViaIndex(tx *StoreTx, targetPK string) bool {
	if !s.useResolvedPathIndex {
		// Flag off: can't disambiguate, keep candidate (conservative)
		return true
	}

	// If this tx has no indexed pubkeys at all, we can't disambiguate —
	// keep the candidate (same as old behavior for NULL resolved_path).
	if _, hasReverse := s.resolvedPubkeyReverse[tx.ID]; !hasReverse {
		return true
	}

	if !s.txHasResolvedHash(tx.ID, resolvedPubkeyHash(targetPK)) {
		return false
	}
	// Found in index. Collision-safety: verify with SQL.
	if s.db != nil && s.db.conn != nil {
		return s.confirmResolvedPathContains(tx.ID, targetPK)
	}
	return true // no DB, trust the index
}

// confirmResolvedPathContains verifies an exact pubkey match in resolved_path
// via SQL. This is the collision-safety fallback for the membership index.
func (s *PacketStore) confirmResolvedPathContains(txID int, pubkey string) bool {
	if s.db == nil || s.db.conn == nil {
		return true
	}
	// Use INSTR with surrounding quotes for exact match — avoids LIKE escape issues.
	// resolved_path format: ["pubkey1","pubkey2",...]
	needle := `"` + strings.ToLower(pubkey) + `"`
	var count int
	err := s.db.conn.QueryRow(
		`SELECT COUNT(*) FROM observations WHERE transmission_id = ? AND INSTR(LOWER(resolved_path), ?) > 0`,
		txID, needle,
	).Scan(&count)
	if err != nil {
		return true // on error, keep the candidate
	}
	return count > 0
}

// resolvedPathBatchSize bounds the IN lists for resolved path queries.
const resolvedPathBatchSize = 500

// readObservationPathBatch visits stored, non-NULL rows from one chunk.
// A malformed value decodes to nil, as in fetchResolvedPathForObs. Neither
// the store lock nor the LRU lock may be held while querying SQLite.
func (s *PacketStore) readObservationPathBatch(ids []int, visit func(int, []*string)) error {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	s.beforeCacheLoad("resolvedPathBatch")
	rows, err := s.db.conn.Query(`SELECT id, resolved_path FROM observations WHERE id IN (?`+
		strings.Repeat(",?", len(ids)-1)+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var raw sql.NullString
		if rows.Scan(&id, &raw) == nil && raw.Valid {
			visit(id, unmarshalResolvedPath(raw.String))
		}
	}
	return rows.Err()
}

func (s *PacketStore) cachedObservationPath(id int) ([]*string, bool) {
	s.lruMu.RLock()
	rp, ok := s.apiResolvedPathLRU[id]
	s.lruMu.RUnlock()
	return rp, ok
}

// applyObservationPathMisses reads the exact reports selected for observer
// analytics (#2675) and packet detail (#2746). A missing report path must
// never fall back to a sibling observation of the same transmission.
func (s *PacketStore) applyObservationPathMisses(jobs []rpJob) {
	for chunk := range slices.Chunk(jobs, resolvedPathBatchSize) {
		ids := make([]int, len(chunk))
		for i, job := range chunk {
			ids[i] = job.obsID
		}
		paths := make(map[int][]*string, len(chunk))
		err := s.readObservationPathBatch(ids, func(id int, rp []*string) { paths[id] = rp })
		if err != nil {
			s.applyResolvedPaths(chunk)
			continue
		}
		// Insert in report order. Missing rows and SQL NULL may resolve later.
		s.lruMu.Lock()
		for _, id := range ids {
			if rp, ok := paths[id]; ok {
				s.lruPut(id, rp)
			}
		}
		s.lruMu.Unlock()
		for _, job := range chunk {
			s.setJobPath(job, paths[job.obsID])
		}
	}
}

// loadCanonicalResolvedPaths returns, per transmission in snapshots, the
// resolved path bestResolvedPath returns, without bestResolvedPath's one or
// two queries per transmission (#2146). It takes the path of each
// transmission's longest observation from the resolved-path LRU, as
// bestResolvedPath does, and reads the rest in one query per
// resolvedPathBatchSize transmissions. A transmission whose longest
// observation has no usable stored path goes through
// loadFallbackResolvedPaths, batched the same way; one whose batch failed goes
// through bestResolvedPath itself. Either way the answer is bestResolvedPath's.
// Transmissions with no stored path are absent.
// Must be called without s.mu held.
func (s *PacketStore) loadCanonicalResolvedPaths(snapshots map[int][]rpObs) map[int][]*string {
	out := make(map[int][]*string, len(snapshots))
	longestTx := make(map[int]int, len(snapshots)) // longest observation ID → transmission ID
	var fallback []int
	for txID, observations := range snapshots {
		if len(observations) == 0 {
			continue
		}
		longest, longestLen := observations[0].id, pathLen(observations[0].pathJSON)
		for _, o := range observations[1:] {
			if l := pathLen(o.pathJSON); l > longestLen {
				longest, longestLen = o.id, l
			}
		}
		longestTx[longest] = txID
	}
	if s.db == nil || s.db.conn == nil {
		return out
	}
	// The LRU first, as bestResolvedPath does, so /paths shows the same path
	// as the packets page for an observation that page already cached.
	ids := make([]int, 0, len(longestTx))
	s.lruMu.RLock()
	for id, txID := range longestTx {
		if rp, ok := s.apiResolvedPathLRU[id]; ok && rp != nil {
			out[txID] = rp
			continue
		}
		ids = append(ids, id)
	}
	s.lruMu.RUnlock()
	sort.Ints(ids)
	for start := 0; start < len(ids); start += resolvedPathBatchSize {
		chunk := ids[start:min(start+resolvedPathBatchSize, len(ids))]
		err := s.readObservationPathBatch(chunk, func(id int, rp []*string) {
			if rp != nil {
				out[longestTx[id]] = rp
			}
		})
		if err != nil {
			for _, id := range chunk {
				txID := longestTx[id]
				if rp := s.bestResolvedPath(txID, snapshots[txID]); rp != nil {
					out[txID] = rp
				}
			}
			continue
		}
		for _, id := range chunk {
			if _, ok := out[longestTx[id]]; !ok {
				fallback = append(fallback, longestTx[id])
			}
		}
	}
	s.loadFallbackResolvedPaths(fallback, snapshots, out)
	return out
}

// loadFallbackResolvedPaths resolves the transmissions whose longest
// observation has no usable stored path: the longest observation that does
// have one, as bestResolvedPath's fallback picks it, read in one query per
// resolvedPathBatchSize transmissions instead of two per transmission. The
// longest observation itself was read by the caller's batch already. A batch
// that fails goes through bestResolvedPath per transmission.
func (s *PacketStore) loadFallbackResolvedPaths(txIDs []int, snapshots map[int][]rpObs, out map[int][]*string) {
	sort.Ints(txIDs)
	for start := 0; start < len(txIDs); start += resolvedPathBatchSize {
		chunk := txIDs[start:min(start+resolvedPathBatchSize, len(txIDs))]
		args := make([]interface{}, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		s.beforeCacheLoad("resolvedPathBatch")
		rows, err := s.db.conn.Query(`SELECT id, transmission_id, resolved_path FROM observations
			WHERE resolved_path IS NOT NULL AND transmission_id IN (?`+strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			for _, txID := range chunk {
				if rp := s.bestResolvedPath(txID, snapshots[txID]); rp != nil {
					out[txID] = rp
				}
			}
			continue
		}
		stored := make(map[int]map[int][]*string, len(chunk)) // tx → observation → path
		for rows.Next() {
			var obsID, txID int
			var raw sql.NullString
			if rows.Scan(&obsID, &txID, &raw) != nil || !raw.Valid || raw.String == "" {
				continue
			}
			if stored[txID] == nil {
				stored[txID] = make(map[int][]*string)
			}
			stored[txID][obsID] = unmarshalResolvedPath(raw.String)
		}
		rows.Close()
		for _, txID := range chunk {
			rp, obsID := longestStoredResolvedPath(snapshots[txID], stored[txID])
			if rp == nil {
				continue
			}
			out[txID] = rp
			s.lruMu.Lock()
			s.lruPut(obsID, rp)
			s.lruMu.Unlock()
		}
	}
}

// longestStoredResolvedPath picks, among observations, the one with the
// longest path_json that has a stored resolved path in rpMap; the first in
// snapshot order wins a tie. Returns that path and its observation ID.
func longestStoredResolvedPath(observations []rpObs, rpMap map[int][]*string) ([]*string, int) {
	var bestRP []*string
	bestObsID, bestLen := 0, -1
	for _, obs := range observations {
		rp, ok := rpMap[obs.id]
		if !ok || rp == nil {
			continue
		}
		if l := pathLen(obs.pathJSON); l > bestLen {
			bestLen, bestRP, bestObsID = l, rp, obs.id
		}
	}
	return bestRP, bestObsID
}

// fetchResolvedPathsForTx fetches resolved_path from SQLite for all observations
// of a transmission. Used for on-demand API responses and eviction cleanup.
func (s *PacketStore) fetchResolvedPathsForTx(txID int) map[int][]*string {
	if s.db == nil || s.db.conn == nil {
		return nil
	}
	s.beforeCacheLoad("resolvedPath")
	rows, err := s.db.conn.Query(
		`SELECT id, resolved_path FROM observations WHERE transmission_id = ? AND resolved_path IS NOT NULL`,
		txID,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	result := make(map[int][]*string)
	for rows.Next() {
		var obsID int
		var rpJSON sql.NullString
		if err := rows.Scan(&obsID, &rpJSON); err != nil {
			continue
		}
		if rpJSON.Valid && rpJSON.String != "" {
			result[obsID] = unmarshalResolvedPath(rpJSON.String)
		}
	}
	return result
}

// fetchResolvedPathForObs fetches resolved_path for a single observation,
// using the LRU cache.
func (s *PacketStore) fetchResolvedPathForObs(obsID int) []*string {
	if s.db == nil || s.db.conn == nil {
		return nil
	}

	if entry, ok := s.cachedObservationPath(obsID); ok {
		return entry
	}

	s.beforeCacheLoad("resolvedPath")
	var rpJSON sql.NullString
	err := s.db.conn.QueryRow(
		`SELECT resolved_path FROM observations WHERE id = ?`, obsID,
	).Scan(&rpJSON)
	if err != nil || !rpJSON.Valid {
		return nil
	}
	rp := unmarshalResolvedPath(rpJSON.String)

	// Store in LRU
	s.lruMu.Lock()
	s.lruPut(obsID, rp)
	s.lruMu.Unlock()

	return rp
}

// rpObs is the part of an observation that the best-resolved-path pick
// needs, copied while s.mu is held. The path is kept as its JSON string and
// parsed by bestResolvedPath, so the parse runs after s.mu is released.
type rpObs struct {
	id       int
	pathJSON string
}

// snapshotRPObs copies what bestResolvedPath needs from tx. Caller holds s.mu.
func snapshotRPObs(tx *StoreTx) []rpObs {
	out := make([]rpObs, len(tx.Observations))
	for i, o := range tx.Observations {
		out[i] = rpObs{id: o.ID, pathJSON: o.PathJSON}
	}
	return out
}

// bestResolvedPath returns the best observation's resolved_path for a tx,
// given a snapshot of its observations (snapshotRPObs), so it runs without
// s.mu.
//
// "Best" = the longest path_json among observations that actually have a stored
// resolved_path. Earlier versions picked the longest-path obs unconditionally
// and queried SQL for that single ID — if the longest-path obs had NULL
// resolved_path while a shorter sibling had one, the call returned nil and
// callers (e.g. /api/nodes/{pk}/health.recentPackets) lost the field. Fixes
// #810 by checking all observations and falling back to the longest sibling
// that has a stored path.
func (s *PacketStore) bestResolvedPath(txID int, observations []rpObs) []*string {
	if len(observations) == 0 {
		return nil
	}
	lens := make([]int, len(observations))
	for i, obs := range observations {
		lens[i] = pathLen(obs.pathJSON)
	}
	// Fast path: try the longest-path obs first via the LRU/SQL helper.
	longest := 0
	for i := 1; i < len(observations); i++ {
		if lens[i] > lens[longest] {
			longest = i
		}
	}
	if rp := s.fetchResolvedPathForObs(observations[longest].id); rp != nil {
		return rp
	}
	// Fallback: longest-path obs has no stored resolved_path. Query all
	// observations for this tx and pick the one with the longest path_json
	// that actually has a stored resolved_path.
	rpMap := s.fetchResolvedPathsForTx(txID)
	if len(rpMap) == 0 {
		return nil
	}
	bestRP, bestObsID := longestStoredResolvedPath(observations, rpMap)
	// Populate LRU so repeat lookups for this tx don't re-issue the multi-row
	// SQL fallback (e.g. dashboard polling /api/nodes/{pk}/health).
	if bestRP != nil && bestObsID != 0 {
		s.lruMu.Lock()
		s.lruPut(bestObsID, bestRP)
		s.lruMu.Unlock()
	}
	return bestRP
}

// rpJob is one resolved_path lookup for a response map. Collect jobs under
// s.mu and run them after releasing it so SQL never waits for a pool
// connection while the store lock is held (#2146).
type rpJob struct {
	m map[string]interface{}
	// forTx picks the best observation of transmission txID from txObs;
	// otherwise the job looks up observation obsID.
	forTx bool
	txID  int
	txObs []rpObs
	obsID int

	// What setJobPath resolves when nothing is stored: tx and, for an
	// observation, its path_json.
	tx       *StoreTx
	pathJSON string
}

func txRPJob(m map[string]interface{}, tx *StoreTx) rpJob {
	return rpJob{m: m, forTx: true, txID: tx.ID, txObs: snapshotRPObs(tx), tx: tx}
}

func obsRPJob(m map[string]interface{}, obs *StoreObs, tx *StoreTx) rpJob {
	return rpJob{m: m, obsID: obs.ID, tx: tx, pathJSON: obs.PathJSON}
}

// storesCompact reports whether the ingestor leaves observation payloads and
// resolved paths to us (db.compactStorage).
func (s *PacketStore) storesCompact() bool { return s.db != nil && s.db.compactStorage }

// obsFrameRaw returns the wire frame of an observation, reconstructing the
// payload from txRaw only when db.compactStorage is enabled so truncated frames
// in normal databases are never synthesized into valid ones.
func (s *PacketStore) obsFrameRaw(obsRaw, txRaw string) string {
	if s.storesCompact() {
		return packetpath.ReconstructRawHex(obsRaw, txRaw)
	}
	return obsRaw
}

// setJobPath puts the stored path of a job into its map. With db.compactStorage
// the ingestor stores none: the path is then resolved from its hops, by the
// rule live packets are resolved by (resolveCertainHops), so it names the nodes
// known now rather than those known at reception. Call without s.mu held.
func (s *PacketStore) setJobPath(j rpJob, stored []*string) {
	rp := stored
	if rp == nil && s.storesCompact() {
		rp = s.resolveJobPath(j)
	}
	if rp != nil {
		j.m["resolved_path"] = rp
	}
}

func (s *PacketStore) resolveJobPath(j rpJob) []*string {
	_, pm := s.getCachedNodesAndPM()
	if j.forTx {
		return resolveBestPath(j.txObs, j.tx, pm)
	}
	return resolveNamedPath(j.pathJSON, j.tx, pm)
}

// resolveNamedPath is resolvePathForObs, nil when it names no hop at all: the
// ingestor stores no such path either.
func resolveNamedPath(pathJSON string, tx *StoreTx, pm *prefixMap) []*string {
	rp := resolvePathForObs(pathJSON, tx, pm)
	if !slices.ContainsFunc(rp, func(pk *string) bool { return pk != nil }) {
		return nil
	}
	return rp
}

// resolveBestPath is bestResolvedPath for observations without stored paths:
// the longest path that names a hop, the first one of equals.
func resolveBestPath(observations []rpObs, tx *StoreTx, pm *prefixMap) []*string {
	var best []*string
	bestLen := -1
	for _, o := range observations {
		if l := pathLen(o.pathJSON); l > bestLen {
			if rp := resolveNamedPath(o.pathJSON, tx, pm); rp != nil {
				best, bestLen = rp, l
			}
		}
	}
	return best
}

// applyPacketDetailPaths consumes one packet's private job slice after s.mu
// is released. Only the optional first job may fall back to a sibling's path.
func (s *PacketStore) applyPacketDetailPaths(jobs []rpJob) {
	if len(jobs) == 0 || s.db == nil || s.db.conn == nil {
		return
	}
	if jobs[0].forTx {
		s.applyResolvedPaths(jobs[:1])
		jobs = jobs[1:]
	}
	if len(jobs) <= 2 {
		s.applyResolvedPaths(jobs)
		return
	}

	// Compact misses in place so a fully cached response needs no batch storage.
	misses := jobs[:0]
	for _, job := range jobs {
		if rp, ok := s.cachedObservationPath(job.obsID); !ok {
			misses = append(misses, job)
		} else {
			s.setJobPath(job, rp)
		}
	}
	s.applyObservationPathMisses(misses)
}

// applyResolvedPaths sets "resolved_path" on each job's map. Must be called
// without s.mu held. A page of packets takes one query per
// resolvedPathBatchSize transmissions instead of one or two per packet.
func (s *PacketStore) applyResolvedPaths(jobs []rpJob) {
	var canonical map[int][]*string
	if len(jobs) > 1 && s.db != nil && s.db.conn != nil {
		snapshots := make(map[int][]rpObs, len(jobs))
		for _, j := range jobs {
			if j.forTx {
				snapshots[j.txID] = j.txObs
			}
		}
		if len(snapshots) > 1 {
			canonical = s.loadCanonicalResolvedPaths(snapshots)
		}
	}
	for _, j := range jobs {
		var rp []*string
		switch {
		case !j.forTx:
			rp = s.fetchResolvedPathForObs(j.obsID)
		case canonical != nil:
			rp = canonical[j.txID]
		default:
			rp = s.bestResolvedPath(j.txID, j.txObs)
		}
		s.setJobPath(j, rp)
	}
}

// --- Simple LRU cache for resolved paths ---

const lruMaxSize = 10000

// lruPut adds an entry. Must be called under s.lruMu write lock.
func (s *PacketStore) lruPut(obsID int, rp []*string) {
	if s.apiResolvedPathLRU == nil {
		return
	}
	if _, exists := s.apiResolvedPathLRU[obsID]; exists {
		return
	}
	// Compact lruOrder if stale entries exceed 50% of capacity.
	// This prevents effective capacity degradation after bulk deletions.
	if len(s.lruOrder) >= lruMaxSize && len(s.apiResolvedPathLRU) < lruMaxSize/2 {
		compacted := make([]int, 0, len(s.apiResolvedPathLRU))
		for _, id := range s.lruOrder {
			if _, ok := s.apiResolvedPathLRU[id]; ok {
				compacted = append(compacted, id)
			}
		}
		s.lruOrder = compacted
	}
	if len(s.lruOrder) >= lruMaxSize {
		// Evict oldest, skipping stale entries
		for len(s.lruOrder) > 0 {
			evictID := s.lruOrder[0]
			s.lruOrder = s.lruOrder[1:]
			if _, ok := s.apiResolvedPathLRU[evictID]; ok {
				delete(s.apiResolvedPathLRU, evictID)
				break
			}
			// stale entry — skip and continue
		}
	}
	s.apiResolvedPathLRU[obsID] = rp
	s.lruOrder = append(s.lruOrder, obsID)
}

// lruDelete removes an entry. Must be called under s.lruMu write lock.
func (s *PacketStore) lruDelete(obsID int) {
	if s.apiResolvedPathLRU == nil {
		return
	}
	delete(s.apiResolvedPathLRU, obsID)
	// Don't scan lruOrder — eviction handles stale entries naturally.
}

// initResolvedPathIndex initializes the resolved path index data structures.
func (s *PacketStore) initResolvedPathIndex() {
	s.resolvedPubkeyIndex = make(map[uint64][]int, 4096)
	s.resolvedPubkeyReverse = make(map[int][]uint64, 4096)
	s.apiResolvedPathLRU = make(map[int][]*string, lruMaxSize)
	s.lruOrder = make([]int, 0, lruMaxSize)
}

// CompactResolvedPubkeyIndex reclaims memory from the resolved pubkey index maps
// after eviction. It removes empty forward-index entries (shouldn't exist if
// removeFromResolvedPubkeyIndex is correct, but defense in depth) and clips
// oversized slice backing arrays where cap > 2*len.
// Must be called under s.mu write lock.
func (s *PacketStore) CompactResolvedPubkeyIndex() {
	if !s.useResolvedPathIndex {
		return
	}
	for h, ids := range s.resolvedPubkeyIndex {
		if len(ids) == 0 {
			delete(s.resolvedPubkeyIndex, h)
			continue
		}
		// Clip oversized backing arrays: if cap > 2*len, reallocate.
		if cap(ids) > 2*len(ids)+8 {
			clipped := make([]int, len(ids))
			copy(clipped, ids)
			s.resolvedPubkeyIndex[h] = clipped
		}
	}
	for txID, hashes := range s.resolvedPubkeyReverse {
		if len(hashes) == 0 {
			delete(s.resolvedPubkeyReverse, txID)
			continue
		}
		if cap(hashes) > 2*len(hashes)+8 {
			clipped := make([]uint64, len(hashes))
			copy(clipped, hashes)
			s.resolvedPubkeyReverse[txID] = clipped
		}
	}
}

// defaultMaxResolvedPubkeyIndexEntries is the default hard cap for the forward
// index. When exceeded, a warning is logged. No auto-eviction — that's the
// eviction ticker's job.
const defaultMaxResolvedPubkeyIndexEntries = 5_000_000

// CheckResolvedPubkeyIndexSize logs a warning if the resolved pubkey forward
// index exceeds the configured maximum entries. Must be called under s.mu
// read lock at minimum.
func (s *PacketStore) CheckResolvedPubkeyIndexSize() {
	if !s.useResolvedPathIndex {
		return
	}
	maxEntries := s.maxResolvedPubkeyIndexEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxResolvedPubkeyIndexEntries
	}
	fwdLen := len(s.resolvedPubkeyIndex)
	revLen := len(s.resolvedPubkeyReverse)
	if fwdLen > maxEntries || revLen > maxEntries {
		log.Printf("[store] WARNING: resolvedPubkeyIndex size exceeds limit — forward=%d reverse=%d limit=%d",
			fwdLen, revLen, maxEntries)
	}
}
