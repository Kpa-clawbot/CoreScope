# Live

The Live page shows packets flowing through your mesh in real time, with animated map visualizations.

[Screenshot: live page with map animations and packet feed]

## Real-time feed

Packets appear as they arrive via WebSocket. Each entry shows:

- Packet type icon and color
- Sender name
- Observer that captured it
- SNR and hop count
- Timestamp

The feed scrolls automatically. New packets appear at the top.

The header shows how many packets arrived since you opened the page and how many arrived in the last minute. A packet counts once, however many observers report it.

### Node filter

Pick a node from the suggestions to see only the packets it sent or relayed. A relay counts only when the hop can be nothing but that node: a path prefix that several repeaters share does not match. Typed text that is not a picked node searches node names, the start of a public key and the start of a path hop. **Favorites only** follows the same rule for relays.

## Map animations

The map style can be changed with the layers button in the top-right corner, the same picker as on the [Map](map.md#map-style-and-overlays) page.

When a packet arrives, the Live map animates the signal path:

- A pulse appears at the sender's location
- Lines animate from sender to each observer that heard the packet
- Observer markers flash briefly on reception

### Realistic propagation

Enable **Realistic Propagation** in the controls to buffer observations of the same packet and animate them simultaneously — showing how a single transmission ripples through the mesh.

### Ghost hops

When enabled, intermediate relay hops are shown as faded markers even if they don't have known locations. Disable to show only nodes with GPS coordinates: the line then stops before a hop without a known place and starts again after it.

## VCR mode

The Live page has a built-in VCR (video cassette recorder) for packet replay.

| Button | Action |
|--------|--------|
| ⏸ Pause | Freeze the feed. New packets are buffered but not displayed. |
| ▶ Play | Resume live feed or start replay. |
| ⏪ Rewind | Replay the selected time scope from its start up to now, then go live. |
| ⏩ Fast-forward | Replay at 2×, 4×, or 8× speed. |

While paused, a badge shows how many packets arrived that you haven't seen yet. A replay loads 2,000 packets at a time and goes on with the next ones until it has caught up.

## Timeline

The timeline bar at the bottom shows packet activity over the selected time scope (default: 1 hour). Click anywhere on the timeline to jump to that point in time.

## Packet type legend

Each packet type has a color and icon:

| Type | Icon | Color |
|------|------|-------|
| Advert | 📡 | Green |
| Channel Msg | 💬 | Blue |
| Direct Msg | ✉️ | Amber |
| ACK | ✓ | Gray |
| Request | ❓ | Purple |
| Response | 📨 | Cyan |
| Trace | 🔍 | Pink |
| Path | 🛤️ | Teal |

## Controls

- **Favorites only** — show only packets from your claimed nodes
- **Multibyte only** — show only multibyte (≥2-byte path-hash) packets and hide single-byte traffic. Single-byte path hashes collide heavily at scale, so their paths are unreliable; enable this for a cleaner, more trustworthy live picture. Off by default; the choice is remembered.
- **Matrix mode** — visual effect overlay (just for fun)

## Tips

- Use VCR pause when you spot something interesting — then step through packet by packet
- Realistic propagation mode is best for understanding multi-path reception
- The timeline sparkline shows traffic patterns — useful for spotting quiet periods or bursts
