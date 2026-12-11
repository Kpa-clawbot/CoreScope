package main

import "github.com/meshcore-analyzer/packetpath"

// resolveCertainPath maps each relay hop to the one node its prefix can only
// mean, for observations.resolved_path: resolvePrefix (one candidate in idx,
// at least pathTrust.minHashBytesForMapping bytes) under the one-visit rule
// the server applies too (packetpath.ResolveHops). Anything else is nil.
// Choosing among colliding prefixes by neighbour adjacency (#1560) stored a
// guess as if it were known.
func resolveCertainPath(hops []string, fromPubkey string, idx prefixIndex, trust *packetpath.TrustConfig, payloadType byte) []*string {
	return packetpath.ResolveHops(hops, fromPubkey, payloadType, func(hop string) (string, bool) {
		return resolvePrefix(idx, hop, trust)
	})
}
