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
	"time"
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

// removeFromResolvedPubkeyIndex removes all index entries for a txID using the reverse map.
// Must be called under s.mu write lock.
func (s *PacketStore) removeFromResolvedPubkeyIndex(txID int) {
	if !s.useResolvedPathIndex {
		return
	}
	hashes := s.resolvedPubkeyReverse[txID]
	for _, h := range hashes {
		list := s.resolvedPubkeyIndex[h]
		// Remove ALL occurrences of txID (not just the first) to prevent orphans.
		filtered := list[:0]
		for _, id := range list {
			if id != txID {
				filtered = append(filtered, id)
			}
		}
		if len(filtered) == 0 {
			delete(s.resolvedPubkeyIndex, h)
		} else {
			s.resolvedPubkeyIndex[h] = filtered
		}
	}
	delete(s.resolvedPubkeyReverse, txID)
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
	// A substring search with surrounding quotes for exact match — avoids LIKE
	// escape issues. Postgres has no INSTR; strpos is the same function.
	// resolved_path format: ["pubkey1","pubkey2",...]
	needle := `"` + strings.ToLower(pubkey) + `"`
	var count int
	err := s.db.conn.QueryRow(s.db.sqlFor(
		`SELECT COUNT(*) FROM observations WHERE transmission_id = ? AND INSTR(LOWER(resolved_path), ?) > 0`,
		`SELECT COUNT(*) FROM observations WHERE transmission_id = ? AND strpos(LOWER(resolved_path), ?) > 0`),
		txID, needle,
	).Scan(&count)
	if err != nil {
		return true // on error, keep the candidate
	}
	return count > 0
}

// resolvedPathBatchSize bounds the IN lists for resolved path queries.
const resolvedPathBatchSize = 500

// batchIDArgs returns the arguments of an IN list for ids (one batch, not
// empty), padded with the last ID to the next power of two, or to
// resolvedPathBatchSize. A repeated ID selects nothing more, and a list then
// has one of ten lengths, not one of 500. On Postgres every length is
// another statement text, and the driver keeps a prepared statement per text
// on each connection: with all 500 lengths one backend held 45 MB of plans.
func batchIDArgs(ids []int) []any {
	size := 1
	for size < len(ids) {
		size *= 2
	}
	size = max(len(ids), min(size, resolvedPathBatchSize))
	args := make([]any, size)
	for i := range args {
		args[i] = ids[min(i, len(ids)-1)]
	}
	return args
}

