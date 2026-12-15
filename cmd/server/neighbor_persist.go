// Package main: read-only neighbor-edges loader.
//
// Per issue #1287 (followup to #1283), cmd/server is the read path: it
// LOADS the in-memory neighbor graph from the SQLite snapshot the
// ingestor maintains, but never writes to it. The previous write-side
// helpers in this file (buildAndPersistEdges, asyncPersistResolvedPaths
// AndEdges, ensure*Column, softDeleteBlacklistedObservers,
// PruneNeighborEdges, openRW) all moved to cmd/ingestor; cmd/ingestor
// owns CREATE/ALTER/INSERT/UPDATE/DELETE on neighbor_edges and the
// observations/resolved_path column.
//
// Server now refreshes its in-memory copy of the graph via the
// recompNeighborGraph slot in analytics_recomputer.go: every 60s it
// re-reads neighbor_edges and atomic-swaps the resulting NeighborGraph
// into s.graph.
package main

import (
	"database/sql"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/meshcore-analyzer/packetpath"
)

// ─── neighbor_edges loader (read-only) ─────────────────────────────────────────

// loadNeighborEdgesFromDB loads all edges from the neighbor_edges table
// and builds an in-memory NeighborGraph. Called on server startup and
// from the recompNeighborGraph background recomputer (#1287).
func loadNeighborEdgesFromDB(conn *sql.DB) *NeighborGraph {
	g := NewNeighborGraph()

	rows, err := conn.Query("SELECT node_a, node_b, count, last_seen FROM neighbor_edges")
	if err != nil {
		log.Printf("[neighbor] failed to load neighbor_edges: %v", err)
		return g
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var a, b string
		var cnt int
		var lastSeen sql.NullString
		if err := rows.Scan(&a, &b, &cnt, &lastSeen); err != nil {
			continue
		}
		ts := time.Time{}
		if lastSeen.Valid {
			ts = parseTimestamp(lastSeen.String)
		}
		key := makeEdgeKey(a, b)
		g.mu.Lock()
		e, exists := g.edges[key]
		if !exists {
			// Persisted snapshot stores only the flat Count — no per-mode
			// breakdown. Synthesize CountsByMode by attributing all Count
			// to the legacy/unknown bucket (0) so the invariant
			// sum(CountsByMode) == Count holds for downstream consumers.
			// Issue #1638 adv-#1: legacy-edge invariant.
			cbm := make(map[int]int)
			if cnt > 0 {
				cbm[0] = cnt
			}
			e = &NeighborEdge{
				NodeA:        key.A,
				NodeB:        key.B,
				Observers:    make(map[string]bool),
				FirstSeen:    ts,
				LastSeen:     ts,
				Count:        cnt,
				CountsByMode: cbm,
			}
			g.edges[key] = e
			g.byNode[key.A] = append(g.byNode[key.A], e)
			g.byNode[key.B] = append(g.byNode[key.B], e)
		} else {
			e.Count += cnt
			if e.CountsByMode == nil {
				e.CountsByMode = make(map[int]int)
			}
			if cnt > 0 {
				e.CountsByMode[0] += cnt
			}
			if ts.After(e.LastSeen) {
				e.LastSeen = ts
			}
		}
		g.mu.Unlock()
		count++
	}

	if count > 0 {
		g.mu.Lock()
		g.builtAt = time.Now()
		g.mu.Unlock()
		log.Printf("[neighbor] loaded %d edges from neighbor_edges table", count)
	}

	return g
}

// neighborEdgesTableExists returns true when neighbor_edges contains at
// least one row. Used by main.go to decide between "load snapshot" and
// "start with empty graph and wait for the ingestor to populate it".
// The table is probed first rather than read and the error taken as absence,
// so a real read failure is not mistaken for a missing table on either
// backend; one row answers "any rows?" without counting them all.
func neighborEdgesTableExists(conn *sql.DB) bool {
	if !tableExists(conn, "neighbor_edges") {
		return false
	}
	var one int
	return conn.QueryRow("SELECT 1 FROM neighbor_edges LIMIT 1").Scan(&one) == nil
}

// ─── resolved_path helpers (read-only / in-memory only) ────────────────────────

// resolvePathForObs maps each relay hop of an observation to the pubkey it
// certainly names (certainHopNode), nil otherwise, under the one-visit rule
// of packetpath.ResolveHops. Under-attribute > mis-attribute (PR #1643).
// Pure compute, does not persist (the ingestor owns writes to
// observations.resolved_path).
func resolvePathForObs(pathJSON string, tx *StoreTx, pm *prefixMap) []*string {
	return resolveCertainHops(parsePathJSON(pathJSON), tx, pm)
}

