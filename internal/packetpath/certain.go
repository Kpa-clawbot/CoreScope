package packetpath

import (
	"strings"
	"time"
)

// ResolveHops maps each hop of one path to the node it names, nil where node
// reports none. The server and the ingestor share it, so a path resolves the
// same from live ingest, from storage and after a restart.
//
// node must return a lower-case pubkey only when the hop can be no other
// known node. On top of that a packet does not revisit a node: a hop naming
// the originator (from, "" when unknown) or an earlier hop is nil. A TRACE
// route may revisit (PathMayRevisit, #2520), except for the previous hop: a
// radio does not hear its own transmission.
func ResolveHops(hops []string, from string, payloadType byte, node func(hop string) (string, bool)) []*string {
	if len(hops) == 0 {
		return nil
	}
	out := make([]*string, len(hops))
	first := 0 // earliest hop that still excludes a revisit
	from = strings.ToLower(from)
	revisit := PathMayRevisit(payloadType)
	for i, hop := range hops {
		if revisit && i > 0 {
			first, from = i-1, ""
		}
		pk, ok := node(hop)
		if !ok || pk == from || contains(out[first:i], pk) {
			continue
		}
		out[i] = &pk
	}
	return out
}

// contains scans linearly: a path has at most 64 hops (firmware path_len).
func contains(path []*string, pk string) bool {
	for _, p := range path {
		if p != nil && *p == pk {
			return true
		}
	}
	return false
}

// CanAppearInPath reports whether a node of this role forwards packets and so
// can be a path hop: repeaters and room servers. Companions and sensors
// originate but do not relay.
func CanAppearInPath(role string) bool {
	r := strings.ToLower(role)
	return strings.Contains(r, "repeater") || strings.Contains(r, "room_server") || r == "room"
}

// RetiredRelayWindow is how long after it was last heard a relay in
// inactive_nodes still makes its prefix uncertain: it may be out of range of
// the observers and still relay. It counts from the last reception, not from
// the move, so with retention.nodeDays at 14 or more nothing is blocked here;
// the silent node then stays a candidate in nodes for that long instead.
// Without a limit a table of every relay ever heard would in time share most
// prefixes: on a network with 1,857 relays and 7,723 retired ones it cost 12%
// of the multibyte hops their name, 0.3% within this window.
const RetiredRelayWindow = 14 * 24 * time.Hour

// RetiredRelayCutoff is the oldest inactive_nodes.last_seen that still
// counts at now, in the column's RFC3339 UTC text form.
func RetiredRelayCutoff(now time.Time) string {
	return now.Add(-RetiredRelayWindow).UTC().Format(time.RFC3339)
}
