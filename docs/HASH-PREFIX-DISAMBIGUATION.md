# Path hops and node names

A MeshCore path lists the relays of a packet by a prefix of their public key: 1, 2 or 3 bytes per hop, set by the sender (`firmware/docs/packet_format.md`). A 1-byte prefix has 256 values, so in a larger mesh several relays share one. The packet itself does not say which of them it was.

CoreScope gives a hop a name only when it is certain which node it is. Any other hop stays a hex prefix.

## When a hop is certain

All of these hold:

1. **One relay has the prefix.** Only repeaters and room servers count, since no other role relays.
2. **No relay that retired in the last 14 days has it either** (server only, see below).
3. **The prefix is long enough**: at least `pathTrust.minHashBytesForMapping` bytes (default 2). A relay that never sent an advert is unknown to CoreScope, so "one known relay" proves little for a 1-byte prefix. Set it to 1 only on a small mesh that runs on 1-byte hashes and where every relay is known, in the server and the ingestor config alike.
4. **The path does not name the node twice.** A node forwards a packet once, so a second hop with its prefix is another node, and so is a hop with the prefix of the sender. A TRACE route is the exception: it may come back through a node, though never at the next hop.

Distance, region and neighbour links never name a hop.

## Where the rule lives

| Code | Use |
|------|-----|
| `packetpath.ResolveHops` (`internal/packetpath`) | the ingestor, for `observations.resolved_path` |
| `certainHopNode` (`cmd/server`) | analytics and `GET /api/resolve-hops` |
| `HopResolver.resolvePath` (`public/hop-resolver.js`) | every path in the UI |

The UI applies rules 1, 3 and 4 to the full node list. When an observation comes with a `resolved_path`, a hop needs a name there too, because the server also knows the retired relays. It never adds a name: rows stored before the ingestor had this rule can hold a guess.

So the UI can still differ from the analytics in three places:

- The grouped packets list gets no `resolved_path`, and the ingestor stores none when no hop of a path is certain. Those hops follow the UI's own rules, without rule 2.
- The server leaves out repeaters that run as an observer with `repeat:off`. The UI does not know which those are, so it can show a prefix where the analytics count a node.
- "Paths through this node" shows the stored `resolved_path` as it is.

## What the UI shows

- **A name**: a certain hop, linked to the node.
- **A hex prefix**: not certain. A badge with a number next to it lists the known nodes that have the prefix.
- **A name with a bare warning icon**: the one known node with the prefix is more than about 200 km from every located hop next to it. The hop is probably a node CoreScope does not know. Maps leave it out. A 3-byte hop never gets this mark.

In the detail of a packet the candidates of an unnamed hop are ranked by how well they fit the path (`HopResolver.inferPath`): the distance to the hops around them, the position of the observer and of the sender, and known neighbour links. It is a hint for the reader and nothing else uses it.

The path inspector (`#/tools/path-inspector`) is the one tool that searches for likely routes. It labels its result as speculative.
