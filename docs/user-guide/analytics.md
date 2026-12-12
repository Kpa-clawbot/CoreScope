# Analytics

The Analytics page provides deep-dive charts and tables about your mesh network. Select a tab to explore different aspects.

[Screenshot: analytics page with tab bar]

## Overview

Summary dashboard with key network metrics at a glance. Quick sparklines and counts across all data dimensions.

## RF / Signal

Radio frequency analysis:

- **SNR distribution** — histogram of signal-to-noise ratios across all packets
- **RSSI distribution** — histogram of received signal strength
- **SNR by observer** — which observers are getting the best signals
- **Signal trends** — how signal quality changes over time

Use this to identify weak links or noisy observers.

## Topology

Network structure analysis:

- **Hop count distribution** — how many relay hops packets typically take
- **Top relay nodes** — which repeaters handle the most traffic
- **Node connectivity** — how well-connected each node is

## Channels

Channel message statistics:

- **Messages per channel** — which channels are most active
- **Channel activity over time** — traffic trends by channel
- **Top senders** — most active nodes per channel

## Hash Stats

Mesh hash size analysis:

- **Hash size distribution** — how many bytes nodes use for addressing
- **Hash sizes by role** — do repeaters use different hash sizes than companions?

## Hash Issues

Potential hash collision detection:

- **Collision pairs** — nodes whose short hash prefixes overlap
- **Risk assessment** — how likely collisions are at current hash sizes

Hash collisions can cause packet misrouting. If you see collisions here, consider increasing hash sizes on affected nodes.

## Route Patterns (Subpaths)

Common routing paths through the mesh:

- **Frequent subpaths**: which relay chains appear most often, and in what share of the counted paths
- **Path detail**: click a subpath for its distances, observers, hours and the full paths that contain it

Only flood packets count (a direct route lists the remaining hops, a TRACE lists SNR values), and only when every hop of the path is certain: its prefix fits one known relay and is at least `pathTrust.minHashBytesForMapping` bytes long. The page states how many paths an uncertain hop leaves out. With a region selected, a packet counts with the path that region's own observers received.

## Nodes

Per-node analytics with sortable metrics across the fleet.

## Distance

Distances between nodes that passed a packet on to each other, from their GPS coordinates. A link counts when the whole flood path is certain (see Route Patterns) and both ends have a position. A link over 100 km also needs a packet with 3-byte prefixes: a relay that never advertised here can share a shorter prefix with a known one far away. With a region selected, that packet must be among the ones the region received. Links over 300 km are left out as position errors. The page states how many paths are left out.

## Neighbor Graph

Interactive visualization of which nodes can directly hear each other. Shows the mesh topology as a network graph.

## RF Health

Per-observer signal health over time. Identifies observers with degrading reception.

## Prefix Tool

Test hash prefix lengths to see how many collisions different sizes would produce. Useful for deciding on hash_size settings.

## Region filter

All analytics tabs respect the **region filter** at the top. Select a region to scope the data to observers in that area.

## Area filter

If [areas are configured](area-filter.md), an area pill bar also appears. Selecting an area scopes all analytics to nodes whose GPS position falls within that area. This is based on the transmitting node's own coordinates — not the observer's location — so it avoids cross-region pollution from distant observers.

## Deep linking

Each tab is deep-linkable. Share a URL like `#/analytics?tab=collisions` to point someone directly at hash issues.