// readObservationPathBatch visits stored, non-NULL rows from one chunk.
// A malformed value decodes to nil, as in fetchResolvedPathForObs. Neither
// the store lock nor the LRU lock may be held while querying SQLite.
func (s *PacketStore) readObservationPathBatch(ids []int, visit func(int, []*string)) error {
	args := batchIDArgs(ids)
	s.beforeCacheLoad("resolvedPathBatch")
	rows, err := s.db.conn.Query(`SELECT id, resolved_path FROM observations WHERE id IN (?`+
		strings.Repeat(",?", len(args)-1)+`)`, args...)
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

// resolvedPathReadLogEvery rate-limits the log line of a batch read that
// failed twice: while the database is down, every packet page fails there.
const resolvedPathReadLogEvery = time.Minute

// readResolvedPathBatch runs one batch read of n IDs and, when it fails, once
// more: a pooled connection that died since its last use fails the statement
// sent on it, and the next attempt gets another one. A second failure is
// logged, at most once per resolvedPathReadLogEvery, and returned: the caller
// leaves the batch without paths, as when there is no database. Nothing is
// read row by row instead. With the database down those statements fail too,
// one or two per row: 20,000 for a page of 10,000 packets.
func (s *PacketStore) readResolvedPathBatch(n int, read func() error) error {
	err := read()
	if err == nil {
		return nil
	}
	if err = read(); err == nil {
		return nil
	}
	now := time.Now().UnixNano()
	last := s.resolvedPathReadLogged.Load()
	if (last == 0 || now-last >= int64(resolvedPathReadLogEvery)) && s.resolvedPathReadLogged.CompareAndSwap(last, now) {
		log.Printf("[store] a batch of %d resolved_path lookups failed twice, those packets are served without resolved_path: %v", n, err)
	}
	return err
}

func (s *PacketStore) cachedObservationPath(id int) ([]*string, bool) {
	s.lruMu.RLock()
	rp, ok := s.apiResolvedPathLRU[id]
	s.lruMu.RUnlock()
	return rp, ok
}

// rememberObservationPaths puts the rows one batch read for ids into the
// resolved-path LRU, in the order of ids, as fetchResolvedPathForObs does one
// row at a time. An observation that is missing or whose path is SQL NULL is
// not in paths and is not cached, so a path stored later shows on the next
// request.
func (s *PacketStore) rememberObservationPaths(ids []int, paths map[int][]*string) {
	s.lruMu.Lock()
	for _, id := range ids {
		if rp, ok := paths[id]; ok {
			s.lruPut(id, rp)
		}
	}
	s.lruMu.Unlock()
}

// applyObservationPathMisses reads the exact reports selected for observer
// analytics (#2675), packet detail (#2746) and the packet lists. A missing
// report path must never fall back to a sibling observation of the same
// transmission.
func (s *PacketStore) applyObservationPathMisses(jobs []rpJob) {
	for chunk := range slices.Chunk(jobs, resolvedPathBatchSize) {
		ids := make([]int, len(chunk))
		for i, job := range chunk {
			ids[i] = job.obsID
		}
		paths := make(map[int][]*string, len(chunk))
		err := s.readResolvedPathBatch(len(ids), func() error {
			clear(paths)
			return s.readObservationPathBatch(ids, func(id int, rp []*string) { paths[id] = rp })
		})
		if err != nil {
			continue
		}
		s.rememberObservationPaths(ids, paths)
		for _, job := range chunk {
			if rp := paths[job.obsID]; rp != nil {
				job.m["resolved_path"] = rp
			}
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
// loadFallbackResolvedPaths, batched the same way. The answer is
// bestResolvedPath's. Transmissions with no stored path are absent, and so
// are those of a batch that failed twice (readResolvedPathBatch).
//
// remember also puts the paths that were read into the LRU, as
// bestResolvedPath does, so the next request reads only what is still
// missing. The packet lists ask for it (applyResolvedPaths). /paths does
// not, and leaves the LRU as it found it: one request there can read more
// paths than the LRU holds (lruMaxSize), which would push out what the packet
// pages cached.
// Must be called without s.mu held.
func (s *PacketStore) loadCanonicalResolvedPaths(snapshots map[int][]rpObs, remember bool) map[int][]*string {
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
		read := make(map[int][]*string, len(chunk))
		err := s.readResolvedPathBatch(len(chunk), func() error {
			clear(read)
			return s.readObservationPathBatch(chunk, func(id int, rp []*string) { read[id] = rp })
		})
		if err != nil {
			continue
		}
		if remember {
			s.rememberObservationPaths(chunk, read)
		}
		for _, id := range chunk {
			if rp := read[id]; rp != nil {
				out[longestTx[id]] = rp
			} else {
				fallback = append(fallback, longestTx[id])
			}
		}
	}
	s.loadFallbackResolvedPaths(fallback, snapshots, out, remember)
	return out
}

// loadFallbackResolvedPaths resolves the transmissions whose longest
// observation has no usable stored path: the longest observation that does
// have one, as bestResolvedPath's fallback picks it, read in one query per
// resolvedPathBatchSize transmissions instead of two per transmission. The
// longest observation itself was read by the caller's batch already. remember
// puts the picked paths into the LRU, as bestResolvedPath does. A batch that
// fails twice leaves its transmissions without a path.
func (s *PacketStore) loadFallbackResolvedPaths(txIDs []int, snapshots map[int][]rpObs, out map[int][]*string, remember bool) {
	sort.Ints(txIDs)
	for start := 0; start < len(txIDs); start += resolvedPathBatchSize {
		chunk := txIDs[start:min(start+resolvedPathBatchSize, len(txIDs))]
		var stored map[int]map[int][]*string
		err := s.readResolvedPathBatch(len(chunk), func() (err error) {
			stored, err = s.readStoredPathsOfTransmissions(chunk)
			return err
		})
		if err != nil {
			continue
		}
		var picked map[int][]*string
		var pickedIDs []int
		if remember {
			picked = make(map[int][]*string)
		}
		for _, txID := range chunk {
			rp, obsID := longestStoredResolvedPath(snapshots[txID], stored[txID])
			if rp == nil {
				continue
			}
			out[txID] = rp
			if remember {
				picked[obsID] = rp
				pickedIDs = append(pickedIDs, obsID)
			}
		}
		if remember {
			s.rememberObservationPaths(pickedIDs, picked)
		}
	}
}

// readStoredPathsOfTransmissions returns every stored, non-empty resolved
// path of one batch of transmissions: transmission → observation → path. A
// malformed value decodes to nil.
func (s *PacketStore) readStoredPathsOfTransmissions(txIDs []int) (map[int]map[int][]*string, error) {
	args := batchIDArgs(txIDs)
	s.beforeCacheLoad("resolvedPathBatch")
	rows, err := s.db.conn.Query(`SELECT id, transmission_id, resolved_path FROM observations
		WHERE resolved_path IS NOT NULL AND transmission_id IN (?`+strings.Repeat(",?", len(args)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := make(map[int]map[int][]*string, len(txIDs))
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
	return stored, rows.Err()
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
// using the LRU cache. No request reads paths one by one any more (see
// applyResolvedPaths); the tests compare the batched reads with this.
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
//
// No request calls this per transmission any more: loadCanonicalResolvedPaths
// returns the same path for a whole page, and the tests compare the two.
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
}

func txRPJob(m map[string]interface{}, tx *StoreTx) rpJob {
	return rpJob{m: m, forTx: true, txID: tx.ID, txObs: snapshotRPObs(tx)}
}

func obsRPJob(m map[string]interface{}, obsID int) rpJob {
	return rpJob{m: m, obsID: obsID}
}

// applyResolvedPaths sets "resolved_path" on each job's map: for a
// transmission job the path bestResolvedPath returns, for an observation job
// that observation's own stored path, never a sibling's. What the LRU does
// not hold is read in batches of resolvedPathBatchSize
// (loadCanonicalResolvedPaths, applyObservationPathMisses), not with one or
// two queries per job: a packet without a stored path is never cached, so a
// list page of N such packets ran 2N queries on every request (#2396). A
// batch that fails twice leaves its jobs without a path (readResolvedPathBatch).
// It consumes jobs, the caller's private slice. Must be called without s.mu
// held.
func (s *PacketStore) applyResolvedPaths(jobs []rpJob) {
	if len(jobs) == 0 || s.db == nil || s.db.conn == nil {
		return
	}
	var snapshots map[int][]rpObs
	for _, job := range jobs {
		if job.forTx {
			if snapshots == nil {
				snapshots = make(map[int][]rpObs)
			}
			snapshots[job.txID] = job.txObs
		}
	}
	var canonical map[int][]*string
	if snapshots != nil {
		canonical = s.loadCanonicalResolvedPaths(snapshots, true)
	}
	// Compact the observation misses in place so a fully cached response
	// needs no batch storage. The transmissions come first: their lookups
	// cache paths the observation jobs of the same packets then find.
	misses := jobs[:0]
	for _, job := range jobs {
		if job.forTx {
			if rp := canonical[job.txID]; rp != nil {
				job.m["resolved_path"] = rp
			}
		} else if rp, ok := s.cachedObservationPath(job.obsID); !ok {
			misses = append(misses, job)
		} else if rp != nil {
			job.m["resolved_path"] = rp
		}
	}
	s.applyObservationPathMisses(misses)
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
