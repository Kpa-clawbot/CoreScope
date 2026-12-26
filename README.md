# CoreScope

[![Go Server Coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/Kpa-clawbot/CoreScope/badges/go-server-coverage.json)](https://github.com/Kpa-clawbot/CoreScope/actions/workflows/deploy.yml)
[![Go Ingestor Coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/Kpa-clawbot/CoreScope/badges/go-ingestor-coverage.json)](https://github.com/Kpa-clawbot/CoreScope/actions/workflows/deploy.yml)
[![E2E Tests](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/Kpa-clawbot/CoreScope/badges/e2e-tests.json)](https://github.com/Kpa-clawbot/CoreScope/actions/workflows/deploy.yml)
[![Frontend Coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/Kpa-clawbot/CoreScope/badges/frontend-coverage.json)](https://github.com/Kpa-clawbot/CoreScope/actions/workflows/deploy.yml)
[![Deploy](https://github.com/Kpa-clawbot/CoreScope/actions/workflows/deploy.yml/badge.svg)](https://github.com/Kpa-clawbot/CoreScope/actions/workflows/deploy.yml)

> High-performance mesh network analyzer powered by Go. Sub-millisecond packet queries, ~300 MB memory for 56K+ packets, real-time WebSocket broadcast, full channel decryption.

Self-hosted, open-source MeshCore packet analyzer. Collects MeshCore packets via MQTT, decodes them in real time, and presents a full web UI with live packet feed, interactive maps, channel chat, packet tracing, and per-node analytics.

## ⚡ Performance

The Go backend answers packet queries from an in-memory packet store with 7 indexes (hash, txID, obsID, observer, node, path hop, payload type). Nodes, observers, channel history and single packets no longer in memory are read from the database (SQLite or PostgreSQL).

| Metric | Value |
|--------|-------|
| Packet queries | **< 1 ms** (in-memory) |
| Memory (56K packets) | **~300 MB** (vs 1.3 GB on Node.js) |
| WebSocket broadcast | **Real-time** to all connected browsers |
| Channel decryption | **AES-128-ECB** with rainbow table |
| GOMEMLIMIT (memory-constrained hosts) | **set to ≥1.5× working set** (e.g. 1536 MiB on a 2 GB Pi for a ~1 GB store). Lower values trigger a GC death-spiral. Configure via the `GOMEMLIMIT` env var or `runtime.maxMemoryMB` in `config.json`; env wins. Applies to both server and ingestor. See [#1010](https://github.com/Kpa-clawbot/CoreScope/issues/1010). |

See [docs/performance/](docs/performance/) for benchmark reports as they are added.
For peak server memory during startup on databases with 150,000 to 7.3 million observations, see [Cold-start memory](docs/deployment.md#cold-start-memory).

## ✨ Features

### 📡 Live Trace Map
Real-time animated map with packet route visualization, VCR-style playback controls, and a retro LCD clock. Replay the last 24 hours of mesh activity, scrub through the timeline, or watch packets flow live at up to 8× speed.

![Live VCR playback — watch packets flow across the Bay Area mesh](docs/screenshots/MeshVCR.gif)

### 📦 Packet Feed
Filterable real-time packet stream with byte-level breakdown, Excel-like resizable columns, and a detail pane. Toggle "My Nodes" to focus on your mesh.

![Packets view](docs/screenshots/packets1.png)

### 🗺️ Network Overview
At-a-glance mesh stats — node counts, packet volume, observer coverage.

![Network overview](docs/screenshots/mesh-overview.png)

### 📊 Node Analytics
Per-node deep dive with interactive charts: activity timeline, packet type breakdown, SNR distribution, hop count analysis, peer network graph, and hourly heatmap.

![Node analytics](docs/screenshots/node-analytics.png)

### 💬 Channel Chat
Decoded group messages with sender names, @mentions, timestamps — like reading a Discord channel for your mesh.

![Channels](docs/screenshots/channels1.png)

### 📱 Mobile Ready
Full experience on your phone — proper touch controls, iOS safe area support, and a compact VCR bar.

<img src="docs/screenshots/Live-view-iOS.png" alt="Live view on iOS" width="300">

### And More

- **17 Analytics Tabs** — RF, topology, channels, hash stats, distance, route patterns, scopes, and more
- **Node Directory** — searchable list with role tabs, detail panel, QR codes, advert timeline
- **Packet Tracing** — follow individual packets across observers with SNR/RSSI timeline
- **Observer Status** — health monitoring, packet counts, uptime, per-observer analytics
- **Hash Collision Matrix** — detect address collisions across the mesh
- **Scope Audit**: per repeater, which declared regions show no forwarding and which scopes it forwards without declaring them
- **Channel Key Auto-Derivation** — hashtag channels (`#channel`) keys derived via SHA256
- **Multi-Broker MQTT** — connect to multiple brokers with per-source IATA filtering
- **Dark / Light Mode** — auto-detects system preference, map tiles swap too
- **Theme Customizer** — design your theme in-browser, export as `theme.json`
- **Global Search** — search packets, nodes, and channels (Ctrl+K)
- **Shareable URLs** — deep links to packets, channels, and observer detail pages
- **Protobuf API Contract** — typed API definitions in `proto/`
- **Accessible** — ARIA patterns, keyboard navigation, screen reader support

### Optional Features

Off by default, enabled in `config.json`:

- **User Accounts**: registration with email activation, settings sync, an admin area, hashtag channel proposals, mail notifications for watched nodes, and a personal data export. The dashboard stays public. See [docs/user-guide/accounts.md](docs/user-guide/accounts.md)
- **Mobile RX Coverage**: crowdsourced coverage from phones connected to a companion radio, drawn as hex bins on the RX Coverage page and on each node's Reach page. See [docs/client-rx-coverage.md](docs/client-rx-coverage.md)
- **Location Privacy**: serve approximate node positions (within a configurable radius) instead of exact ones, and hide the raw bytes of adverts that carry a location. See [docs/location-privacy.md](docs/location-privacy.md)

## Quick Start

### Pre-built Image (Recommended)

No build step required — just run:

```bash
docker run -d --name corescope \
  --restart=unless-stopped \
  -p 80:80 -p 1883:1883 \
  -v /your/data:/app/data \
  ghcr.io/kpa-clawbot/corescope:latest
```

Open `http://localhost` — done. No config file needed; CoreScope starts with sensible defaults.

For HTTPS with a custom domain, add `-p 443:443` and mount your Caddyfile:
```bash
docker run -d --name corescope \
  --restart=unless-stopped \
  -p 80:80 -p 443:443 -p 1883:1883 \
  -v /your/data:/app/data \
  -v /your/Caddyfile:/etc/caddy/Caddyfile:ro \
  -v /your/caddy-data:/data/caddy \
  ghcr.io/kpa-clawbot/corescope:latest
```

Disable built-in services with `-e DISABLE_MOSQUITTO=true` or `-e DISABLE_CADDY=true`, or drop a `.env` file in your data volume. See [docs/deployment.md](docs/deployment.md) for the full reference.

### Build from Source

```bash
git clone https://github.com/Kpa-clawbot/CoreScope.git
cd CoreScope
./manage.sh setup
```

The setup wizard walks you through config, domain, HTTPS, build, and run.

```bash
./manage.sh status       # Health check + packet/node counts
./manage.sh logs         # Follow logs
./manage.sh backup       # Backup database
./manage.sh update       # Pull latest + rebuild + restart
./manage.sh mqtt-test    # Check if observer data is flowing
./manage.sh help         # All commands
```

### Configure

Copy `config.example.json` to `config.json` and edit:

```json
{
  "port": 3000,
  "mqtt": {
    "broker": "mqtt://localhost:1883",
    "topic": "meshcore/+/+/packets"
  },
  "mqttSources": [
    {
      "name": "remote-feed",
      "broker": "mqtts://remote-broker:8883",
      "topics": ["meshcore/+/+/packets"],
      "username": "user",
      "password": "pass",
      "iataFilter": ["SJC", "SFO", "OAK"]
    }
  ],
  "channelKeys": {
    "public": "8b3387e9c5cdea6ac9e5edbaa115cd72"
  },
  "defaultRegion": "SJC"
}
```

| Field | Description |
|-------|-------------|
| `port` | HTTP server port (default: 3000) |
| `mqtt.broker` | Local MQTT broker URL (`""` to disable) |
| `mqttSources` | External MQTT broker connections (optional) |
| `channelKeys` | Channel decryption keys (hex). Hashtag channels auto-derived via SHA256 |
| `defaultRegion` | Default IATA region code for the UI |
| `dbPath` | SQLite database path (default: `data/meshcore.db`). With PostgreSQL it still anchors the directory for the file queues the server and ingestor share, so keep it mounted |
| `db.driver` | `sqlite` (default) or `postgres`. See [Database: SQLite or PostgreSQL](#database-sqlite-or-postgresql) |
| `db.dsn` | PostgreSQL connection URL, required when `db.driver` is `postgres`. It may hold a password: prefer the `DB_DSN` environment variable, and keep it out of git and out of world-readable files |
| `db.statementTimeoutSec` | PostgreSQL only: per-statement timeout in seconds for the server (default 120, `0` disables). Ignored on SQLite |

### Environment Variables

| Variable | Description |
|----------|-------------|
| `DB_PATH` | Override SQLite database path |
| `DB_DRIVER` | Database backend, `sqlite` or `postgres` (same as `db.driver`) |
| `DB_DSN` | PostgreSQL connection URL (same as `db.dsn`) |
| `DB_DSN_INGESTOR` | Docker image only: DSN for the ingestor (writer role). Defaults to `DB_DSN` |
| `DB_DSN_SERVER` | Docker image only: DSN for the server (read-only role). Defaults to `DB_DSN` |
| `GOMEMLIMIT` | Go soft memory limit, wins over `runtime.maxMemoryMB` |

The HTTP port is set with `port` in `config.json` or the server's `-port` flag.

## Database: SQLite or PostgreSQL

CoreScope stores packets, nodes and observers in SQLite by default. No setup
is needed and nothing changes for existing installs. For large or
long-retention installs, or if you already run PostgreSQL, you can use
PostgreSQL 16 or newer instead. It is an explicit choice: nothing migrates
automatically, and the same binaries serve both backends.

```json
{ "db": { "driver": "postgres", "dsn": "postgres://corescope_writer@db:5432/corescope?sslmode=require" } }
```

- The ingestor is the only writer and needs a role that owns the schema. The
  server uses a separate read-only role and refuses to start if its role can
  write. `scripts/postgres-roles.sh` creates both roles.
- `docker compose -f docker-compose.yml -f docker-compose.postgres.yml up -d`
  starts PostgreSQL next to CoreScope with the roles provisioned.
- `corescope-migrate copy` moves an existing SQLite database into PostgreSQL
  (and back), then `corescope-migrate verify` compares the two. See
  [cmd/migrate/README.md](cmd/migrate/README.md).
- Optional user accounts are a SQLite file (`users.db`) by default, on both
  backends. With `userManagement.dsn` (or `DB_DSN_ACCOUNTS`) they live in a
  PostgreSQL schema instead, with their own role, so several server replicas can
  share them. See [docs/postgresql.md](docs/postgresql.md#user-accounts-in-postgresql).
- In Docker, run PostgreSQL with Compose: the ingestor is its own container,
  alone with the writer DSN and not root, while the main container (caddy,
  mosquitto, server) starts with `DISABLE_INGESTOR=true` and only the read-only
  DSN (`DB_DSN_SERVER`). The writer credential is never in the server's
  container. The container selects the database from its environment
  (`DB_DRIVER`, `DB_DSN_*`), never from `config.json`, and refuses a
  `config.json` that carries a `dsn`. Files the server still writes (`users.db`
  unless accounts are in PostgreSQL, the shared file queues, the ingestor stats file) live in `/app/data/shared`;
  the server runs as its own user (`SERVER_RUN_AS_UID`, default 1001). Running
  both services in one container on PostgreSQL still works but logs a warning
  and is not recommended. `corescope-migrate` is in the image at
  `/app/corescope-migrate`. Details: [docs/postgresql.md](docs/postgresql.md).

Roles, Docker, backups with `pg_dump` and switching back are covered in
[docs/postgresql.md](docs/postgresql.md).

## Architecture

```
                           ┌─────────────────────────────────────────────┐
                           │              Docker Container               │
                           │                                             │
Observer → USB →           │  Mosquitto ──→ Go Ingestor ──→ SQLite / PG │
  meshcoretomqtt → MQTT ──→│                    │                        │
                           │              Go HTTP Server ──→ WebSocket   │
                           │                    │               │        │
                           │              Caddy (HTTPS) ←───────┘        │
                           └────────────────────┼────────────────────────┘
                                                │
                                             Browser
```

**Two-process model:** The Go ingestor handles MQTT ingestion and packet decoding. The Go HTTP server loads all packets into an in-memory store on startup (7 indexes for fast lookups) and serves the REST API + WebSocket broadcast. Both are managed by supervisord inside a single container with Caddy for HTTPS and Mosquitto for local MQTT.

## MQTT Setup

1. **Flash an observer node** with `MESH_PACKET_LOGGING=1` build flag
2. **Connect via USB** to a host running [meshcoretomqtt](https://github.com/Cisien/meshcoretomqtt)
3. **Configure meshcoretomqtt** with your IATA region code and MQTT broker address
4. **Packets appear** on topic `meshcore/{IATA}/{PUBKEY}/packets`

To decode a single raw hex packet without storing it, use `POST /api/decode`.

## Project Structure

```
corescope/
├── cmd/
│   ├── server/              # Go HTTP server + WebSocket + REST API
│   │   ├── main.go          # Entry point
│   │   ├── routes.go        # 40+ API endpoint handlers
│   │   ├── store.go         # In-memory packet store (7 indexes)
│   │   ├── db.go            # Database layer (SQLite or PostgreSQL, read-only)
│   │   ├── decoder.go       # MeshCore packet decoder
│   │   ├── websocket.go     # WebSocket broadcast
│   │   └── *_test.go        # Server tests
│   └── ingestor/            # Go MQTT ingestor
│       ├── main.go          # MQTT subscription + packet processing
│       ├── decoder.go       # Packet decoder (shared logic)
│       ├── db.go            # Database write path (SQLite or PostgreSQL)
│       └── *_test.go        # Ingestor tests
├── proto/                   # Protobuf API definitions
├── public/                  # Vanilla JS frontend (no build step)
│   ├── index.html           # SPA shell
│   ├── app.js               # Router, WebSocket, utilities
│   ├── packets.js           # Packet feed + hex breakdown
│   ├── map.js               # Leaflet map + route visualization
│   ├── live.js              # Live trace + VCR playback
│   ├── channels.js          # Channel chat
│   ├── nodes.js             # Node directory + detail views
│   ├── analytics.js         # Analytics dashboard
│   └── style.css            # CSS variable theming (light/dark)
├── docker/
│   ├── supervisord-go.conf  # Process manager (server + ingestor)
│   ├── mosquitto.conf       # MQTT broker config
│   ├── Caddyfile            # Reverse proxy + HTTPS
│   └── entrypoint-go.sh     # Container entrypoint
├── Dockerfile               # Multi-stage Go build + Alpine runtime
├── config.example.json      # Example configuration
├── tests/                   # Node.js test suite: unit/ (test-all.sh) and e2e/ (Playwright)
├── test-all.sh              # Runs every suite in tests/unit
└── tools/                   # Generators, E2E tests, utilities
```

## For Developers

### Building

```bash
make build        # all four binaries for your machine, into dist/
make build-server # just one
make crossbuild   # static linux/amd64 + linux/arm64 binaries
```

The SQLite driver is [`mattn/go-sqlite3`](https://github.com/mattn/go-sqlite3), which
is cgo, so a plain `GOOS=linux go build` from a Mac will not work: cross-compiling
needs a C compiler that can target the other platform. `make crossbuild` uses
[`zig`](https://ziglang.org/download/) as that compiler (install it and it just
works) and links statically against musl, so the result is one self-contained file
that runs on Alpine or scratch. The container build does the same thing — see
`Dockerfile`.

The static musl binaries must be linked with `-Wl,-z,stack-size=8388608`.
musl gives non-main threads a 128 KiB stack, and deep SQLite queries overflowed
it and crashed the server. `make crossbuild` and the `Dockerfile` already
pass the flag (`STACK_LDFLAG` in the `Makefile`); keep it if you build the
binaries another way.

PostgreSQL support uses the pure-Go [`pgx`](https://github.com/jackc/pgx) driver,
so it adds no cgo requirement. The SQLite driver is still linked in, because
SQLite is the default backend, `users.db` is SQLite unless accounts are moved to PostgreSQL, and
`corescope-migrate` reads and writes both.

### Test Suite

Go tests cover the backend, Node.js unit tests in `tests/unit/` cover the frontend logic, and Playwright tests in `tests/e2e/` validate the UI in a browser.

```bash
# Go backend tests
cd cmd/server && go test ./... -v
cd cmd/ingestor && go test ./... -v

# Or across all 16 modules at once
make test

# Node.js frontend + integration tests
npm test

# Playwright E2E (requires running server on localhost:3000)
node tests/e2e/test-e2e-playwright.js
```

### Generate Test Data

```bash
node tools/generate-packets.js --api --count 200
```

### Migrating from Node.js

If you're running an existing Node.js deployment, see [docs/go-migration.md](docs/go-migration.md) for a step-by-step guide. The Go engine reads the same SQLite database and `config.json` — no data migration needed. PostgreSQL is not part of that migration: it is an opt-in backend for the Go engine only (see [docs/postgresql.md](docs/postgresql.md)).

## Contributing

Contributions welcome. Please read [AGENTS.md](AGENTS.md) for coding conventions, testing requirements, and engineering principles before submitting a PR.

**Live instance:** [analyzer.on8ar.eu](https://analyzer.on8ar.eu): all read endpoints are public, no auth required.

**API Documentation:** CoreScope auto-generates an OpenAPI 3.0 spec. Browse the interactive Swagger UI at [`/api/docs`](https://analyzer.on8ar.eu/api/docs) or fetch the machine-readable spec at [`/api/spec`](https://analyzer.on8ar.eu/api/spec).

## License

GPL-3.0-or-later
