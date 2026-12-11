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
func neighborEdgesTableExists(conn *sql.DB) bool {
	var cnt int
	err := conn.QueryRow("SELECT COUNT(*) FROM neighbor_edges").Scan(&cnt)
	if err != nil {
		return false
	}
	return cnt > 0
}

// ─── resolved_path helpers (read-only / in-memory only) ────────────────────────

// resolvePathForObs maps each relay hop of an observation to the pubkey it
// certainly names (certainHopNode), nil otherwise, under the one-visit rule
// of packetpath.ResolveHops. Live ingest and cold load share it, so a restart
// does not change which packets a node is credited with. Under-attribute >
// mis-attribute (PR #1643).
//
// skipped, when not nil, counts the hops left nil although some node matches
// the prefix; the loaders log the total. Pure compute, does not persist (the
// ingestor owns writes to observations.resolved_path).
func resolvePathForObs(pathJSON string, tx *StoreTx, pm *prefixMap, skipped *int) []*string {
	return resolveCertainHops(parsePathJSON(pathJSON), tx, pm, skipped)
}

// resolveCertainHops is resolvePathForObs for an already parsed path of tx.
func resolveCertainHops(hops []string, tx *StoreTx, pm *prefixMap, skipped *int) []*string {
	if len(hops) == 0 || pm == nil {
		return nil
	}
	var payloadType byte
	if tx != nil && tx.PayloadType != nil {
		payloadType = byte(*tx.PayloadType)
	}
	return packetpath.ResolveHops(hops, advertOriginator(tx), payloadType, func(hop string) (string, bool) {
		if n := certainHopNode(hop, pm); n != nil {
			return strings.ToLower(n.PublicKey), true
		}
		if skipped != nil && len(pm.relayCandidates(hop)) > 0 {
			*skipped++
		}
		return "", false
	})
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

// resolvedPubkeysFromJSON returns the non-empty pubkeys of a resolved_path
// JSON array, exactly extractResolvedPubkeys(unmarshalResolvedPath(s)). The
// bulk loaders call it for most observations; the usual array of plain
// strings and nulls is read in place, one string per pubkey, instead of
// decoding a string and a pointer per hop. Anything else is decoded.
//
// Pubkeys go through internStr: relays repeat across nearly every
// observation, so a pubkey seen before costs no allocation. Interned keys
// live for the process, evicted nodes' keys included; the table is bounded
// (internMax), and past it a pubkey is returned uninterned.
func resolvedPubkeysFromJSON(s string) []string {
	if s == "" {
		return nil
	}
	if out, ok := scanResolvedPath(s); ok {
		return out
	}
	return extractResolvedPubkeys(unmarshalResolvedPath(s))
}

// scanResolvedPath reads s as a JSON array of escape-free strings and nulls
// with JSON whitespace between tokens. ok is false for anything else.
func scanResolvedPath(s string) (out []string, ok bool) {
	i := 0
	ws := func() {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
	}
	ws()
	if i >= len(s) {
		return nil, false
	}
	if strings.HasPrefix(s[i:], "null") {
		// unmarshalResolvedPath gives nil for a bare null.
		i += 4
		ws()
		return nil, i == len(s)
	}
	if s[i] != '[' {
		return nil, false
	}
	i++
	ws()
	if i < len(s) && s[i] == ']' {
		i++
		ws()
		return nil, i == len(s)
	}
	for {
		switch {
		case i < len(s) && s[i] == '"':
			i++
			start := i
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' || s[i] < 0x20 || s[i] >= 0x80 {
					return nil, false
				}
				i++
			}
			if i >= len(s) {
				return nil, false
			}
			if i > start {
				if out == nil {
					out = make([]string, 0, 8)
				}
				out = append(out, internStr(s[start:i]))
			}
			i++
		case strings.HasPrefix(s[i:], "null"):
			i += 4
		default:
			return nil, false
		}
		ws()
		if i >= len(s) {
			return nil, false
		}
		switch s[i] {
		case ',':
			i++
			ws()
		case ']':
			i++
			ws()
			if i != len(s) {
				return nil, false
			}
			if out == nil {
				out = []string{}
			}
			return out, true
		default:
			return nil, false
		}
	}
}