// resolveCertainHops is resolvePathForObs for an already parsed path of tx.
func resolveCertainHops(hops []string, tx *StoreTx, pm *prefixMap) []*string {
	if len(hops) == 0 || pm == nil {
		return nil
	}
	return packetpath.ResolveHops(hops, advertOriginator(tx), tx.payloadType(), func(hop string) (string, bool) {
		if n := certainHopNode(hop, pm); n != nil {
			return strings.ToLower(n.PublicKey), true
		}
		return "", false
	})
}

// payloadType is tx's payload type, 0 when it or tx is absent.
func (tx *StoreTx) payloadType() byte {
	if tx == nil || tx.PayloadType == nil {
		return 0
	}
	return byte(*tx.PayloadType)
}

// advertOriginator returns the pubkey an advert carries of its sender, "" for
// other payloads: they do not prove theirs, and are not decoded here so they
// stay out of the decode cache.
func advertOriginator(tx *StoreTx) string {
	if tx == nil || tx.PayloadType == nil || *tx.PayloadType != payloadTypeAdvert {
		return ""
	}
	pk, _ := tx.ParsedDecoded()["pubKey"].(string)
	return pk
}

// hopsTransmitted reports whether tx's path lists relays that transmitted it.
// A direct route is the remaining route and TRACE path bytes are SNR values.
func (tx *StoreTx) hopsTransmitted() bool {
	return tx.RouteType != nil && tx.PayloadType != nil &&
		packetpath.PathHopsTransmitted(*tx.RouteType, byte(*tx.PayloadType))
}

// relayLoader resolves the relays of stored observations while loading. It
// looks up each distinct hop once: a load reads millions of observations.
type relayLoader struct {
	pm      *prefixMap
	byHop   map[string]loadedHop
	hops    []string
	skipped int // hops left out although some node matches the prefix
}

type loadedHop struct {
	pk      string // "" when the hop names no node for certain
	matches bool
}

func newRelayLoader(pm *prefixMap) *relayLoader {
	return &relayLoader{pm: pm, byHop: map[string]loadedHop{}}
}

// relays returns the pubkeys of the relays that pathJSON certainly names and
// that transmitted tx: what indexResolvedPathHops credits tx to. Every load
// path and live ingest (transmittingRelays) credit the same relays, so the
// counts per node do not depend on a restart, and a name the ingestor stored
// with the observation earlier is not taken over.
func (l *relayLoader) relays(pathJSON string, tx *StoreTx) []string {
	if l.pm == nil || pathJSON == "" || pathJSON == "[]" || !tx.hopsTransmitted() || tx.noEvidence() {
		return nil
	}
	l.hops = appendPathHops(l.hops[:0], pathJSON)
	return extractResolvedPubkeys(packetpath.ResolveHops(l.hops, advertOriginator(tx), tx.payloadType(), l.node))
}

func (l *relayLoader) node(hop string) (string, bool) {
	h, ok := l.byHop[hop]
	if !ok {
		if n := certainHopNode(hop, l.pm); n != nil {
			h.pk = strings.ToLower(n.PublicKey)
		}
		h.matches = len(l.pm.relayCandidates(hop)) > 0
		l.byHop[strings.Clone(hop)] = h
	}
	if h.pk == "" && h.matches {
		l.skipped++
	}
	return h.pk, h.pk != ""
}

// transmittingRelays returns the pubkeys in resolved, the certain hops of a
// path of tx, when those relays transmitted it.
func transmittingRelays(tx *StoreTx, resolved []*string) []string {
	if !tx.hopsTransmitted() || tx.noEvidence() {
		return nil
	}
	return extractResolvedPubkeys(resolved)
}

// marshalResolvedPath converts []*string to JSON for in-memory caching.
func marshalResolvedPath(rp []*string) string {
	if len(rp) == 0 {
		return ""
	}
	b, err := json.Marshal(rp)
	if err != nil {
		return ""
	}
	return string(b)
}

// unmarshalResolvedPath parses a resolved_path JSON string.
func unmarshalResolvedPath(s string) []*string {
	if s == "" {
		return nil
	}
	var result []*string
	if json.Unmarshal([]byte(s), &result) != nil {
		return nil
	}
	return result
}
