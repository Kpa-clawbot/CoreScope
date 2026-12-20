"""Synthetic CoreScope database for the API benchmark.

Everything is derived from a seed, so two machines given the same parameters
measure the same mesh. No real node, name or position is used. Timestamps end
at `epoch`, because the server's time windows are relative to now.

The mesh is a flat square of repeaters with a fixed radio range. A packet
travels a shortest path from its origin's repeater to each observer that heard
it, so paths, neighbours and shared hop prefixes look like a flooding mesh
rather than random bytes.
"""
import hashlib
import json
import math
import random
import sqlite3
import struct
from collections import Counter, deque
from datetime import datetime, timezone

# The oldest shape corescope-migrate accepts; each version under test brings
# its own copy up to the schema it needs.
SCHEMA = """
CREATE TABLE nodes (public_key TEXT PRIMARY KEY, name TEXT, role TEXT, lat REAL, lon REAL,
  last_seen TEXT, first_seen TEXT, advert_count INTEGER DEFAULT 0, battery_mv INTEGER,
  temperature_c REAL, foreign_advert INTEGER DEFAULT 0);
CREATE TABLE observers (id TEXT PRIMARY KEY, name TEXT, iata TEXT, last_seen TEXT, first_seen TEXT,
  packet_count INTEGER DEFAULT 0, model TEXT, firmware TEXT, client_version TEXT, radio TEXT,
  battery_mv INTEGER, uptime_secs INTEGER, noise_floor REAL, inactive INTEGER DEFAULT 0,
  last_packet_at TEXT);
CREATE TABLE transmissions (id INTEGER PRIMARY KEY AUTOINCREMENT, raw_hex TEXT NOT NULL,
  hash TEXT NOT NULL UNIQUE, first_seen TEXT NOT NULL, route_type INTEGER, payload_type INTEGER,
  payload_version INTEGER, decoded_json TEXT, created_at TEXT DEFAULT (datetime('now')),
  channel_hash TEXT DEFAULT NULL, from_pubkey TEXT);
CREATE TABLE observations (id INTEGER PRIMARY KEY AUTOINCREMENT,
  transmission_id INTEGER NOT NULL REFERENCES transmissions(id), observer_idx INTEGER, direction TEXT,
  snr REAL, rssi REAL, score INTEGER, path_json TEXT, timestamp INTEGER NOT NULL, resolved_path TEXT);
CREATE TABLE neighbor_edges (node_a TEXT NOT NULL, node_b TEXT NOT NULL, count INTEGER DEFAULT 1,
  last_seen TEXT, PRIMARY KEY (node_a, node_b));
CREATE INDEX idx_tx_channel_hash ON transmissions(channel_hash) WHERE payload_type = 5;
CREATE INDEX idx_transmissions_first_seen ON transmissions(first_seen);
CREATE INDEX idx_transmissions_hash ON transmissions(hash);
CREATE INDEX idx_transmissions_payload_type ON transmissions(payload_type);
CREATE INDEX idx_transmissions_from_pubkey ON transmissions(from_pubkey);
CREATE INDEX idx_observations_timestamp ON observations(timestamp);
CREATE INDEX idx_observations_transmission_id ON observations(transmission_id);
CREATE INDEX idx_observations_observer_idx ON observations(observer_idx);
"""

# Firmware payload types (firmware/src/Packet.h) and their share of the traffic.
REQ, RESPONSE, TXT_MSG, ADVERT, GRP_TXT, PATH = 0, 1, 2, 4, 5, 8
TYPE_WEIGHTS = {REQ: 13, RESPONSE: 17, TXT_MSG: 9, ADVERT: 21, GRP_TXT: 35, PATH: 5}
TYPE_NAMES = {REQ: "REQ", RESPONSE: "RESPONSE", TXT_MSG: "TXT_MSG", PATH: "PATH"}
ROUTE_FLOOD = 1
HASH_SIZE_WEIGHTS = {1: 60, 2: 35, 3: 5}
CHANNELS = ["#bench-%02d" % i for i in range(12)]
# (role, share, advert type nibble from AdvertDataHelpers.h)
ROLES = [("repeater", 45, 2), ("companion", 45, 1), ("room", 5, 3), ("sensor", 5, 4)]
IATA = ["XAA", "XAB", "XAC"]
MIN_CERTAIN_BYTES = 2  # packetpath.DefaultMinHashBytesForMapping
NEIGHBOURS = 10  # average repeaters in radio range
BATCH = 20000


