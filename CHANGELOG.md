# Changelog

## [Unreleased]

### Added
- **PostgreSQL as an alternative database** - set `db.driver` to `postgres` and `db.dsn` (or `DB_DRIVER` / `DB_DSN`). SQLite stays the default and nothing migrates automatically. The ingestor is the only writer; the server connects with a read-only role and refuses to start if its role can write. Optional user accounts stay in the SQLite `users.db` unless you opt in to keeping them in PostgreSQL (`userManagement.dsn` / `DB_DSN_ACCOUNTS`, their own role, several server replicas; `corescope-migrate copy-users` moves an existing `users.db`). See [docs/postgresql.md](docs/postgresql.md).
- `corescope-migrate copy -from <db> -to <db>` and `corescope-migrate verify -a <db> -b <db>` move an installation between SQLite and Postgres in either direction and compare the result. `<db>` is `sqlite:<path>` or a `postgres://` URL. The copy refuses a non-empty target and is verified before it commits. Into Postgres it lists every value Postgres cannot store in one run (`-repair-text` stores invalid UTF-8 and NUL bytes as U+FFFD), and it ends with `ANALYZE`. See [cmd/migrate/README.md](cmd/migrate/README.md).
- The Docker image takes `DB_DSN_INGESTOR` (writer role) and `DB_DSN_SERVER` (read-only role), so the server process never sees the writer credentials.
- `corescope-decrypt -db` reads a Postgres database (a `postgres://` URL, opened read-only) as well as a SQLite file.
- `DISABLE_INGESTOR=true` starts the Docker image without the ingestor, so it can run as its own container. `docker-compose.postgres.yml` now runs the ingestor that way.
- `corescope-migrate` ships in the Docker image at `/app/corescope-migrate`.
- `db.statementTimeoutSec` caps each statement the server runs on PostgreSQL (default 120 seconds, `0` disables).
- `docker-compose.postgres.yml` adds PostgreSQL to the Compose deployment, and `scripts/postgres-roles.sh` creates the writer and read-only roles.
- The ingestor on Postgres refuses to start on an empty database while the SQLite file at `dbPath` still holds transmissions, so a forgotten copy cannot silently start a fresh history.
- The ingestor holds a packet while PostgreSQL cannot be reached (a restart, a failover, a dropped connection, a server that accepts the connection and never answers within `connect_timeout`) and retries it for up to 30 seconds, then drops it and counts it as `insert_retry_giveups` in its stats. This covers MQTT packets and companion-bridge channel messages and DMs, and a connection lost after the transmission row is written: the observation and its observer are retried rather than lost.