def rfc3339(ts):
    return datetime.fromtimestamp(ts, timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


class Mesh:
    """Nodes, the repeater graph, and hop distances to each observer."""

    def __init__(self, rng, nodes, observers):
        roles = [r[0] for r in ROLES]
        self.nodes = []
        for i in range(nodes):
            # The first nodes are repeaters, so every size has observers.
            role = "repeater" if i < observers else rng.choices(roles, [r[1] for r in ROLES])[0]
            self.nodes.append({
                "pk": rng.getrandbits(256).to_bytes(32, "big").hex(),
                "name": "Bench %s %04d" % (role, i), "role": role,
                "x": rng.random(), "y": rng.random(),
            })
        for n in self.nodes:
            # A 2 x 2 degree square in the South Atlantic: nobody's mesh.
            n["lat"], n["lon"] = round(-40 + 2 * n["y"], 5), round(-20 + 2 * n["x"], 5)
        self.repeaters = [i for i, n in enumerate(self.nodes) if n["role"] == "repeater"]
        self.observers = self.repeaters[:observers]
        self._link()
        self.dist = [self._bfs(o) for o in self.observers]
        self.home = [self._nearest(i) for i in range(nodes)]

    def _d2(self, a, b):
        a, b = self.nodes[a], self.nodes[b]
        return (a["x"] - b["x"]) ** 2 + (a["y"] - b["y"]) ** 2

    def _link(self):
        reach2 = NEIGHBOURS / (math.pi * len(self.repeaters))
        self.links = {r: [] for r in self.repeaters}
        for k, a in enumerate(self.repeaters):
            near = [b for b in self.repeaters[:k] if self._d2(a, b) <= reach2]
            # A repeater with nobody in range gets one long link, so the graph
            # stays connected and every observer is reachable.
            if k and not near:
                near = [min(self.repeaters[:k], key=lambda b: self._d2(a, b))]
            for b in near:
                self.links[a].append(b)
                self.links[b].append(a)

    def _bfs(self, start):
        dist, queue = {start: 0}, deque([start])
        while queue:
            a = queue.popleft()
            for b in self.links[a]:
                if b not in dist:
                    dist[b] = dist[a] + 1
                    queue.append(b)
        return dist

    def _nearest(self, i):
        if self.nodes[i]["role"] == "repeater":
            return i
        return min(self.repeaters, key=lambda r: self._d2(i, r))

    def path(self, rng, origin, obs):
        """Repeaters between origin and observer number obs, neither included
        unless the origin is not itself a repeater (its first relay then is)."""
        dist, at = self.dist[obs], self.home[origin]
        hops = [] if at == origin or at == self.observers[obs] else [at]
        while dist[at] > 1:
            at = rng.choice([b for b in self.links[at] if dist[b] == dist[at] - 1])
            hops.append(at)
        return hops


def certain_hops(mesh):
    """Return a function that gives resolved_path for a path as the ingestor
    stores it (cmd/ingestor/path_resolver.go, marshalResolvedPath): a hop is
    named when its prefix is long enough and fits one repeater or room, and a
    path without such a hop is NULL. Its one-visit rule needs nothing here: a
    path in this mesh never returns to a node."""
    relays = [n["pk"] for n in mesh.nodes if n["role"] in ("repeater", "room")]
    fits = {size: Counter(pk[:2 * size] for pk in relays) for size in HASH_SIZE_WEIGHTS}

    def resolve(hops, size):
        if size < MIN_CERTAIN_BYTES:
            return None
        pks = [mesh.nodes[h]["pk"] for h in hops]
        named = [pk if fits[size][pk[:2 * size]] == 1 else None for pk in pks]
        return json.dumps(named, separators=(",", ":")) if any(named) else None
    return resolve


def _payload(rng, mesh, ptype, origin, ts):
    """Return (payload bytes, decoded dict, channel_hash, from_pubkey)."""
    node = mesh.nodes[origin]
    if ptype == ADVERT:
        kind = next(r[2] for r in ROLES if r[0] == node["role"])
        sig = rng.getrandbits(512).to_bytes(64, "big")
        flags = 0x90 | kind  # has location, has name
        raw = (bytes.fromhex(node["pk"]) + struct.pack("<I", ts) + sig + bytes([flags])
               + struct.pack("<ii", round(node["lat"] * 1e6), round(node["lon"] * 1e6))
               + node["name"].encode())
        return raw, {
            "type": "ADVERT", "pubKey": node["pk"], "timestamp": ts, "timestampISO": rfc3339(ts),
            "signature": sig.hex(),
            "flags": {"raw": flags, "type": kind, "chat": kind == 1, "repeater": kind == 2,
                      "room": kind == 3, "sensor": kind == 4, "hasLocation": True, "hasName": True},
            "lat": node["lat"], "lon": node["lon"], "name": node["name"]}, None, node["pk"]
    body = rng.getrandbits(8 * 34).to_bytes(34, "big")
    if ptype == GRP_TXT:
        ch = rng.choice(CHANNELS)
        ch_hash = hashlib.sha256(ch.encode()).digest()[0]
        return bytes([ch_hash]) + body, {
            "type": "CHAN", "channelHash": ch_hash, "channelHashHex": "%02X" % ch_hash,
            "decryptionStatus": "decrypted", "channel": ch, "sender": node["name"],
            "text": "%s: message %d" % (node["name"], rng.randrange(10 ** 6)),
            "sender_timestamp": ts}, ch, None
    dst, src = rng.choice(mesh.nodes)["pk"][:2], node["pk"][:2]
    decoded = {"type": TYPE_NAMES[ptype], "destHash": dst, "srcHash": src, "mac": body[:2].hex(),
               "pathData" if ptype == PATH else "encryptedData": body[2:].hex()}
    return bytes.fromhex(dst + src) + body, decoded, None, None


def generate(db_path, *, seed, epoch, packets, observations, nodes, observers, days):
    """Write the database and return the facts the benchmark needs about it."""
    if not packets <= observations <= packets * observers:
        raise ValueError("observations must be between packets and packets * observers")
    if nodes < observers or observers < 1:
        raise ValueError("need at least one observer and at least as many nodes as observers")
    rng = random.Random(seed)
    mesh = Mesh(rng, nodes, observers)
    resolve = certain_hops(mesh)
    start = epoch - days * 86400
    # Every packet is heard once; the rest is spread at random over the packets.
    heard = [1] * packets
    spare = observations - packets
    while spare:
        i = rng.randrange(packets)
        add = min(spare, rng.randint(1, 4), observers - heard[i])
        heard[i] += add
        spare -= add
    times = sorted(start + int(rng.random() * (days * 86400 - 60)) for _ in range(packets))

    db = sqlite3.connect(db_path)
    db.executescript("PRAGMA journal_mode=OFF; PRAGMA synchronous=OFF;" + SCHEMA)
    edges, adverts, last_seen = {}, [0] * nodes, [start] * nodes
    obs_count, hop_count = [0] * observers, {}
    tx_rows, obs_rows, channel_hash = [], [], None
    types, type_w = list(TYPE_WEIGHTS), list(TYPE_WEIGHTS.values())
    sizes, size_w = list(HASH_SIZE_WEIGHTS), list(HASH_SIZE_WEIGHTS.values())

    def flush():
        db.executemany("INSERT INTO transmissions (id,raw_hex,hash,first_seen,route_type,payload_type,"
                       "payload_version,decoded_json,created_at,channel_hash,from_pubkey) "
                       "VALUES (?,?,?,?,?,?,0,?,?,?,?)", tx_rows)
        db.executemany("INSERT INTO observations (transmission_id,observer_idx,direction,snr,rssi,"
                       "path_json,timestamp,resolved_path) VALUES (?,?,'rx',?,?,?,?,?)", obs_rows)
        tx_rows.clear()
        obs_rows.clear()

    for i, ts in enumerate(times):
        ptype = rng.choices(types, type_w)[0]
        size = rng.choices(sizes, size_w)[0]
        origin = rng.randrange(nodes)
        payload, decoded, channel, sender = _payload(rng, mesh, ptype, origin, ts)
        if ptype == ADVERT:
            adverts[origin] += 1
        last_seen[origin] = ts
        # The packet number keeps equal payloads apart; the server never
        # recomputes a stored hash.
        digest = hashlib.sha256(struct.pack("<I", i) + payload).hexdigest()[:16]
        first_path = None
        for o in rng.sample(range(observers), heard[i]):
            hops = mesh.path(rng, origin, o)
            for a, b in zip(hops, hops[1:]):
                key = (a, b) if mesh.nodes[a]["pk"] < mesh.nodes[b]["pk"] else (b, a)
                n, _ = edges.get(key, (0, 0))
                edges[key] = (n + 1, ts)
            for h in hops:
                hop_count[h] = hop_count.get(h, 0) + 1
            hexes = [mesh.nodes[h]["pk"][:2 * size].upper() for h in hops]
            if first_path is None:
                first_path = hexes
            snr = round(rng.uniform(-12, 12), 2)
            obs_rows.append((i + 1, o + 1, snr, round(-105 + snr * 2 + rng.uniform(-5, 5)),
                             json.dumps(hexes, separators=(",", ":")), ts + rng.randint(0, 20),
                             resolve(hops, size)))
            obs_count[o] += 1
        # Header: version 0, payload type, route type. Path byte: hash size - 1
        # in the top two bits, hop count in the rest (firmware/src/Packet.h).
        raw = bytes([ptype << 2 | ROUTE_FLOOD, (size - 1) << 6 | len(first_path)]) \
            + bytes.fromhex("".join(first_path)) + payload
        if channel and ts < epoch - 86400:
            channel_hash = digest
        tx_rows.append((i + 1, raw.hex().upper(), digest, rfc3339(ts), ROUTE_FLOOD, ptype,
                        json.dumps(decoded, separators=(",", ":")), rfc3339(ts), channel, sender))
        if len(tx_rows) >= BATCH:
            flush()
    flush()

    first = rfc3339(start)
    db.executemany("INSERT INTO nodes (public_key,name,role,lat,lon,last_seen,first_seen,advert_count) "
                   "VALUES (?,?,?,?,?,?,?,?)",
                   [(n["pk"], n["name"], n["role"], n["lat"], n["lon"], rfc3339(last_seen[i]), first,
                     adverts[i]) for i, n in enumerate(mesh.nodes)])
    db.executemany("INSERT INTO observers (rowid,id,name,iata,last_seen,first_seen,packet_count,radio,"
                   "last_packet_at) VALUES (?,?,?,?,?,?,?,'869.618,62.5,8,8',?)",
                   [(k + 1, mesh.nodes[o]["pk"].upper(), mesh.nodes[o]["name"], IATA[k % len(IATA)],
                     rfc3339(epoch), first, obs_count[k], rfc3339(epoch))
                    for k, o in enumerate(mesh.observers)])
    db.executemany("INSERT INTO neighbor_edges VALUES (?,?,?,?)",
                   [(mesh.nodes[a]["pk"], mesh.nodes[b]["pk"], n, rfc3339(ts))
                    for (a, b), (n, ts) in edges.items()])
    db.commit()
    db.close()
    busiest = max(sorted(hop_count), key=hop_count.get) if hop_count else mesh.observers[0]
    return {"seed": seed, "epoch": epoch, "packets": packets, "observations": observations,
            "nodes": nodes, "observers": observers, "days": days,
            "busiest_repeater": mesh.nodes[busiest]["pk"], "packet_hash": channel_hash or digest,
            "channel": CHANNELS[0]}


def finish_migrated(db_path):
    """Fill what the ingestor, which is not part of this benchmark, would have
    filled: transmissions.last_seen (where the version has it) and the planner
    statistics."""
    db = sqlite3.connect(db_path)
    if "last_seen" in [r[1] for r in db.execute("PRAGMA table_info(transmissions)")]:
        db.execute("UPDATE transmissions SET last_seen = (SELECT MAX(o.timestamp) FROM observations o "
                   "WHERE o.transmission_id = transmissions.id)")
    db.execute("ANALYZE")
    db.commit()
    db.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    db.close()