### Fixed
- `corescope-decrypt` printed empty observer names; the join is fixed.
- The server dropped observations with fractional scores on both backends.
- The Docker image failed to build after the Postgres modules were added: the build stages lacked `internal/dbx`. `tests/unit/test-dockerfile-modules.js` now checks every stage.
- The shared file queues (prune requests, multibyte snapshot) followed planted symlinks; they no longer do.
- `./manage.sh backup`, `restore` and `promote` treated a Postgres install as SQLite: the backup was the stale `meshcore.db`, and `restore` copied one back and restarted. On the bundled PostgreSQL, `backup` and `promote` now take a `pg_dump` (`corescope.dump`) and fail if it fails; with an external PostgreSQL they say the database is not included; `restore` refuses on Postgres and points to [docs/postgresql.md](docs/postgresql.md#backups-and-restore).
- The ingestor stored text Postgres refuses (SQLSTATE 22021), so on Postgres the row was lost: a node whose advert name the 32-byte cap cut inside a character never got its `nodes` row, a forged advert's `dropped_packets` row was lost, and a NUL (`\u0000`) in an MQTT message's `direction`, `region` or `origin` lost the observation or the observer update. The cap now ends on a character boundary, and text from MQTT topics, MQTT JSON and the key catalogue is stored with U+FFFD for each invalid byte and without NUL, on SQLite as on Postgres. Rows already stored are unchanged.
- On Postgres, a server started together with the ingestor (as in the Docker image) exited while the ingestor was still upgrading the schema, and after a long migration the supervisor stopped restarting it. It now waits up to 30 minutes for the schema, logging every 30 seconds.

### Security
- **Container boundary for the writer DSN.** With the Postgres Compose override the ingestor is its own non-root container and the main container (caddy, mosquitto, server) has only the read-only DSN (`DISABLE_INGESTOR=true`). Running both in one container on Postgres still works but is not recommended and logs a warning; there the server runs as a separate unprivileged user (`SERVER_RUN_AS_UID`, default 1001). The container selects Postgres only from its environment, never from `config.json`, and refuses a `config.json` that carries a `dsn`. The server's environment is an allow-list, and the files it writes live in `/app/data/shared` (share group 61001; the ingestor stats file is mode 0640 there).
- **Caddy's admin API is off** in the image Caddyfiles (`admin off`). This applies to every deployment, SQLite included.
- The server caps PostgreSQL statements with a timeout (`db.statementTimeoutSec`).
- `scripts/postgres-roles.sh` refuses a `PG_ADMIN_URL` that contains a password, and refuses to adopt a database or role it did not create unless `CORESCOPE_ADOPT=1`.

### Changed
- `GET /api/perf` `sqlite` block gains `engine` (`"sqlite"` or `"postgres"`). On Postgres `dbSizeMB` is the database size, `rows` are planner estimates, and the WAL and freelist figures are 0. The Perf page labels the card and hides the WAL and freelist rows accordingly.
- On Postgres, `GET /api/perf/sqlite` answers 404 and `GET /api/backup` answers 501 (use `pg_dump`).
- `GET /api/healthz` gains `db`, the state of the database on SQLite and Postgres (`ok`, `busy` when no pooled connection came free, or `unreachable`), and `dbLastOkUnix`. It still answers 200 while the database is down, because the server keeps serving what it holds in memory: monitor the field, not the status, and alert on any value but `ok`. The 503 answer while the server loads is unchanged and has no `db`. The server probes the database itself every 5 seconds, so a request never queries it for this; on Postgres the endpoint no longer waits 2 seconds per request for `ingest_liveness` while the database is known not to answer. See [Monitoring](docs/postgresql.md#monitoring).
- On Postgres the server keeps the 8 connections of its pool open while idle (each is replaced after 30 minutes) instead of closing all but 4. Under 8 parallel clients it had opened about 91 new sessions every 15 seconds; without them it answers 24% more requests (109.4 to 135.2 per second). Budget about 10 connections per server replica. `scripts/postgres-roles.sh` now limits the reader role to 64 connections instead of 32, enough for six server replicas: run it again on an existing install to apply that (see [Sizing](docs/postgresql.md#sizing)).
- Packet lists, a node's packets and health, and packet detail read stored resolved paths in batches: 2 statements for a page of 50 packets where there were up to 87, two per packet without a stored path. With the pool change above, Postgres answers 47% more requests on the benchmark (72.9 to 107.1 per second, mixed load of 8 clients; batching alone gives 28%), and SQLite 0 to 18% more. If a batch fails twice, its packets are served without resolved paths and the server logs one line a minute, where it used to send one statement per packet to a database that was down.
- `users.db` migrates from schema v15 to v17 with user accounts on: v16 adds a `rate_limits` table, shared by several server replicas for the account rate limits and notification claims; v17 holds the push relay state and Pushover connect tokens, which move out of the `users.db.push-relay*.json` files. A v3.21.x binary refuses it afterwards, so keep the pre-upgrade copy for a rollback.
- Postgres schema version 6 runs the one-time repair of nodes that came back from `inactive_nodes` (SQLite's `node_restore_archived_history_v1`, #2647). `corescope-migrate copy` refuses a SQLite source that has not run that repair yet (start the ingestor on it once first, or pass `-allow-pending-migrations` to copy it as it is).
- Postgres schema version 7 adds `observers.role` (#2797), as the SQLite ingestor does.
- Postgres schema version 8 rebuilds `idx_transmissions_from_pubkey` as `(from_pubkey, id)`. The node detail request read every packet a node had sent before it kept the newest 20; it now reads those 20 from the index. SQLite needs no change, because its index already ends in the row id. The first ingestor start after the upgrade rebuilds the index: see [Upgrading](docs/postgresql.md#upgrading).
- CI runs the Go tests and every E2E shard against both SQLite and Postgres, and a new musl job tests the static build.
- **Geo-prune now needs `geo_filter` in the ingestor's own config file** (SQLite and Postgres). The ingestor used to delete every node the server's prune request listed. It now treats that list as candidates and deletes only nodes that have a position and fall outside the `geo_filter` polygon it reads from its own config file (the `-config` path, re-read on every pass). If that file has no `geo_filter` with a polygon of at least three points, every requested node is skipped and nothing is deleted; the ingestor logs `N skipped (N no geo_filter polygon configured on the ingestor)`. The Docker image is unaffected, since server and ingestor read the same `config.json`. If your ingestor runs from a separate config file, copy the server's `geo_filter` block into it. See [docs/user-guide/geofilter.md](docs/user-guide/geofilter.md#cleaning-up-historical-nodes).

## [3.22.0] - 2026-12-23

See [docs/release-notes/v3.22.0.md](docs/release-notes/v3.22.0.md) for the full notes. 82 commits since v3.21.0: 12 fix, 4 feat, 1 perf, 1 docs, 1 ci, 1 test, 62 untyped.

### Highlights
- **users.db moves to schema v15, one way** (#2578), with user management on: back it up first if you may roll back. The ingestor adds `observers.role` (#2797).
- **An observer's TX reports** stay out of signal averages (#2690, #2698), but its TX flood path still counts as forwarding proof in Scope Audit, Route Patterns, Topology and hop counts (#2742, #2743); DIRECT paths no longer count in hop counts (#2734).
- **A shifted copy of a frame no longer keeps a relay alive** (#2738), and **a region without observers shows empty pages** instead of the whole network (#2630 and others).
- **New:** optional location privacy (#2458), observer role (#2797), mobile push usage (#2578), account page tabs (#2580), ducting links (#2531), API benchmark (#2751).
- **Map** reloads nodes on adverts at most every 5 minutes (#2559). Many late-response, focus and refresh fixes on Nodes, Analytics, Observers and Packet Trace.

## [3.21.0] - 2026-12-13

See [docs/release-notes/v3.21.0.md](docs/release-notes/v3.21.0.md) for the full notes. 71 commits since v3.20.1: 65 fix, 1 feat, 1 perf, 1 docs, 1 test, 2 untyped.

### Highlights
- **A 1-byte hop no longer names a node by default** (#2601) - `pathTrust.minHashBytesForMapping` defaults to 2; set it to 1 in both the server and the ingestor config to keep the old behaviour. **Relay counts and neighbours drop on a mesh with many 1-byte hashes.**
- **Every page names a relay only when its hop prefix can be no other node** (#2585 to #2596, #2599) - guesses are gone from Topology, Route Patterns, Distance, relay counts, neighbours and coverage.
- **One-time ingestor migration** restores First Seen and advert count of nodes that returned from `inactive_nodes` (#2647).
- **The Uncertain status is gone** (#2593), and **Relay Airtime Share uses the radio setting observers report** unless `analytics.loraPreset` sets it (#2672).
- **API:** scope audit `no-flood` is now `empty` (#2702); `/api/perf` drops `walPages` (#2667); `/api/resolve-hops` drops its guess fields (#2596). See the notes for the full list.
- **Page audit:** packet detail, observers, channels and analytics labels, windows and units say what the number covers (#2600, #2602, #2631 to #2673, #2703 to #2705). Pushover title (#2576), calmer Live page (#2536).

## [3.20.1] - 2026-12-09

See [docs/release-notes/v3.20.1.md](docs/release-notes/v3.20.1.md) for the full notes. 6 commits since v3.20.0: 5 fix, 1 docs. Security release.

### Highlights
- **One unauthenticated request with a negative `offset` could freeze the server until a restart** (v3.15.0 to v3.20.0) - fixed; reported privately by inwmesh-dev. **Upgrade every public instance.**
- **A panic can no longer leave the packet-store lock held** - 29 request regions release it by `defer`, and five background recomputers log the panics they recover.

## [3.20.0] - 2026-12-08

See [docs/release-notes/v3.20.0.md](docs/release-notes/v3.20.0.md) for the full notes. 72 commits since v3.19.0: 38 fix, 16 feat, 6 perf, 6 docs, 4 test, 1 ci, 1 refactor.

### Highlights
- **The ingestor rebuilds the observation dedup index before it ingests** (#2551) - measured 6 min 44 s on 6.4M observations and 19 min 01 s on 19.9M; no ingest meanwhile. A rollback needs a pre-upgrade copy of the analyzer database. **Plan a quiet hour on a large database.**
- **`users.db` migrates from schema v10 to v14 with user accounts on** (#2447, #2455, #2568, #2570) - a v3.19.x binary refuses it afterwards, so keep the pre-upgrade copy for a rollback.
- **`packetStore.maxMemoryMB` keeps the newest packets and sizes its window by their observations** (#2523, #2558, #2545) - a capped store can hold fewer packets on a mesh with many observers.
- **Broken frames, TX reports and undecryptable channel packets no longer count as evidence** (#2538, #2491, #2486, #2497, #2397) - some counts and Last Heard change.
- **Mobile push and Pushover alerts** (#2447, #2455, #2528), **approval for additional repeater claimers** (#2568, #2570), **tropospheric ducting overlay** (#2436), **observer comparison** (#2492), **Neighbor Rank** (#2457), **catalogue keys** (#2366). All opt-in.

## [3.19.0] - 2026-11-24

See [docs/release-notes/v3.19.0.md](docs/release-notes/v3.19.0.md) for the full notes. 32 commits since v3.18.0: 14 fix, 8 feat, 5 test, 2 ci, 2 docs, 1 refactor.

### Highlights
- **The ingestor rebuilds the analyzer `observers` table once** (#2407, #2445) - an explicit `idx` primary key; local indexes, triggers and views are kept. It refuses, and ingestor and server stop, on a column CoreScope did not create or a NULL `id`; v3.18.0 still starts then. **Check before upgrading if you changed `observers` by hand.**
- **The content-hash migration from #787 now runs, in the ingestor** (#2409) - only changes old installs with data from before April 18; restart the server if its log line asks.
- **`users.db` migrates to schema v10 with user accounts on** (#2429) - a v3.18.x binary refuses it afterwards, so keep the pre-upgrade copy for a rollback.
- **SNR per node from direct receptions only** (#2451, #2452, #2453, #2454) - Avg SNR, signal grade and "Heard By, direct" change; nodes nobody heard directly show no SNR. `topHops[].bestSnr`, `topHops[].medianSnr` and `hopsVsSnr` are removed from the API.
- **Planner Coverage tab** (#2406), **more map providers and your own tile servers** (#2434), **plain SMTP for account mail plus a test mail** (#2466), **repeater claims from mobile apps** (#2429, #2430). All opt-in.
- **Rows lost at startup** (#2408) and **ingest stopping after a broker restart** (#2413) are fixed.

## [3.18.0] - 2026-11-17

See [docs/release-notes/v3.18.0.md](docs/release-notes/v3.18.0.md) for the full notes. 11 commits since v3.17.0: 5 fix, 3 feat, 1 test, 1 refactor, 1 docs.

### Highlights
- **`users.db` migrates to schema v9 with user accounts on** (#2415) - a v3.17.x binary refuses it afterwards, so keep the pre-upgrade copy for a rollback.
- **The UI's live feed connects to `/ws` instead of `/`** (#2383) - a reverse proxy that forwards WebSocket upgrades only on `/` must forward `/ws` too.
- **Radio line of sight on packet routes and a repeater planner** (#2391) - SRTM terrain, in memory only. Opt-in (`los`, `planner`).
- **Repeater info and claims** (#2415, #2416, #2417) - height, gain, power, status and notes per repeater, edited by registered users. Needs user accounts.
- **Three ways to deploy the UI** (#2383) - all-in-one as today, a separate web container, or a static host against a server on another origin.
- **Memory after eviction** (#2327) and **map tile overrides on every page** (#2386).

No manual migration step.

## [3.17.0] - 2026-11-11

See [docs/release-notes/v3.17.0.md](docs/release-notes/v3.17.0.md) for the full notes. 24 commits since v3.16.0: 11 fix, 5 docs, 4 feat, 2 test, 1 ui, 1 chore.

### Highlights
- **Neighbour reports hide blacklisted and hidden nodes** (#2357) - the only change visible without configuring anything; reported totals and stored reports are unchanged.
- **Map markers after a saved position past 180 degrees** (#2378) and **native arm64 image builds** (#2359) - fixes for problems operators reported on v3.16.0.
- **A UI on another origin** (#2362) - `corsAllowedOrigins` wildcards for preview deployments, case-insensitive matching, exposed `Retry-After` and `X-CoreScope-Load-Status`. Opt-in.
- **Map**: historical foreign-advert flag (#2371) and deep links to a chosen path view (#2376); node pages link to the map and packets (#2295).
- **CoreDrive RX QR code on the Coverage page** (#2389) with `clientRxCoverage.appUrl`. Opt-in.

No manual migration step.

## [3.16.0] - 2026-10-29

See [docs/release-notes/v3.16.0.md](docs/release-notes/v3.16.0.md) for the full notes. 47 commits since v3.15.0: 23 fix, 9 feat, 6 docs, 2 test, 2 perf, 2 ci, 1 ui, 1 deps, 1 chore.

### Highlights
- **Relay hops refresh Last Heard only when they can be one node alone** (#2334, #2308, #2298) - the ingestor now uses the same rule as the server, and only flood hops count. On a 1-byte mesh relay hops practically stop refreshing Last Heard (0 of 506,545 one-byte hop instances in a production sample had a unique prefix). "Actively relaying" needs certain evidence (#2336). **Operator awareness required.**
- **`users.db` migrates to schema v8 with user accounts on** (#2306, #2348) - a v3.15.x binary refuses it afterwards, so keep the pre-upgrade backup for a rollback.
- **Go 1.26 to build from source, runtime image on Alpine 3.24** (#2297) - dependency updates for security advisories.
- **Optional personal MQTT logins for observers** (#2306, #2347, #2348, #2349) - per-user broker logins through EMQX hooks, a credentials mail per uploader, and a lock-out of the shared login for moved observers.
- **Observer neighbour reports and the radio setting per observation** (#2300, #2292) - created automatically; Leaflet and Chart.js are served from `vendor/` instead of unpkg.com (#2299).

No manual migration step: three new analyzer tables are created at the first start.

## [3.15.0] - 2026-10-22

See [docs/release-notes/v3.15.0.md](docs/release-notes/v3.15.0.md) for the full notes. 77 commits since v3.14.0: 27 fix, 23 perf, 19 feat, 3 test, 2 ci, 2 docs, 1 chore.

### Highlights
- **Last Heard and node status count only certain evidence** (#2261, #2262, closes #2260) - a shared 1-byte relay hop no longer keeps a silent repeater "Active". New status `uncertain`. **Operator awareness required**: statuses, `last_heard` and offline mails change after the upgrade.
- **`users.db` migrates to schema v6 with user accounts on** (#2174) - a v3.14.x binary refuses it afterwards, so keep the pre-upgrade backup for a rollback.
- **The ingestor runs a key backfill at every start** (#2133) and refreshes planner statistics at most once per 24 h (#2158).
- **Optional LoRa radio settings per node** (#2209, #2210), observer TX airtime (#2208), companion linking (#2174 to #2176), adaptive offline mails (#2262).
- **Packet store memory and request latency** (#2146 and 23 perf commits) - e.g. startup to ready 31 s to 21 s (#2181), `/api/nodes` p95 165.4 to 114.4 ms (#2165).

No manual migration step.

## [3.14.0] - 2026-10-08

See [docs/release-notes/v3.14.0.md](docs/release-notes/v3.14.0.md) for the full notes. 23 commits since v3.13.1: 13 fix, 8 feat, 1 ci, 1 docs.

### Highlights
- **Optional user accounts, off by default** (#2129, #2130, #2138 to #2141) - accounts and roles, settings sync across devices, an admin area with an audit log, hashtag channel proposals with admin approval, mail notifications for watched nodes, data export and daily `users.db` backups. Setup: `docs/user-guide/accounts.md`.
- **New limits on unauthenticated endpoints** (#2119, #2120, #2122, #2123, #2127) - requests above them now get 400 or 429 instead of an answer. **Operator awareness required** for API clients that send long `nodes=` lists.
- **`traffic_share_score` drops after the upgrade and no longer drifts with uptime** (#2117).
- **Regional `/api/nodes` queries no longer exhaust the database pool** (#2114, #2115) - 154.8 s to 37 ms for an uncached region set.

No manual migration step. With user management off, no new file or table is created.

## [3.13.1] - 2026-10-04

See [docs/release-notes/v3.13.1.md](docs/release-notes/v3.13.1.md) for the full notes. 1 commit since v3.13.0: 1 fix.

### Highlights
- **Node-discover replies count as coverage** (#2111) - a CoreDrive RX companion's discover replies were dropped from `client_receptions`, so the coverage page showed nothing for them. On a deployment that has had the fix since August they are 44% of coverage rows over 7 days. Replies received before the upgrade are not recovered.

No manual migration step, no configuration change.

## [3.13.0] - 2026-10-04

See [docs/release-notes/v3.13.0.md](docs/release-notes/v3.13.0.md) for the full notes. 16 commits since v3.12.0: 10 fix, 4 test, 2 feat.

### Highlights
- **The first start backfills advert route evidence in the background, and flood counts read low until it finishes** (#2088) - measured at 24m 1s on 16.8M observations and 36m 23s on 16.5M on a busier host. Startup and ingest do not wait for it. Runs once per database and resumes after a restart. **Operator awareness required.**
- **Adverts are split by the route they arrived on** (#2088, #2085) - flood, direct with an empty path, or mixed, in Analytics and on node detail.
- **Path hops are resolved with the observer that heard them** (#2099) - with one per-path warning in the packets list when hops stay ambiguous.
- **A compact packets table with a Full Names toggle** (#2090).
- **Channel unread counts and key-only channels survive a list refresh** (#2096).

No manual migration step: `advert_route_evidence` is created at boot.

## [3.12.0] - 2026-09-26

See [docs/release-notes/v3.12.0.md](docs/release-notes/v3.12.0.md) for the full notes. 29 commits since v3.11.0: 15 fix, 5 test, 3 perf, 3 feat, 2 ci, 1 chore.

### Highlights
- **The first start after this release runs `ANALYZE`, and ingest stalls while it does** (#2058) - measured at 3m43.9s on a 9.4 GB database, once per database, buffered with nothing dropped. It buys 25% fewer pages read on the region-filtered channel query (143,442 to 107,429). Set `db.analysisLimit` negative to skip it. **Operator awareness required**, and worth picking the moment on a busy instance.
- **`maxMemoryMB` eviction actually triggers** (#2035) - path, decode-cache and dedup-key bytes were unaccounted, so the measured footprint stayed under the configured limit and eviction never fired. Instances relying on that limit will evict where they previously grew.
- **Reception is attributed more honestly** (#2057, #2063, #2064) - zero-hop adverts count as direct reception, Heard By lists only observers that heard the node on air, and its empty state no longer claims the node is out of range.
- **Each observation carries its own wire bytes** (#1999) - the packet detail API handed every observation the same canonical frame.
- **CoreDrive RX region answers are stored** (#2047) - `node_declared_regions` was read but created by nothing, so the Scope Audit described a source that never arrived. Opt-in through `clientRegions`, kept with position, repeater clock and per-collector history.
- **Eight E2E suites had no runner at all** (#2045, #2053) - the aggregate reported a pass while skipping them.

No manual migration step: `node_declared_regions` (#2047) and `sqlite_stat1` (#2058) are both created at boot.

## [3.11.0] - 2026-09-16

Released and deployed, but it never received a changelog entry at the time; this one is written after the fact and there is no `docs/release-notes/v3.11.0.md`. 52 commits since v3.10.1: 27 fix, 16 feat, 4 test, 2 perf.

### Highlights
- **Network-wide Scope Audit page** (#1976), with declared-region verification against a repeater's own traffic (#1990), unnameable-traffic accounting (#1987), and opt-in region keys derived from what nodes declare (#1989).
- **SQLite driver swapped** from `modernc.org/sqlite` to `mattn/go-sqlite3`, cross-built with zig (#1992). This makes the build cgo-dependent.
- **Map colours and filters repeaters by scope-configuration state** (#2006), and filters repeaters by region name (#1862).
- Analytics additions: retransmission pressure over time (#1699), scope adverts by node role (#1979), per-node hop-count statistics (#1812).
- The scope-match tally survives ingestor restarts (#2002).

## [3.10.1] - 2026-09-04

v3.10.0 was tagged and withdrawn before any container image or release asset was published; nothing was ever available under that number. Same release, next number.

See [docs/release-notes/v3.10.1.md](docs/release-notes/v3.10.1.md) for the full notes. 111 commits since v3.9.2, all substantive (no coverage bumps in this range).

### Highlights
- **CARTO basemaps need an API key now** (#1919, #1926) - unauthenticated tiles come back watermarked with HTTP 200, so this failed silently. Set `map.tiles.providers.carto.key`. **Operator action required.**
- **Relay `last_seen` is written again** (#1854) - the server-side touch had been a no-op since the `mode=ro` refactor, so it had degraded into an advert timestamp.
- **Opt-in RF telemetry from mobile clients** (#1905, #1906) - full-packet RF observations and RF environment samples along a GPS track. Both default OFF.
- **Path-trust threshold for hop attribution** (#1841, #1863) - `pathTrust.minHashBytesForMapping`, shipped at default 1 so nothing changes on upgrade.
- **Three E2E "flakes" were real product bugs** (#1940, #1944, #1945) - Live view toggles inert for ~100 ms, colour picker arrow keys undone by a deferred focus, analytics filter discarded by a theme-refresh.

### API
- `/api/paths/inspect` marks a candidate as `speculative` when any hop falls below `pathTrust.minHashBytesForMapping`; consumers can tell this apart from score-based speculation through `evidence.perHop[].trusted`.
- New per-node fields: `flood_advert_count_7d` (#1831), `unscoped_relay_count_24h` (#1823).
- New endpoint `/api/nodes/resolve` (#1728).

### Retention
- New `observerPurgeDays` for hard-deleting long-inactive observers, disabled by default (#1886).
- New windows for the opt-in client tables: `retention.clientRxDays`, `clientRxObsDays`, `clientRfDays`.

### CI
- Documentation-only changes skip the pipeline, with root-level markdown covered by the filter (#1949, #1950).
- Container images are published on a tag ref and not only on a `push` event, so the release fallback in `release-fast-path.yml` can actually publish (#1951).

## [3.9.1] — 2026-06-12

Patch release on top of v3.9.0 — v3.9.0's container image never published (Playwright flake gated Docker build). See [docs/release-notes/v3.9.1.md](docs/release-notes/v3.9.1.md).

### 🎨 Accessibility
- **WCAG AA contrast pass** (#1676, f0addfda) — two-tier CSS palette; muted-text ≥4.5:1 in both themes; unknown-repeater chip fixed (2.75:1 → 4.95:1). Closes #1671. Partial fix for #1668.

### 🧪 Test stability
- **Slideover E2E flake fix** (#1663+followups, f06359d7) — tightened selectors, bumped data-row wait. Fixes #1662.

## [3.9.0] — 2026-06-12

See [docs/release-notes/v3.9.0.md](docs/release-notes/v3.9.0.md) for the full notes. 257 commits since v3.8.3 (72 substantive + 185 coverage bumps).

### ✨ Highlights
- **Relay timelines survive an ingestor restart** (#1643) — relay-hop attribution is rebuilt from `path_json` on cold load.
- **Observer Compare is first-class** (#1642, #1645, #1647) — three new entry points + Tufte-grade compare page with state-preserving multi-select.
- **Emoji → Phosphor icon migration** (#1648, #1649–#1654) — every UI emoji replaced with theme-tinted Phosphor sprites, lint-gated.
- **Per-node Reach page + API** (#1627) — `GET /api/nodes/{pubkey}/reach` with cache invalidation on blacklist changes (#1636).
- **Hashtag channels catalogue integration** (#1656) — public hashtag channels appear without manual config.
- **Operator-customizable name-prefix hiding** (#1655) — new `hiddenNamePrefixes` config (default `["🚫"]`).

### ⚙️ Config
- New: `hiddenNamePrefixes`, `liveMap.maxNodes`, `runtime.maxMemoryMB`, configurable observer-health thresholds, `branding.homeUrl`, customizer disabled-tabs.

### 📝 Documentation Corrections (carried from prior [Unreleased])
- **PR #1324 historical record correction** (#1387) — the merged PR #1324 body referenced four tests that do NOT exist in master: `TestMultibyteCapPersistRoundTrip`, `TestMultibyteCapPersistSkipsUnknown`, `TestMaybePersistCoalesces`, and a `TryLock` coalescing test. The actual tests that landed are `TestRunMultibyteCapPersist_AppliesSnapshot` and `TestRunMultibyteCapPersist_NoSnapshot_NoOp`. See issue #1386 for the corrective test additions (round-trip, unknown-key skip, coalescing).

## [3.7.2] — 2026-05-06

Hotfix release branched from `v3.7.1`. Cherry-picks PR #1121 only — no other changes.

### 🐛 Bug Fixes
- **Ingestor: backfill infinite loop on `path_json='[]'` rows** (#1119, #1121) — `BackfillPathJSONAsync` re-selected observations whose `path_json` was already `'[]'`, rewrote them to `'[]'`, and looped forever. The migration marker was never recorded and the ingestor sustained 2–3 MB/s WAL writes at idle (~76% CPU in `sqlite.Exec`). Fix: drop `'[]'` from the WHERE clause so the loop terminates after one full pass and the `backfill_path_json_from_raw_hex_v1` marker is written.

## [2.5.0] "Digital Rain" — 2026-03-22

### ✨ Matrix Mode — Full Cyberpunk Map Theme
Toggle **Matrix** on the live map to transform the entire visualization:
- **Green phosphor CRT aesthetic** — map tiles are desaturated and re-tinted through a `sepia → hue-rotate(70°) → saturate` filter chain, giving roads, coastlines, and terrain a faint green wireframe look against a dark background
- **CRT scanline overlay** — subtle horizontal lines with a gentle flicker animation across the entire map
- **Node markers dim to dark green** (#008a22 at 50% opacity) so they don't compete with packet animations
- **Forces dark mode** while active (saves and restores your previous theme on toggle off)
- **Disables heat map** automatically (incompatible visual combo)
- **All UI panels themed** — feed panel, VCR controls, node detail all go green-on-black with monospace font
- New markers created during Matrix mode (e.g. VCR timeline scrub) are automatically tinted

### ✨ Matrix Hex Flight — Packet Bytes on the Wire
When Matrix mode is enabled, packet animations between nodes show the **actual hex bytes from the raw packet data** flowing along the path:
- **Real packet data** — bytes come from the packet's `raw_hex` field, not random/generated
- **White leading byte** with triple-layer green neon glow (`text-shadow: 0 0 8px, 0 0 16px, 0 0 24px`)
- **Trailing bytes fade** from bright to dim green, shrinking in size with distance from the head
- **Scrolls through all bytes** in the packet as it travels each hop
- **60fps animation** via `requestAnimationFrame` with time-based interpolation (1.1s per hop)
- **300ms fade-out** after reaching the destination node
- Replaces the standard contrail animation; toggle off to restore normal mode

### ✨ Matrix Rain — Falling Packet Columns
A separate **Rain** toggle adds a canvas-rendered overlay of falling hex byte columns, Matrix-style:
- **Each incoming packet** spawns a column of its actual raw hex bytes falling from the top of the screen
- **Fall distance proportional to hop count** — 4+ hops reach the bottom of the screen; a 1-hop packet barely drops. Matches the real mesh network: more hops = more propagation = longer rain trail
- **Fall duration scales with distance** — 5 seconds for a full-screen drop, proportional for shorter
- **Multiple observations = more rain** — each observation of a packet spawns its own column, staggered 150ms apart. A packet seen by 8 observers creates 8 simultaneous falling columns with ±1 hop variation for visual variety
- **Leading byte is bright white** with green glow; trailing bytes progressively fade to green
- **Entire column fades out** in the last 30% of its lifetime
- **Canvas-rendered at 60fps** — no DOM overhead, handles hundreds of simultaneous drops
- **Works independently or with Matrix mode** — combine both for the full effect
- **Replay support** — the ▶ Replay button on packet detail pages now includes raw hex data so replayed packets produce rain

### 🐛 Bug Fixes
- **Fixed null element errors in Matrix hex flight** — `getElement()` returns null when DivIcon hasn't been rendered to DOM yet during fast VCR replay
- **Fixed animation null-guard cascade** — `pulseNode`, `animatePath`, and `drawAnimatedLine` now bail early if map layers are null (stale `setInterval` callbacks after page navigation)
- **Fixed WS broadcast with null packet** — deduplicated observations caused `fullPacket` to be null in WebSocket broadcasts
- **Fixed pause button crash** — was killing WS handler registration
- **Fixed multi-select menu close handler** — null-guard for missing elements

### ⚡ Technical Notes
- Matrix hex flight uses Leaflet `L.divIcon` markers for each character — the smoothness ceiling is Leaflet's DOM repositioning speed. CSS transitions were tested but caused stutter due to conflicts with Leaflet's internal transform updates.
- Matrix Rain uses a raw `<canvas>` overlay at z-index 9998 for zero-DOM-overhead rendering. Each drop is a simple `{x, maxY, duration, bytes, startTime}` struct rendered in a single `requestAnimationFrame` loop.
- Map tile tinting applies CSS filters to `.leaflet-tile-pane` and green overlays via `::before`/`::after` pseudo-elements on the map container (same element as `.leaflet-container`, so selectors use `.matrix-theme.leaflet-container` not descendant `.matrix-theme .leaflet-container`).

## [2.4.1] — 2026-03-22

Hotfix release for regressions introduced in v2.4.0.

### Fixed
- Packet ingestion broken: `insert()` returned undefined after legacy table removal, causing all MQTT packets to fail silently
- Live packet updates not working: pause button `addEventListener` on null element crashed `init()`, preventing WS handler registration
- Pause button not toggling: event delegation was on `app` variable not in IIFE scope; moved to `document`
- WS broadcast had null packet data when observation was deduped (2nd+ observer of same packet)
- Multi-select filter menu close handler crashed on null `observerFilterWrap`/`typeFilterWrap` elements
- Live map animation cleanup crashed with null `animLayer`/`pathsLayer` after navigating away (setInterval kept firing)

## [2.4.0] — 2026-03-22

UI polish, client-side filtering, time window selector, DB cleanup, and bug fixes.

### Added
- Observation-level deeplinks (`#/packets/HASH?obs=OBSERVER_ID`)
- Observation detail pane (click any child row for its specific data)
- Observation sort: Observer / Path ↑↓ / Time ↑↓ with persistent preference
- Ungrouped mode flattens all observations into individual rows
- Sort help tooltip (ⓘ) explaining each mode
- Distance/Range analytics tab with haversine calculations
- View on Map buttons for distance leaderboard entries
- Realistic packet propagation mode on live map
- Packet propagation time in detail pane
- Replay sends all observations with realistic animation
- Paths-through section on node detail (desktop + mobile)
- Regional filters on all tabs (shared RegionFilter component)
- Favorites filter on live map (packet-level, not node markers)
- Configurable map defaults via `config.json`
- Hash prefix labels on map with spiral deconfliction + callout lines
- Channel rainbow table (pre-computed keys for common names)
- Zero-API live channel updates via WebSocket
- Channel message dedup by packet hash
- Channel name tags (blue pill) in packet detail column
- Shareable channel URLs (`#/channels/HASH`)
- API key required for POST endpoints
- HTTPS support (lincomatic PR #105)
- Graceful shutdown (lincomatic PR #109)
- Filter bar: logical grouping, consistent 34px height, help tooltips
- Multi-select Observer and Type filters (checkbox dropdowns, OR logic)
- Hex Paths toggle: show raw hex hash prefixes vs resolved node names
- Time window selector (15min/30min/1h/3h/6h/12h/24h/All) replaces fixed packet count limit
- Pause/resume button (⏸/▶) for live WebSocket updates with buffered packet count
- localStorage persistence for all filter/view preferences

### Changed
- Channel keys: plain `String(channelHash)`, `hashChannels` for auto-derived SHA256
- Node region filtering uses ADVERT-based index (accurate local presence vs mesh-wide routing)
- Header row reflects first sorted observation's data
- Max hop distance filter: 1000km → 300km (LoRa record ~250km)
- Route view labels use deconflicted divIcons
- Channels page hides encrypted messages, shows only decrypted
- Dark mode: active filter buttons retain accent styling
- Region dropdown: `IATA - Friendly Name` format, proper sizing
- Observer/Type filters are pure client-side (no API calls on filter change)
- Packet loading: time-window based (`since`) instead of fixed count limit
- Header row shows matching observer when observer filter is active

### Removed
- Legacy `packets` and `paths` database tables (auto-migrated on startup)
- Redundant server-side type/observer filtering (client filters in-memory)

### Fixed
- Header row showed longest path instead of first observer's path
- Observer/path mismatch when earlier observation arrives later
- Auto-seeding fake data on empty DB (now requires `--seed` flag)
- Channel "10h ago" bug (used stale `first_seen` instead of current time)
- Stale UI: wrong ID type for packet lookup after insert
- ADVERT timestamp validation rejecting valid nodes
- Channels page API spam on every WS update
- Duplicate observations in expanded view
- Analytics RF 500 error (stack overflow with 193K observations)
- Region filter SQL using non-existent column
- Channel hash: decimal→hex, keyed by decrypted name
- Corrupted repeater entries (ADVERT validation at ingestion)
- Hash_size: uses newest ADVERT, precomputed at startup
- Tab backgrounding: skip animations, resume cleanly
- Feed panel position (obscured by VCR bar)
- Hop disambiguation anchored from sender origin
- Packet hash case normalization for deeplinks
- Critical: packet ingestion broken after legacy table removal (`insert()` returned undefined)
- Sort help tooltip rendering (CSS pseudo-elements don't support newlines)

### Performance
- `/api/analytics/distance`: 3s → 630ms
- `/api/analytics/topology`: 289ms → 193ms
- `/api/observers`: 3s → 130ms
- `/api/nodes`: 50ms → 2ms (precomputed hash_size)
- Event loop max: 3.2s → 903ms (startup only)
- Pre-warm yields event loop via `setImmediate`
- Client-side hop resolution
- SQLite manual PASSIVE checkpointing
- Single API call for packet expand (was 3)

## [2.3.0] - 2026-03-20

### Added
- **Packet Deduplication**: Normalized storage with `transmissions` and `observations` tables — packets seen by multiple observers are stored once with linked observation records
- **Observation count badges**: Packets page shows 👁 badge indicating how many observers saw each transmission
- **`?expand=observations`**: API query param to include full observation details on packet responses
- **`totalTransmissions` / `totalObservations`**: Health and analytics APIs return both deduped and raw counts
- **Migration script**: `scripts/migrate-dedup.js` for converting existing packet data to normalized schema
- **Live map deeplinks**: Node detail panel links to full node detail, observer detail, and filtered packets
- **CI validation**: `setup-node` added to deploy workflow for JS syntax checking

### Changed
- In-memory packet store restructured around transmissions (primary) with observation indexes
- Packets API returns unique transmissions by default (was returning inflated observation rows)
- Home page shows "Transmissions" instead of "Packets" for network stats
- Analytics overview uses transmission counts for throughput metrics
- Node health stats include `totalTransmissions` alongside legacy `totalPackets`
- WebSocket broadcasts include `observation_count`

### Fixed
- Packet expand showing only the collapsed row instead of individual observations
- Live page "Heard By" showing "undefined pkts" (wrong field name)
- Recent packets deeplink using query param instead of route path
- Migration script handling concurrent dual-write during live deployment

### Performance
- **8.19× dedup ratio on production** (117K observations → 14K transmissions)
- RAM usage reduced proportionally — store loads transmissions, not inflated observations
