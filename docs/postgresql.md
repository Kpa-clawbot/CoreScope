# PostgreSQL

CoreScope's measurement database (packets, nodes, observers, and the rest) can live in
SQLite or in PostgreSQL. SQLite is the default and needs no changes. PostgreSQL is an
explicit choice, and nothing migrates automatically. Both backends use the same binaries;
configuration picks one.

This guide covers choosing, setting up, moving to and from, backing up and troubleshooting
a PostgreSQL install. For SQLite maintenance (WAL, auto-vacuum) see the
[Database guide](user-guide/database.md).

- [When to choose PostgreSQL](#when-to-choose-postgresql)
- [Requirements](#requirements)
- [How it works](#how-it-works)
- [Set up with Docker Compose](#set-up-with-docker-compose)
- [Set up without Compose](#set-up-without-compose) (includes the Docker image and Kubernetes)
- [Moving an existing SQLite install](#moving-an-existing-sqlite-install)
- [Switching back to SQLite](#switching-back-to-sqlite) (includes leaving a multi-replica Kubernetes deployment)
- [Upgrading](#upgrading)
- [Backups and restore](#backups-and-restore)
- [What is SQLite-only](#what-is-sqlite-only)
- [Monitoring](#monitoring)
- [Troubleshooting](#troubleshooting)

## When to choose PostgreSQL

Stay on SQLite unless you have a reason. It is one file, needs no extra service, and is the
most exercised path.

Consider PostgreSQL when:

- The install is large or keeps data for a long time, and SQLite's single writer plus its
  maintenance passes (retention prunes, `ANALYZE`, `VACUUM`) stall ingest.
- You already run PostgreSQL and its backup tooling and would rather manage one kind of
  database.

There is no general claim that PostgreSQL is faster. In one operator soak test of an earlier
implementation, retention pruning ran about 2.5x faster on PostgreSQL; choose by workload and
hosting, not by that number.

The result of every API call is the same on both backends. A few SQLite-specific features stay
on SQLite (see [What is SQLite-only](#what-is-sqlite-only)). The optional user accounts live in
a SQLite file, `users.db`, unless you move them into PostgreSQL too (see
[User accounts in PostgreSQL](#user-accounts-in-postgresql)).

## Requirements

- PostgreSQL 16 or newer (tested on 17). The ingestor refuses an older server.
- `psql` 15 or newer on the machine that runs `scripts/postgres-roles.sh` (the script reads
  passwords with `\getenv`). The `postgres:17-alpine` image used by the Compose override
  already has it.
- For moving data: `corescope-migrate`. The Docker image ships it at `/app/corescope-migrate`; otherwise build it from `cmd/migrate`.

## How it works

CoreScope runs with two PostgreSQL roles, and the split is enforced, not advisory.

| Role | Used by | Needs |
|------|---------|-------|
| Writer (default `corescope_writer`) | Ingestor | Owns the database and schema. It creates and migrates the schema (versioned migrations recorded in `schema_version`, applied under a PostgreSQL advisory lock). |
| Reader (default `corescope_reader`) | Server | `USAGE` on the schema and `SELECT` on its tables, plus membership in the group role below. Nothing else. |
| `corescope_control_client` (fixed name, `NOLOGIN` group role) | Server, through the reader | `SELECT` and `INSERT` on the geo-prune request and multibyte-snapshot tables and `SELECT` on the prune results, all in the `corescope_control` schema. |

The ingestor is the only process that writes measurement data, as it is with SQLite. It keeps
one writer connection on PostgreSQL too, because the server follows new rows by "id greater
than the last one seen" and ids must therefore commit in increasing order.

The server and the ingestor share no files on PostgreSQL. What used to travel through files
goes through the database instead:

- geo-prune requests and results, and the multibyte-capability snapshot, through the
  `corescope_control` schema (the server inserts a request; the ingestor performs the deletion
  and stores the result),
- the ingestor's statistics (perf page, `/api/healthz` ingest liveness, `/api/mqtt/status`)
  through the `ingestor_stats` table.

The server writes only those control rows, through a separate pool of at most two connections
(plus the account store's own connection, when accounts are in PostgreSQL; see
[User accounts in PostgreSQL](#user-accounts-in-postgresql)).
Its main pool stays forced read-only. The control pool is opened only when the server's role is a
member of `corescope_control_client` and that group holds exactly the control grants above; the
ingestor re-applies those grants at every start. If not, the server still starts, logs one
warning, answers the geo-prune endpoints with 503 and does not publish the multibyte snapshot
(see [Troubleshooting](#troubleshooting)). Measurement writes are still refused at startup.

The server is read-only:

- It sets `default_transaction_read_only=on` on every connection.
- At startup it checks the privileges of its role and **refuses to start** if that role holds
  `INSERT`, `UPDATE`, `DELETE` or `TRUNCATE` on any table in its schema. Ownership, superuser
  and privileges inherited through role membership all count. It applies the same rule to the
  `corescope_control` schema: any write power there other than through
  `corescope_control_client` also refuses startup. The error prints the `GRANT`
  statements for a suitable read-only role.
- It also refuses to start when the schema is missing or older than it expects. Start the
  ingestor first.

`scripts/postgres-roles.sh` creates both roles and the database. Run it rather than writing
the grants by hand.

## Set up with Docker Compose

`docker-compose.postgres.yml` is an override for `docker-compose.yml`. It adds:

- a `postgres` service (`postgres:17-alpine`, data in the named volume `postgres-data`),
- a one-shot `postgres-init` service that runs `scripts/postgres-roles.sh` on every `up`
  (it is idempotent, so each start re-applies the roles' passwords and grants),
- `DB_DRIVER=postgres`, `DISABLE_INGESTOR=true` and only the reader DSN (`DB_DSN_SERVER`) on
  `prod`, which now runs Caddy, Mosquitto and the server,
- an `ingestor` service: the same image running `/app/corescope-ingestor` alone, with the writer
  DSN. It runs as a non-root uid (`INGESTOR_UID`, default 1000) with the share group added
  (gid `CORESCOPE_SHARE_GID`, default 61001), read-only, all capabilities dropped. It joins
  `prod`'s network namespace, so `mqtt://localhost:1883` in `config.json` still reaches the
  broker, and it mounts the same data directory.

The two containers are the security boundary for the writer credential: it is never in `prod`'s
environment or files. Because `ingestor` shares `prod`'s network namespace, restarting or
recreating `prod` alone leaves the ingestor attached to a dead namespace. Use
`docker compose -f docker-compose.yml -f docker-compose.postgres.yml up -d`, which restarts
both, not `docker restart` on `prod`.

1. Add three secrets to `.env`. Generate each one, for example with `openssl rand -hex 24`;
   the DSNs carry them unencoded, so keep them to URL-safe characters.

   ```
   POSTGRES_PASSWORD=<postgres-superuser-password>
   CORESCOPE_WRITER_PASSWORD=<writer-password>
   CORESCOPE_READER_PASSWORD=<reader-password>
   ```

   `POSTGRES_PASSWORD` is the `postgres` superuser, used only by `postgres-init`. Optional
   keys: `CORESCOPE_DB` (default `corescope`), `CORESCOPE_WRITER` (`corescope_writer`),
   `CORESCOPE_READER` (`corescope_reader`), `SERVER_RUN_AS_UID` (1001), `INGESTOR_UID` and
   `INGESTOR_GID` (1000), `CORESCOPE_SHARE_GID` (61001). The two uids must differ from each
   other and from 0.

2. Start the stack:

   ```bash
   docker compose -f docker-compose.yml -f docker-compose.postgres.yml up -d
   ```

   The ingestor creates the schema on its first start. Until it exists, the server refuses to
   start (see [Troubleshooting](#troubleshooting)).

3. Do **not** set `db.driver` or `db.dsn` in `config.json`. On PostgreSQL the database is chosen
   from the container's environment only (`DB_DRIVER`, `DB_DSN*`); a `config.json` that selects
   PostgreSQL, or contains a `dsn`, is refused at start.

`.env` lives beside the compose file and holds the writer password. Keep it out of git and make
it readable only by the account that runs Compose (`chmod 600 .env`). Do not put it, or any file
holding a DSN, in the data directory mounted at `/app/data`.

PostgreSQL is not published to the host; it is reachable only on the Compose network. To use
`psql` or `pg_dump` from the host, add this to the `postgres` service:

```yaml
    ports: ["127.0.0.1:5432:5432"]
```

Keep the `/app/data` mount. See [In the Docker image](#in-the-docker-image) for what the
container does with it on PostgreSQL (`/app/data/shared`, the separate server user). The server
and the ingestor no longer exchange files: prune requests, the multibyte snapshot and the
ingestor's statistics go through the database. What still needs the directory is `users.db` (and
its backups) when user accounts are enabled and kept in SQLite, plus the data directory's
`config.json`. With accounts in PostgreSQL the server writes nothing to disk.

If you already have SQLite data, copy it before the first start; see
[Moving an existing SQLite install](#moving-an-existing-sqlite-install).

## Set up without Compose

1. Provision the roles and database as a PostgreSQL superuser:

   ```bash
   export PG_ADMIN_URL='postgres://postgres@db.example.org:5432/postgres?sslmode=require'
   export PGPASSWORD='<superuser-password>'
   export CORESCOPE_WRITER_PASSWORD='<writer-password>'
   export CORESCOPE_READER_PASSWORD='<reader-password>'
   sh scripts/postgres-roles.sh
   ```

   | Variable | Default | |
   |----------|---------|---|
   | `PG_ADMIN_URL` | — | Superuser connection, URL or conninfo. Required. |
   | `CORESCOPE_DB` | `corescope` | Database name |
   | `CORESCOPE_WRITER` | `corescope_writer` | Writer role |
   | `CORESCOPE_WRITER_PASSWORD` | — | Required |
   | `CORESCOPE_READER` | `corescope_reader` | Reader role |
   | `CORESCOPE_READER_PASSWORD` | — | Required |
   | `CORESCOPE_ACCOUNTS` | `corescope_accounts` | Accounts role name (only with the next variable) |
   | `CORESCOPE_ACCOUNTS_PASSWORD` | unset | Optional. When set, also creates the accounts role and schema `corescope_users`; see [User accounts in PostgreSQL](#user-accounts-in-postgresql). Unset: neither is created. |

   Names must match `^[a-z_][a-z0-9_]{0,62}$`, must not start with `pg_`, and must not be an
   existing superuser. The script is idempotent and never drops anything: a second run resets
   both passwords and re-applies the grants, revoking any write privilege the reader has since
   been given. Passwords never appear on a command line or in the output, but a server with
   `log_statement=ddl` or `all` logs them as it would for any `ALTER ROLE`.

   The script also creates the group role `corescope_control_client` (fixed name, `NOLOGIN`)
   and grants it to the reader as the reader's only membership. The ingestor grants the group its
   privileges on the control tables at every start; the script grants the same when the tables
   already exist, so either may run first. That is how an **existing install gets the control
   role after an upgrade**: re-run the script with the same environment as at setup (it is safe to
   repeat), then restart the ingestor. Until then geo-prune and the multibyte snapshot are off
   (see [Troubleshooting](#troubleshooting)). The group role's name is fixed and cluster-wide, so
   the script refuses it as a writer or reader name.

   **One CoreScope install per database.** The `corescope_control` schema and `ingestor_stats`
   belong to the database, so everything connected to one database shares them: do not point two
   separate CoreScope installs at the same database (give each its own database, and its own
   writer and reader roles).

   It prints the two connection URLs without passwords:

   ```
   CORESCOPE_WRITER_URL=postgres://corescope_writer@db.example.org:5432/corescope
   CORESCOPE_READER_URL=postgres://corescope_reader@db.example.org:5432/corescope
   ```

   Host and port are the ones the admin connection reached. Replace them if the application
   connects through another address, and add `sslmode` yourself.

   The script refuses a `PG_ADMIN_URL` that contains a password: supply it with `PGPASSWORD` (as
   above) or `~/.pgpass`, so it never appears in `ps` or shell history. It also refuses to adopt
   a database or role that already exists but that it did not create, unless you set
   `CORESCOPE_ADOPT=1`; set that only when you mean to hand an existing database to CoreScope.

2. Point CoreScope at the database. The ingestor gets the **writer** DSN, the server the
   **reader** DSN, so the two processes need different values.

   | Setting | Meaning |
   |---------|---------|
   | `db.driver` in `config.json` | `postgres` (aliases `postgresql`, `pg`; `sqlite`, `sqlite3` or empty is SQLite) |
   | `db.dsn` in `config.json` | `postgres://user:pass@host:5432/dbname?sslmode=require` |
   | `DB_DRIVER` | Same as `db.driver` |
   | `DB_DSN` | Same as `db.dsn` |

   Precedence follows each binary's `DB_PATH` rule. In the ingestor the environment overrides
   `config.json`. In the server `config.json` wins and the environment only fills empty keys.
   Because each process needs its own DSN, the simplest setup is the environment, set per
   process from a file only that process's user can read (for example a systemd
   `EnvironmentFile=`):

   ```
   # /etc/corescope/ingestor.env   (mode 600, owned by the ingestor's user)
   DB_DRIVER=postgres
   DB_DSN=postgres://corescope_writer:<writer-password>@db.example.org:5432/corescope?sslmode=require

   # /etc/corescope/server.env     (mode 600, owned by the server's user)
   DB_DRIVER=postgres
   DB_DSN=postgres://corescope_reader:<reader-password>@db.example.org:5432/corescope?sslmode=require
   ```

   A password in a DSN that the binaries read from the config or the environment is acceptable
   (it is not on any command line), but keep those files out of git, out of world-readable
   locations and out of the data directory, and above all keep the writer's DSN away from the
   server's user.

   `db.dsn` must be a `postgres://` URL or a `keyword=value` string. If you use a shared
   `config.json` for both processes, do not put a DSN in it; use the environment.

3. Start the ingestor first, then the server.

   Percent-encode special characters in a password inside a URL (for example `@` as `%40`).

   | Optional setting | Default | Meaning |
   |------------------|---------|---------|
   | `db.statementTimeoutSec` | `120` | PostgreSQL only: the server's sessions get this `statement_timeout`, in seconds. `0` disables it; a negative value is a startup error. It is set in `config.json` (it is not a secret, so it may live there even where a `dsn` may not). |

### In the Docker image

On PostgreSQL, run the ingestor in its own container, as `docker-compose.postgres.yml` does:
the writer credential then never reaches the container that runs Caddy and the server.

| Container | Settings |
|-----------|----------|
| Ingestor (writer) | `DB_DRIVER=postgres`, `DB_DSN` (the writer DSN); run `/app/corescope-ingestor` directly |
| Server (reader) | `DB_DRIVER=postgres`, `DISABLE_INGESTOR=true`, `DB_DSN_SERVER` (or `DB_DSN`, the reader DSN) |

With `DISABLE_INGESTOR=true` the container has no ingestor, and refuses to start if
`DB_DSN_INGESTOR` is set. `DB_DSN`, `DB_DSN_INGESTOR`, `DB_DSN_SERVER` and `DB_PATH` must not
contain a double quote, a backslash or a newline; use a `postgres://` URL and percent-encode the
password. Keep DSNs out of `config.json`, version control and shell history; put them in `.env`
or a secret store.

**Single container (not recommended).** Running both services in one container still works: set
`DB_DSN_INGESTOR` (writer) and `DB_DSN_SERVER` (reader), each defaulting to `DB_DSN`, and the
entrypoint gives each process its own as `DB_DSN`. The container logs a warning, and it is not
the credential boundary: both DSNs are in the container, and Caddy runs as root.

Whichever layout, the entrypoint arranges the following on PostgreSQL:

- Postgres mode is decided from the container's environment only (`DB_DRIVER`, `DB_DSN*`). A
  `config.json` that selects PostgreSQL while the environment does not is refused, as is a
  `DB_DRIVER=sqlite` combined with a DSN.
- The server runs as its own account, `corescope-server`, with the uid in `SERVER_RUN_AS_UID`
  (default `1001`; set it in the container's environment, not in `.env`). It must not be 0 (or
  the ingestor's uid in the single-container layout). Its environment is an allow-list
  (`docker/server-exec.sh`), so `PG*`, `POSTGRES_*` and other secrets do not reach it. A new
  environment variable the server must read has to be added to that list.
- What the server writes to disk lives in **`/app/data/shared`**: `users.db` (with its
  `-wal`/`-shm` and `backups/`), only when accounts are enabled and not in PostgreSQL; the
  geo-prune and multibyte exchanges go through the database. The directory is group `corescope-share` (gid `CORESCOPE_SHARE_GID`, default 61001,
  above the range of ordinary users) and sticky. The ingestor's `DB_PATH` points into it (on
  PostgreSQL `DB_PATH` only locates local files such as `users.db`, not the database). A
  `users.db` left in `/app/data` by an earlier SQLite run is moved there, with its backups and
  any `users.db.push-relay*.json`; a later SQLite start moves it back (see
  [Switching back to SQLite](#in-the-docker-image-the-marker-and-usersdb)).
- If you set `userManagement.dbPath`, it must be under `/app/data/shared`; the entrypoint warns
  otherwise, because the server can write only there. (Unused when accounts are in PostgreSQL.)
- `DB_DSN_ACCOUNTS` (the accounts store, see
  [User accounts in PostgreSQL](#user-accounts-in-postgresql)) is passed to the server only.
  The ingestor never receives it.
- `config.json` must not contain a `dsn`: the container refuses to start. It is made group
  `corescope-share`, mode 0660, so the geo-filter editor can save into it and the ingestor can
  read it; `/app/data` itself is not opened up. It must be readable by the server user.
- `/app/data/.env` must **not** be readable by the server user (`chmod 600`); the container
  refuses to start otherwise.
- The empty-database guard (below) still checks your original SQLite file, through
  `CORESCOPE_SQLITE_GUARD_PATH` (`/app/data/meshcore.db` in the override; the entrypoint sets it
  from your `DB_PATH` in the single-container layout).
- Caddy's admin API is off in the image's Caddyfiles. A custom Caddyfile without a global
  `admin off` block gets a root-only admin socket and a warning at start; add
  `{ admin off }` at its top.

SQLite mode is unchanged: one account for both services and the database where it always was.

### Kubernetes and high availability

PostgreSQL is what lets CoreScope's read side scale out: any number of servers can read the same
database. The write side cannot. Plan the cluster around that asymmetry.

| Component | Replicas | Why |
|---|---|---|
| Ingestor | **exactly 1** | The only writer. Servers follow new rows by "id greater than the last one seen", which is complete only when ids commit in order — one writer, one connection. |
| Server | 2 or more | Read-only on measurement data (its only writes are control requests for the ingestor, see [How it works](#how-it-works)) and independent: each loads its own in-memory store from PostgreSQL and polls for new rows. No sticky sessions are needed; each pushes its own live feed over WebSocket. Verified with five replicas. |
| PostgreSQL | your HA setup | CoreScope needs one stable read-write endpoint (see below). |

> [!WARNING]
> **Never run more than one ingestor against the same database or broker.** Two ingestors
> insert the same packets twice over, commit ids out of order (the servers' live feed then
> silently skips rows), and both connect to MQTT with the same client id, so the broker
> disconnects each one whenever the other connects — they flap and ingest stalls. In practice
> this happens in three ways:
>
> 1. **The ingestor is a container in the server's Deployment** (the single-pod layout of a
>    small install). Scaling that Deployment to N starts N ingestors. Split them first.
> 2. **The ingestor's Deployment uses `RollingUpdate`.** A rollout starts the new pod before
>    stopping the old one. Use `strategy: Recreate`.
> 3. **Migrating from a combined pod to the split layout** while the old pods are still running:
>    the new ingestor and the old pods' ingestors overlap. Scale the old Deployment to 0 (or
>    remove its ingestor container) before starting the new ingestor Deployment.
>
> Never put a HorizontalPodAutoscaler on the ingestor.

**What "HA" means for each piece.** Server replicas make the UI and API survive pod and node
failures. The ingestor is recovered rather than replicated: if it
dies, Kubernetes restarts it. Its MQTT session is a clean session, so packets published while it
is down are not delivered to it later — a restart costs the seconds of traffic it was down for.
That is the trade-off for a single writer; there is no leader election to fail over to a hot
standby.

**No shared data volume.** On PostgreSQL the servers and the ingestor exchange everything through
the database (geo-prune requests and results and the multibyte snapshot in the
`corescope_control` schema, the ingestor's statistics in `ingestor_stats`). No `ReadWriteMany`
volume is needed, servers can be spread across nodes, and the pods need no volume at all. The one
exception is **user management with `users.db`**: by default the accounts are a SQLite file on
disk, written by the server. In that case mount a volume for the server and run a **single
server replica**; several replicas must not share that file. To run several replicas with
accounts, keep them in PostgreSQL instead (`userManagement.dsn` / `DB_DSN_ACCOUNTS`, see
[User accounts in PostgreSQL](#user-accounts-in-postgresql)): the pods then need no volume and
any number of replicas works.

**Control role.** The reader must belong to `corescope_control_client`, which
`scripts/postgres-roles.sh` creates. A cluster set up before this existed needs one re-run of the
script (see [Set up without Compose](#set-up-without-compose)); otherwise geo-prune answers 503.

**PostgreSQL itself.** Point both roles at the **primary** through a stable name — for example
the read-write service of a PostgreSQL operator (CloudNativePG's `<cluster>-rw`). Don't point
servers at a read replica: replication lag makes the live feed late and a lagging replica can be
behind the ingestor's own writes. Connections are ordinary pooled connections, so after a
failover new connections reach the new primary through the same name.

**Network.** Keep PostgreSQL on a `ClusterIP` service only, with a `NetworkPolicy` that admits just
the CoreScope pods (ingestor, servers) and the one-shot copy Job. On clusters whose policy
controller admits a new pod's IP asynchronously (k3s/kube-router), a pod's first connection can be
refused for a second or two; the binaries retry the first connect for up to 30 seconds.

**Roles and secrets.** Run `scripts/postgres-roles.sh` inside the PostgreSQL pod over its local
socket (`kubectl exec … sh -s < scripts/postgres-roles.sh`), with the passwords in that pod's
environment from a Secret, so they never appear on a command line. Keep the writer DSN in a Secret
key mounted **only** into the ingestor and the reader DSN only into the servers. With accounts in
PostgreSQL, also set `CORESCOPE_ACCOUNTS_PASSWORD` for that run and keep the accounts DSN in its
own Secret key (`accounts-dsn` below), mounted **only** into the servers: never into the ingestor.

**Moving data.** Run `corescope-migrate copy` as a one-shot Job (image `/app/corescope-migrate`),
with the ingestor scaled to 0 first, `PGPASSWORD` from the Secret and a password-less URL. If the
SQLite file was last written by a CoreScope version older than this one, start the new image on
SQLite once first so its migrations finish — `copy` refuses an unmigrated source and says so.

#### Reference manifests

A minimal layout (namespace, image, node and storage names are placeholders; add your own
resources, probes and Pod Security settings — the image runs as non-root uid 1000).

```yaml
# Secret "corescope-postgres": keys writer-dsn and reader-dsn, created out of band, e.g.
#   writer-dsn: postgres://corescope_writer:<pw>@postgres:5432/corescope?sslmode=disable
#   reader-dsn: postgres://corescope_reader:<pw>@postgres:5432/corescope?sslmode=disable
# With user accounts in PostgreSQL, a third key (never mounted into the ingestor):
#   accounts-dsn: postgres://corescope_accounts:<pw>@postgres:5432/corescope?sslmode=disable
apiVersion: apps/v1
kind: Deployment
metadata: {name: corescope-ingestor}
spec:
  replicas: 1                      # never more than one
  strategy: {type: Recreate}       # never two at once, even during a rollout
  selector: {matchLabels: {app: corescope-ingestor}}
  template:
    metadata: {labels: {app: corescope-ingestor}}
    spec:
      securityContext: {runAsNonRoot: true, runAsUser: 1000, runAsGroup: 1000, fsGroup: 1000}
      containers:
        - name: ingestor
          image: <registry>/corescope:<version>
          command: ["/app/corescope-ingestor", "-config", "/app/config/config.json"]
          workingDir: /app
          env:
            - {name: DB_DRIVER, value: postgres}
            - name: DB_DSN
              valueFrom: {secretKeyRef: {name: corescope-postgres, key: writer-dsn}}
          volumeMounts:
            - {name: config, mountPath: /app/config, readOnly: true}
      volumes:
        - {name: config, secret: {secretName: corescope-config}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: corescope}
spec:
  replicas: 3
  strategy: {type: RollingUpdate, rollingUpdate: {maxUnavailable: 1, maxSurge: 1}}
  selector: {matchLabels: {app: corescope}}
  template:
    metadata: {labels: {app: corescope}}
    spec:
      securityContext: {runAsNonRoot: true, runAsUser: 1000, runAsGroup: 1000, fsGroup: 1000}
      containers:
        - name: server
          image: <registry>/corescope:<version>
          # No volume: on PostgreSQL nothing is shared with the ingestor through files.
          # With user management on and the accounts in users.db (SQLite), also mount a
          # volume for it (below) and keep replicas: 1. With the accounts in PostgreSQL
          # (DB_DSN_ACCOUNTS below), no volume and any replica count.
          command: ["/app/corescope-server", "-config-dir", "/app/config",
                    "-public", "/app/public", "-port", "3000"]
          workingDir: /app
          env:
            - {name: DB_DRIVER, value: postgres}
            - name: DB_DSN
              valueFrom: {secretKeyRef: {name: corescope-postgres, key: reader-dsn}}
            # Only with user accounts in PostgreSQL (userManagement.enabled in config.json):
            # - name: DB_DSN_ACCOUNTS
            #   valueFrom: {secretKeyRef: {name: corescope-postgres, key: accounts-dsn}}
          ports: [{name: http, containerPort: 3000}]
          # Ready once the store is loaded. A PostgreSQL outage does not fail this probe:
          # /api/healthz keeps its 200 and reports the database in "db" (see Monitoring).
          readinessProbe: {httpGet: {path: /api/healthz, port: http}}
          volumeMounts:
            - {name: config, mountPath: /app/config, readOnly: true}
            # Only with user accounts in users.db (SQLite, single replica):
            # - {name: data, mountPath: /app/data}
      volumes:
        - {name: config, secret: {secretName: corescope-config}}
        # Only with user accounts in users.db (SQLite, single replica):
        # - {name: data, persistentVolumeClaim: {claimName: corescope-data}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: corescope}
spec:
  minAvailable: 1                  # servers only; a PDB cannot keep a single ingestor up
  selector: {matchLabels: {app: corescope}}
---
apiVersion: v1
kind: Service                      # selects the servers only
metadata: {name: corescope}
spec:
  selector: {app: corescope}
  ports: [{name: http, port: 80, targetPort: http}]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: postgres-from-corescope}
spec:
  podSelector: {matchLabels: {app: postgres}}
  policyTypes: [Ingress]
  ingress:
    - from:
        - podSelector: {matchLabels: {app: corescope}}
        - podSelector: {matchLabels: {app: corescope-ingestor}}
        - podSelector: {matchLabels: {app: corescope-migrate}}   # the one-shot copy Job
      ports: [{protocol: TCP, port: 5432}]
```

Labels matter: the Service and the server Deployment select `app: corescope`, so the ingestor
must carry a different label or the Service would route HTTP traffic to it.

This layout depends on PostgreSQL: SQLite cannot be shared by several server replicas. To go
back, see [From a multi-replica Kubernetes deployment](#from-a-multi-replica-kubernetes-deployment).

## Moving an existing SQLite install

`corescope-migrate copy` streams every row of a SQLite database into an empty PostgreSQL
database and verifies the result. It never deletes or overwrites anything.

1. **Provision PostgreSQL** with the roles script (or the Compose override's `postgres` and
   `postgres-init` services started on their own).

2. **Stop the ingestor.** The copy reads one snapshot; rows written after it are not copied,
   and the tool prints a warning about this. Only ingest pauses: the servers are read-only and
   can keep serving the existing data from SQLite until you restart them on PostgreSQL in
   step 6, so the dashboard stays up. Packets heard while the ingestor is stopped are not
   recorded (it subscribes at MQTT QoS 0 with a clean session, so the broker does not queue
   them), so the gap in the data is as long as the copy (about 9 minutes per 20 million
   observations at the measured rate). In the single-container Docker layout the server and
   the ingestor share a container, so stop the container (`prod`) and accept a short read
   outage too. With the Compose override that is `docker compose -f docker-compose.yml -f
   docker-compose.postgres.yml stop ingestor` (leave `postgres` and `prod` running). On a first
   move it has not been started yet; bring up only the database with `up -d postgres
   postgres-init`.

3. **Copy**, connecting as the writer role:

   ```bash
   export PGPASSWORD='<writer-password>'   # or use ~/.pgpass
   corescope-migrate copy \
     -from sqlite:/app/data/meshcore.db \
     -to 'postgres://corescope_writer@db.example.org:5432/corescope?sslmode=require'
   ```

   **In the Docker image**, `corescope-migrate` is at `/app/corescope-migrate`. Run it in a
   one-off container from the same image, with the data directory mounted and the Compose
   network, with the writers stopped and the `postgres` and `postgres-init` services up:

   ```bash
   export PGPASSWORD='<writer-password>'     # the value of CORESCOPE_WRITER_PASSWORD
   docker compose -f docker-compose.yml -f docker-compose.postgres.yml \
     run --rm --no-deps -e PGPASSWORD --entrypoint /app/corescope-migrate prod \
     copy -from sqlite:/app/data/meshcore.db \
          -to 'postgres://corescope_writer@postgres:5432/corescope?sslmode=disable'
   ```

   (`-e PGPASSWORD` with no value passes the variable from your shell, so the password is not on
   the command line. Use the database name and role from your `.env` if you changed them. Run
   `verify` the same way.) Then start the stack with `up -d`.

   Do not put the password in the URL: it would show up in `ps` and shell history. Credentials
   come from the standard PostgreSQL environment (`PGPASSWORD`, ...) or `~/.pgpass`. Passwords
   are redacted in the tool's output. Flags:

   | Flag | Default | Meaning |
   |------|---------|---------|
   | `-from` | — | Source: `sqlite:<path>` or a `postgres://` / `postgresql://` URL. Required. |
   | `-to` | — | Target, same forms. Required. |
   | `-batch` | `5000` | Rows per `COPY` call (PostgreSQL target) or per transaction (SQLite target) |
   | `-allow-pending-migrations` | off | Copy a SQLite source whose async migrations are unfinished (see below) |
   | `-allow-dropped-data` | off | Copy a source holding data the target schema has no table or column for, without that data (see below) |
   | `-repair-text` | off | Copy text PostgreSQL rejects (invalid UTF-8, NUL bytes) with U+FFFD in place of those bytes (see below) |

   What it does:

   - The source must be fully migrated. A SQLite source must pass the schema-ready check and
     every row in `_async_migrations` must be `done`. If not, start the ingestor once on the
     source and let its migrations finish.
   - The target must be empty. The schema is created if absent. A non-empty target is refused.
   - A source table the target schema does not have, holding rows, or a source column it does
     not have, holding a non-NULL value, is refused before any row is written. The error lists
     each one with its row count. With `-allow-dropped-data` the copy runs without that data,
     warns about each item and names them in its final summary. An empty table or an all-NULL
     column only gets a warning.
   - Into PostgreSQL the copy is one transaction, verified before `COMMIT`. A failure leaves
     the target empty; rerun it.
   - Primary keys are preserved and sequences are set afterwards.
   - The `observation_hops` tables (the SQLite-only hop index) are skipped.
   - A value PostgreSQL cannot store fails the copy. That is text that is not valid UTF-8 or
     contains a NUL byte (SQLite stores any bytes, so an old database can hold a node name cut
     in the middle of a character), and text in an `INTEGER` column that is not a number. The
     copy does not stop at the first one: it stops writing, checks the remaining rows and
     tables, and lists every such value with its table, primary key and column (the first 20
     per column, then a count). Nothing is committed. `-repair-text` copies the text anyway
     (see below).
   - After `COMMIT` it runs `ANALYZE` on the copied tables, so that the first start plans its
     queries with statistics. On one install (5.3 GB, 9.25 million rows) the first server start
     took 168 seconds without them and 40 seconds with them; `ANALYZE` took 11 seconds there.

   Measured throughput was about 36.7k rows/s into PostgreSQL, roughly 9 minutes per 20
   million observations.

   **`-allow-pending-migrations` (read this before using it).** Use it only when the source cannot finish its async
   migrations by running the ingestor, for example a file prepared with the legacy
   `corescope-migrate -db` command, which never creates `_async_migrations`. The data is copied
   as the source has it, with a warning. PostgreSQL will **not** run those backfills, because
   its schema records them as done, and unfinished `_async_migrations` rows are not copied. For
   a normal install, do not use it: start the ingestor on the source instead. Using it can leave
   you with a PostgreSQL database that is missing the results of migrations the source never
   finished, and CoreScope will not repair that on its own.

   **`-repair-text`.** Each byte that is not valid UTF-8, and each NUL byte, is stored as one
   U+FFFD (the Unicode replacement character). The tool lists the values it repaired, the same
   way it lists rejected ones, and the SQLite file is not changed. A value in a primary-key
   column, or one of the wrong type, is never repaired: correct it in the SQLite file and rerun.
   Run the copy without the flag first to see what it would change.

4. **Verify**:

   ```bash
   corescope-migrate verify \
     -a sqlite:/app/data/meshcore.db \
     -b 'postgres://corescope_writer@db.example.org:5432/corescope?sslmode=require'
   ```

   It compares per-table row counts and an ordered content digest, prints the first differing
   primary key, and exits 1 on a mismatch. A table or column only one side has is listed with
   its row count, and `verify` exits 1 if it holds data. (`copy` already verifies before it commits; this is
   for a second look, or after a later change.) After a copy made with `-repair-text`, pass
   `-repair-text` to `verify` too: without it the repaired rows are reported as mismatches.

5. **Switch the configuration** to PostgreSQL as in [Set up with Docker Compose](#set-up-with-docker-compose)
   or [Set up without Compose](#set-up-without-compose).

6. **Start the ingestor, then restart the server(s)** on the new configuration (in Kubernetes, a
   rolling restart of the server Deployment, so reads never stop). With the Compose override, `up -d` starts both.

Keep the old `meshcore.db` file until you are satisfied. The ingestor has a guard for the case
where you forget the copy: on PostgreSQL it refuses to start on an **empty** PostgreSQL database
while the SQLite file at `dbPath` still holds transmissions:

```
refusing to start on an empty PostgreSQL database while <path> still holds N transmissions:
copy it first with "corescope-migrate copy -from sqlite:<path> -to <postgres url>", or move
<path> aside to start with an empty database
```

There is no configuration switch. Either copy the data, or move the SQLite file aside, which
is the deliberate way to start with an empty PostgreSQL database.

The legacy form `corescope-migrate -db <sqlite path>` is unchanged: it brings a SQLite file to
the current schema and is used by CI.

### Sizing

**Disk.** Plan the PostgreSQL volume for about 1.5× the size of `meshcore.db`, plus 1 GB for
the write-ahead log. The SQLite file stays where it is, so during the move both exist at once.

The 1.5× is the measured 1.25× below with headroom for the space updates and deletes leave
behind until autovacuum reclaims it. Measured by copying one SQLite file with
`corescope-migrate copy` into PostgreSQL 17 and comparing table plus index sizes (`dbstat`
on SQLite, `pg_total_relation_size` on PostgreSQL):

| Table | Rows | SQLite | PostgreSQL | Ratio |
|-------|------|--------|------------|-------|
| `transmissions` | 99,800 | 69.0 MB (692 B/row) | 78.0 MB (782 B/row) | 1.13 |
| `observations` | 99,800 | 49.8 MB (499 B/row) | 60.5 MB (607 B/row) | 1.22 |
| Whole database | | 119.1 MB file | 148.3 MB | 1.25 |

What these numbers are and are not:

- The source was the repository's test fixture (`test-fixtures/e2e-fixture.db`, 499
  transmissions and 499 observations) with those rows repeated 200 times, not a production
  database. Its observations have no `raw_hex`. Treat the ratio as per row, and expect your
  absolute bytes per row to differ.
- An empty PostgreSQL database is already about 8 MB, and every table and index takes at
  least one 8 kB page. On the unrepeated fixture that fixed cost dominates: 0.9 MB of SQLite
  became 10.8 MB of PostgreSQL. It stops mattering beyond a few hundred megabytes.
- `nodes` was measured only at the fixture's 200 rows (70 kB in SQLite, 147 kB in
  PostgreSQL), which is too few to give a ratio.
- The SQLite `observation_hops` index is not copied, and the fixture has none. A database that
  has it is larger on the SQLite side, so its ratio is lower than the table shows.
- The copy is one transaction. PostgreSQL recycles the write-ahead log at checkpoints during
  it, so the log stays near `max_wal_size`, 1 GB unless you changed it. That limit is soft.

To see what you have after the copy:

```sql
SELECT pg_size_pretty(pg_database_size(current_database()));
```

**Memory.** `docker-compose.postgres.yml` sets no memory limits and passes no tuning to
PostgreSQL, so the `postgres:17-alpine` image runs on its defaults: `shared_buffers` 128 MB,
`work_mem` 4 MB, `maintenance_work_mem` 64 MB, `max_connections` 100. That starts on a small
host and is not tuned for a large database; see
[Resource Consumption](https://www.postgresql.org/docs/17/runtime-config-resource.html) in
the PostgreSQL manual before raising them.

PostgreSQL's memory comes on top of CoreScope's. The server still loads its in-memory packet
store, bounded by `packetStore.maxMemoryMB` (default 1024) exactly as on SQLite, so moving
does not make the server smaller. `corescope-migrate copy` streams in batches (`-batch`,
default 5000 rows) and peaked at 26 MB for the 200,000 rows above.

**Connections.** Each server opens up to 8 read connections and keeps them open while idle
(each is replaced after 30 minutes), so a busy server does not pay for a new session on every
burst. Add at most 2 for control requests, and the account store's own when accounts are in
PostgreSQL. The ingestor holds one. Budget about 10 per server replica against PostgreSQL's
`max_connections` (default 100). `scripts/postgres-roles.sh` limits the reader role, which
every server logs in as, to 64 connections: six replicas. Installs set up with an older copy
of the script have 32 (three replicas); run the current script again to raise it, or raise it
yourself with `ALTER ROLE <reader> CONNECTION LIMIT <n>` for more replicas.

## Switching back to SQLite

Copy PostgreSQL into a new SQLite file the same way, then set the driver back.

1. Stop the ingestor. The servers can keep serving reads from PostgreSQL while the copy runs;
   packets heard meanwhile are not recorded (see step 2 of
   [Moving an existing SQLite install](#moving-an-existing-sqlite-install)).
2. Copy to a path that does not exist yet:

   ```bash
   corescope-migrate copy \
     -from 'postgres://corescope_writer@db.example.org:5432/corescope?sslmode=require' \
     -to sqlite:/app/data/meshcore.db
   ```

   Set `PGPASSWORD` (or use `~/.pgpass`) first; keep the password out of the URL.

   The tool builds `<path>.partial` and renames it after verification (about 61k rows/s
   measured). It refuses a target file that already exists, and on a failure it prints the exact
   `rm` command to clear the partial file. Move any old `meshcore.db` (and its `-wal` and `-shm`)
   aside first.

   In the Docker image, run it the same way as in
   [Moving an existing SQLite install](#moving-an-existing-sqlite-install) (`run --rm --no-deps
   --entrypoint /app/corescope-migrate prod copy -from ... -to sqlite:/app/data/meshcore.db`)
   while the PostgreSQL service is up and `ingestor` is stopped.

3. Remove `db.driver`, `db.dsn`, `DB_DRIVER`, `DB_DSN`, `DB_DSN_INGESTOR` and `DB_DSN_SERVER`
   (or set the driver to `sqlite`), and drop `docker-compose.postgres.yml` from the `-f` list.
   In the Docker image, also allow SQLite again: see
   [the marker and `users.db`](#in-the-docker-image-the-marker-and-usersdb) below.
4. Start the ingestor, then the server. The ingestor builds SQLite's planner statistics at its
   first start on the new file (`[analyze]` in its log), as on any SQLite database that has
   none; the copy does not.

### In the Docker image: the marker and `users.db`

The first start on PostgreSQL writes a marker into the data directory,
`/app/data/.corescope-postgres` (one line, the time). From then on a start in SQLite mode is
**refused**, with a message naming the marker. The usual cause is a start without
`docker-compose.postgres.yml` in the `-f` list (or without `DB_DRIVER` / `DB_DSN*`), which would
otherwise record into the old `meshcore.db` and split the history over two databases.

When SQLite is what you want (step 3 above), do one of:

- remove the marker: `rm <data dir>/.corescope-postgres`, or
- set `CORESCOPE_ALLOW_SQLITE_AFTER_POSTGRES=true` on the container (or in `<data dir>/.env`).
  The container then starts and logs a warning on every start. Only `true` is accepted.

`./manage.sh` does not read the marker. It adds `-f docker-compose.postgres.yml` to every
production command, and starts, stops and recreates `ingestor` together with `prod`, when
`CORESCOPE_WRITER_PASSWORD` is set in the environment or `.env` (the override requires it).
Remove that line from `.env` to have it manage a SQLite install again. With an external
PostgreSQL through your own override (`docker-compose.override.yml`), leave it unset: the
bundled database is then never added, and the marker is what catches a start without your
override.

`users.db` follows the mode. On PostgreSQL it lives in `/app/data/shared`; on a SQLite start
with no `/app/data/users.db`, the one in `/app/data/shared` is moved back, with its `-wal` and
`-shm`, `backups/users-*.db` and any `users.db.push-relay*.json`, and given to the account the
services run as. A refused start moves nothing. Symlinks are never moved, and a `users.db`
already in `/app/data` is kept as it is. Accounts kept in PostgreSQL (`DB_DSN_ACCOUNTS`) are not
copied back; see [Roll back to `users.db`](#roll-back-to-usersdb).

### From a multi-replica Kubernetes deployment

Going back to SQLite also means going back to **one server**. Several server replicas work only
on PostgreSQL. SQLite needs the server and the ingestor on the same machine, sharing one
database file on a local disk: its write-ahead log relies on shared memory, so the file must
never be on a network filesystem. Plan the move as leaving the high-availability layout, not
just as a driver change.

Reads can stay up until the last step:

1. **Provision a volume for the SQLite file**: a `ReadWriteOnce` claim on one node. If you kept
   the volume that held the SQLite file before the move, move its old `meshcore.db` (with `-wal`
   and `-shm`) aside rather than deleting it, so it remains a fallback.
2. **Scale the ingestor to zero.** The PostgreSQL server replicas keep serving. Packets heard
   from now until step 5 are not recorded.
3. **Copy** with a one-off Job that mounts that volume and connects to PostgreSQL as the
   writer role (password from the Secret in `PGPASSWORD`, never on the command line):
   `corescope-migrate copy -from 'postgres://corescope_writer@postgres:5432/corescope' -to
   sqlite:/app/data/meshcore.db`. It verifies the copy before renaming the file into place. The
   Job's pod needs the label your NetworkPolicy admits (for example `app: corescope-migrate`).
4. **Deploy the single-pod SQLite layout** next to the running replicas, under a label the
   Service does not select yet. Use one Deployment with `replicas: 1` and `strategy:
   Recreate`, the volume from step 1, no `DB_DRIVER` / `DB_DSN*`, and the server and the ingestor
   in the same pod: either the image's default command (both under supervisord) or two
   containers sharing the volume. Wait until `/api/healthz` reports ready.
5. **Switch the Service's selector** to the new pod, then scale the PostgreSQL server Deployment
   to zero. The new pod's ingestor started recording in step 4, so the gap in the data runs from
   step 2 to step 4.
6. **Keep PostgreSQL** until you are satisfied. It is your way back: the move in
   [Moving an existing SQLite install](#moving-an-existing-sqlite-install) works again from the
   new file.

User accounts are a separate store with no copy back to `users.db`. See
[Roll back to `users.db`](#roll-back-to-usersdb) before you remove `DB_DSN_ACCOUNTS`.

## User accounts in PostgreSQL

The optional [user accounts](user-guide/accounts.md) (`userManagement.enabled`) have two
stores. Choose one:

| | `users.db` (default) | PostgreSQL schema `corescope_users` |
|---|---|---|
| Where | A SQLite file next to the analyzer database, or at `userManagement.dbPath` | Schema `corescope_users` in the CoreScope database |
| Selected by | Nothing (the default) | `userManagement.dsn`, or `DB_DSN_ACCOUNTS` when `dsn` is empty |
| Disk | A volume the server writes to | None |
| Server replicas | One | Any number |
| Backup | Scheduled snapshots and `/api/admin/users-backup` | `pg_dump -n corescope_users` (the snapshots are off, the endpoint answers 501) |

With no accounts DSN set, nothing here applies and `users.db` works as before. The accounts
store also works when the measurement database is SQLite; the rest of this section assumes
PostgreSQL for both.

The steps, in this order:

1. Run `scripts/postgres-roles.sh` with `CORESCOPE_ACCOUNTS_PASSWORD` ([Create the role](#create-the-role)).
   It creates the accounts role and schema `corescope_users`, owned by that role. Neither the
   server nor `corescope-migrate` creates the schema: without it they refuse to start.
2. Optional: copy an existing `users.db` with `corescope-migrate copy-users`, connected as the
   accounts role ([Move an existing `users.db`](#move-an-existing-usersdb)).
3. Start the servers with `DB_DSN_ACCOUNTS` (or `userManagement.dsn`) set to the accounts role
   ([Give the server the DSN](#give-the-server-the-dsn)). The first start creates the tables in
   the schema.

The accounts role must not be a superuser, must not own the database and must not have `CREATE`
on it (directly, through `PUBLIC` or through any role it is a member of). With `CREATE` it could
create a schema named after the writer role, which comes first in the writer's `search_path`, and
plant tables the ingestor then writes through. The store refuses such a role whatever the
measurement backend, and the server's startup check refuses it too.

### Create the role

Set `CORESCOPE_ACCOUNTS_PASSWORD` when you run `scripts/postgres-roles.sh` (a second run on an
existing install is safe):

```bash
export PG_ADMIN_URL='postgres://postgres@db.example.org:5432/postgres?sslmode=require'
export PGPASSWORD='<superuser-password>'
export CORESCOPE_WRITER_PASSWORD='<writer-password>'
export CORESCOPE_READER_PASSWORD='<reader-password>'
export CORESCOPE_ACCOUNTS_PASSWORD='<accounts-password>'
sh scripts/postgres-roles.sh
```

Besides the writer and reader URLs it prints a third, without the password:

```
CORESCOPE_ACCOUNTS_URL=postgres://corescope_accounts@db.example.org:5432/corescope
```

The script creates the role `corescope_accounts` (override the name with `CORESCOPE_ACCOUNTS`)
and creates schema `corescope_users` owned by it. The role may connect to the database and
nothing more on it (no `CREATE`, no `TEMPORARY`; a re-run revokes any it was given), has nothing
in schema `public` or `corescope_control`, no role memberships, at most 32 connections and the
same statement and idle-transaction timeouts as the reader. The store creates and migrates its
own tables in that schema; it never creates the schema itself.

It also creates the group role `corescope_users_reader` (fixed name, `NOLOGIN`) and grants it to
the writer. That is how the ingestor reads the approved channel proposals and the linked
companions (see [What changes with several replicas](#what-changes-with-several-replicas)). The
group gets `SELECT` on only the columns the ingestor reads, `proposals (id, kind, subject,
status, decided_at)` and `companion_links (pubkey)`, never a whole table: notes, user ids and
names stay private. The store grants the same each time it opens, and a re-run of the script
replaces a table-wide `SELECT` from an earlier version with these. The script creates the group
on every run, with or without accounts.

### Give the server the DSN

The accounts DSN goes to the **servers only**, never to the ingestor. Set it in the server's
environment, next to its reader DSN:

```
# /etc/corescope/server.env
DB_DRIVER=postgres
DB_DSN=postgres://corescope_reader:<reader-password>@db.example.org:5432/corescope?sslmode=require
DB_DSN_ACCOUNTS=postgres://corescope_accounts:<accounts-password>@db.example.org:5432/corescope?sslmode=require
```

or as `userManagement.dsn` in `config.json`. `config.json` wins; the environment variable is used
only when `dsn` is empty. Because the config file is typically shared with the ingestor and holds
no passwords, prefer the environment. The DSN is never logged. `userManagement.dbPath` is
unused once a DSN is set.

With Compose, set `CORESCOPE_ACCOUNTS_PASSWORD` in `.env` as well. `postgres-init` then sets up the
role and schema and `prod` gets `DB_DSN_ACCOUNTS`; the ingestor does not. Without it `prod` gets
an empty value, which the entrypoint drops. In the single-container layout and in Kubernetes
(see [Kubernetes and high availability](#kubernetes-and-high-availability)) pass the variable to
the server container only. The Docker image's server user gets it through its environment
allow-list. The Docker image refuses `DB_DSN_ACCOUNTS` in a container that also runs the ingestor; outside Docker, do not put a password-bearing `userManagement.dsn` in a `config.json` the ingestor also reads, and use the `DB_DSN_ACCOUNTS` environment variable for the server only.

You still need `userManagement.enabled` and the rest of the block (`publicBaseUrl`, mail
settings) in `config.json`, as in the [accounts guide](user-guide/accounts.md).

### The startup safety check

The server's rule is that it never writes measurement data. The accounts role can write (it owns
its schema), so the server proves at startup that it can write nothing else. It refuses to start
when the accounts role:

- is the same role as the server's measurement reader, or
- could write the measurement schema or the `corescope_control` schema as itself or through any
  role it is a member of: superuser or `CREATEROLE`, owner of or `CREATE` on either schema,
  `INSERT`, `UPDATE`, `DELETE` or `TRUNCATE` on a table (or `INSERT`/`UPDATE` on a column), or
  `UPDATE`/`USAGE` on a sequence, or
- owns the measurement database or has `CREATE` on it, as itself or through any role it is a
  member of.

The store checks again when it opens, in the database the accounts DSN names, whatever the
measurement backend: it refuses a role that is a superuser or has `CREATEROLE` or `BYPASSRLS`, or
that owns that database or has `CREATE` on it, as itself or through any membership. It also
refuses to start when schema `corescope_users` does not exist.

The role from `scripts/postgres-roles.sh` passes. The refusal messages are listed under
[Troubleshooting](#accounts). The check runs on the measurement connection and reads the
catalog only.

### Move an existing `users.db`

Skip this for a new install. Run `scripts/postgres-roles.sh` with `CORESCOPE_ACCOUNTS_PASSWORD`
first: it creates schema `corescope_users`, which `copy-users` needs. Stop every CoreScope server
first too: the copy reads one snapshot and accounts changed afterwards are not copied.
`copy-users` creates the schema's tables if needed and refuses a target that already has rows.
Connect as the accounts role (a superuser is refused, as the server would refuse it); keep the
password out of the URL:

```bash
export PGPASSWORD='<accounts-password>'     # or use ~/.pgpass
corescope-migrate copy-users \
  -from sqlite:/app/data/shared/users.db \
  -to 'postgres://corescope_accounts@db.example.org:5432/corescope?sslmode=require'
```

`-batch` (default 5000) sets the rows per `COPY` call. The copy is verified before it finishes.
`-repair-text` works as for [`copy`](#moving-an-existing-sqlite-install), and `verify-users` takes
it too. To check the two stores again later, or compare a backup:

```bash
corescope-migrate verify-users \
  -a sqlite:/app/data/shared/users.db \
  -b 'postgres://corescope_accounts@db.example.org:5432/corescope?sslmode=require'
```

`-a` and `-b` each take a `sqlite:<users.db>` path or a `postgres://` URL. In the Docker image
run the tool as for [`copy`](#moving-an-existing-sqlite-install)
(`run --rm --no-deps -e PGPASSWORD --entrypoint /app/corescope-migrate prod copy-users ...`).
Then set the accounts DSN, start the servers, and keep the old `users.db` until you are sure.

### What changes with several replicas

With the accounts in PostgreSQL you can run any number of servers:

- The cleanup job (janitor) and the notification check run on one replica at a time, under a
  PostgreSQL advisory lock. A mail is claimed in the database before it is sent, so an overlap
  does not send it twice.
- Login and other rate limits are counted in the database, so all replicas share one limit. They
  use fixed windows, so up to twice the limit can pass around a window boundary. If the database
  cannot be reached, each replica limits on its own in memory.
- Approved channels and observer logins are reloaded from the database every 30 seconds, so a
  change made through one replica reaches the others within that time.
- The ingestor reads `corescope_users.proposals` and `corescope_users.companion_links` over its
  own database connection, in a read-only transaction, through the group role
  `corescope_users_reader`. It does not need `dbPath` or a copy of `users.db`. On each read
  (approved channels once a minute, linked companions every 60 s plus misses) it checks whether
  schema `corescope_users` exists. If it does, it reads that schema. If it does not, it reads
  `users.db` read-only at `userManagement.dbPath` (or next to `dbPath`), as on SQLite, so
  Postgres measurement data with the accounts in `users.db` still gets channel proposals and
  `clientRxCoverage.requireLinkedCompanion`. The schema exists once you opt in: running
  `scripts/postgres-roles.sh` with `CORESCOPE_ACCOUNTS_PASSWORD` creates it (nothing else does),
  and the server's first start with an accounts DSN creates its tables. Between the two the schema
  exists but has no tables: the ingestor then sees no approved channels beyond the configured
  ones, and does not filter linked companions (it warns once). Start the server soon after
  running the script, or leave `CORESCOPE_ACCOUNTS_PASSWORD` unset until you move the accounts.
- The scheduled users backup is off and `GET /api/admin/users-backup` answers 501. "Download my
  data" still works.

### Back up the accounts

`pg_dump` of the measurement tables does not contain the accounts. Dump the schema, as the
accounts role or a superuser:

```bash
pg_dump -Fc -n corescope_users \
  -h db.example.org -U corescope_accounts -d corescope \
  -f corescope-users-$(date -u +%Y%m%dT%H%M%SZ).dump
```

The dump holds every password hash and mail address: protect it like the database. To restore,
stop the servers, restore into an empty database or schema with `pg_restore`, re-run
`scripts/postgres-roles.sh` (so the schema is the accounts role's and the reader group's column
grants are back), and start them.
The schema version check refuses a dump from a newer CoreScope.

### Roll back to `users.db`

There is no copy from PostgreSQL back to SQLite for accounts: `corescope-migrate copy-users`
only reads a `users.db`. Rolling back therefore returns to the `users.db` you left behind, and
accounts created or changed in PostgreSQL since the move are not in it. Keep that file (and stop
the servers before you copy, so it is a clean snapshot) until you are sure.

1. Stop every server.
2. Remove `userManagement.dsn` and `DB_DSN_ACCOUNTS`. In the Docker image with Compose, unset
   `CORESCOPE_ACCOUNTS_PASSWORD`.
3. Put the `users.db` back where the server looks for it (`userManagement.dbPath`, or next to the
   analyzer database; `/app/data/shared/users.db` in the Docker image), with a volume, and start
   a single server.

Drop the schema (`DROP SCHEMA corescope_users CASCADE`, as a superuser) and the accounts role only
when you no longer need them.

## Upgrading

Start the ingestor before the server. It applies the schema migrations the new version brings,
each in one transaction, before it accepts packets. A new server started before the schema is
current waits for it, up to 30 minutes, logging every 30 seconds; it does not answer meanwhile.
An already running older server keeps answering. Migrations are forward-only: an older ingestor
refuses a database a newer one has migrated, so take a [backup](#backups-and-restore) first if
you may need to go back.

**Schema version 8** rebuilds `idx_transmissions_from_pubkey` as `(from_pubkey, id)`. The node
page reads a node's newest packets through this index, and without `id` in it PostgreSQL read
every packet the node had ever sent. On the first ingestor start after the upgrade:

- The rebuild took 3.6 seconds for 1.2 million rows in `transmissions` and 21 seconds for 9.25
  million (PostgreSQL 17, 2 CPUs, fast local disk, default `maintenance_work_mem`); slower disks
  take longer. Ingest starts when it is done.
- In the Docker image the server restarts with the ingestor and answers once the rebuild is
  done. A server that is already running keeps answering during the rebuild. The last step
  needs `transmissions` to itself for a moment. It waits for whatever is reading the table (a
  server query ends within `db.statementTimeoutSec`; a running `pg_dump` holds it until the
  dump is done), and queries that arrive meanwhile wait behind it.
- The index is larger: 79 MB instead of 27 MB at 2.1 million transmissions, about 25 bytes
  more per transmission.
- An index you created by hand on `transmissions(from_pubkey, id)` is now a duplicate. Drop it.

## Backups and restore

`GET /api/backup` is a SQLite feature. On PostgreSQL it returns HTTP 501:

```json
{"error":"backups of a PostgreSQL database are taken with pg_dump; see docs/postgresql.md"}
```

### Back up

Use `pg_dump` in custom format, as the writer role or a superuser. Supply the password through
`~/.pgpass` or an exported `PGPASSWORD`, not on the command line:

```bash
pg_dump -Fc \
  -h db.example.org -U corescope_writer -d corescope \
  -f corescope-$(date -u +%Y%m%dT%H%M%SZ).dump
```

With the Compose override, run it inside the container, or publish the port as described
[above](#set-up-with-docker-compose):

```bash
docker compose -f docker-compose.yml -f docker-compose.postgres.yml exec -T postgres \
  pg_dump -Fc -U postgres -d corescope > corescope.dump
```

`./manage.sh backup [dir]` does this for the bundled database (the one it manages when
`CORESCOPE_WRITER_PASSWORD` is set): it writes `corescope.dump` next to `config.json`, the
Caddyfile and `theme.json`, and fails without a dump if `pg_dump` fails or the `postgres`
container is not running. `./manage.sh promote` takes the same dump before it recreates
production, and stops if it cannot. With an external PostgreSQL both leave the database out
and say so: take the dump yourself, as above. `./manage.sh restore` refuses on PostgreSQL and
changes nothing; follow [Restore](#restore) below.

Keep copies off the host, and test restores. The dump holds everything in the measurement
database, so protect it like the database itself.

A portable alternative is a SQLite snapshot made with `corescope-migrate copy` from PostgreSQL
to a new SQLite file (see [Switching back to SQLite](#switching-back-to-sqlite)).

### Restore

1. Stop the ingestor and the server.
2. Restore into an **empty** database:

   ```bash
   createdb -h db.example.org -U postgres -O corescope_writer corescope
   pg_restore -h db.example.org -U postgres -d corescope --no-owner \
     --role=corescope_writer corescope.dump
   ```

   This assumes the old `corescope` database was dropped or renamed first. Use a superuser as
   shown, or the writer role.

3. Run the roles script again, so the reader gets `SELECT` on the restored tables and the
   default privileges that cover future ones:

   ```bash
   sh scripts/postgres-roles.sh
   ```

   Use the same environment (names and passwords) as at setup. The script refuses an existing
   database that the writer does not own, and an existing role it did not set up, unless
   `CORESCOPE_ADOPT=1` is set. A database created with `-O corescope_writer` as above passes.

4. Start the ingestor, then the server. The ingestor applies any newer migrations.

### Other files to back up

- `config.json`, `theme.json`, deployment settings and secrets, as in
  [Backup & Restore](deployment.md#backup--restore).
- The user accounts, if enabled. By default they are in `users.db`, a SQLite file, which is
  backed up as before, through `/api/admin/users-backup` or its scheduled snapshots; see the
  [account backup guide](user-guide/accounts.md#backups). A `pg_dump` of the measurement tables
  does not contain it. In the Docker image on PostgreSQL it is `/app/data/shared/users.db`, with
  snapshots in `/app/data/shared/backups/`. With the accounts in PostgreSQL they are the schema
  `corescope_users`: dump it with `pg_dump -n corescope_users` (see
  [Back up the accounts](#back-up-the-accounts)).
- `config.json` is rewritten by geo-filter saves. A save is normally atomic. When the config
  directory is not writable (the Docker image on PostgreSQL), the server first copies the
  current file to `config.json.bak` in the shared directory (`/app/data/shared`) and then
  rewrites `config.json` in place, which is not atomic and is logged as such. After a failed
  save, restore from that `.bak`.

## What is SQLite-only

These do not apply on PostgreSQL:

| Feature | On PostgreSQL |
|---------|---------------|
| `retention.hopIndexDays` (the hop index) | Ignored. The ingestor logs one warning and treats it as 0. The node reach panel uses its path scan. |
| `db.vacuumOnStartup`, `db.incrementalVacuumPages`, `db.analysisLimit` | Ignored |
| WAL checkpoints, incremental vacuum, planner-statistics refresh | Do not run. The ingestor logs once that maintenance is handled by PostgreSQL autovacuum. |
| `GET /api/backup` | 501, use `pg_dump` |
| `GET /api/perf/sqlite` | 404 `{"error":"not available: the database is PostgreSQL"}` |
| `users.db` | Used unless accounts are moved to PostgreSQL (`userManagement.dsn`); see [User accounts in PostgreSQL](#user-accounts-in-postgresql) |

Retention settings (`retention.*Days`) work the same on both backends. They run in the ingestor.

## Monitoring

The **Perf** page shows "Database (PostgreSQL)" instead of "Database (SQLite)", hides the WAL
and freelist rows, and labels row counts as estimates.

`GET /api/perf` carries the same data. Its `sqlite` block (the name is kept for compatibility)
has `"engine": "sqlite"` or `"engine": "postgres"`. On PostgreSQL:

- `dbSizeMB` is `pg_database_size`,
- `rows` are planner estimates (`pg_stat_user_tables.n_live_tup`), not exact counts,
- `walSizeMB` and `freelistMB` are 0.

The result is cached for 30 seconds.

`GET /api/healthz` says whether the server can reach PostgreSQL, in its `db` field:

| `db` | Meaning |
|------|---------|
| `ok` | PostgreSQL answered the server's last probe. |
| `busy` | Every connection of the server's pool stayed in use for the whole probe, so PostgreSQL was not asked. Requests that need it are waiting for a connection too: it is slow, or it has stopped answering the queries that hold the connections. |
| `unreachable` | The probe could not connect, lost its connection, or got no answer within 2 seconds. Reported until PostgreSQL answers a probe again. |

The endpoint **answers 200 in all three states**. The server holds its packets in memory and
keeps serving them while PostgreSQL is down, so failing the check would only get a server that
is still useful restarted or taken out of rotation. A container health check or a Kubernetes
probe on `/api/healthz` therefore does not notice a PostgreSQL outage: alert on the field, for
example with `curl -fs https://<host>/api/healthz | jq -e '.db == "ok"'`. Alert on any value
but `ok`, not only on `unreachable`: when PostgreSQL stops answering while every connection is
in use, `db` reads `busy` for as long as that lasts. `dbLastOkUnix` is when PostgreSQL last
answered.

That check fails too while a server is still loading its store after a start, which takes
minutes on a large database: the endpoint then answers 503 with no `db` field. Give the alert
a start-up grace period.

The server probes PostgreSQL itself every 5 seconds and a request only reads the last result,
so `db` costs the database the same however often the endpoint is polled. It is normally
under 7 seconds old; when a probe hangs, its last result is served for up to 12 seconds
before `db` reads `unreachable`. Once a probe has failed, the endpoint answers at once and
leaves out `ingest_liveness`, which is a row of the database. Each server replica reports its
own connections: ask every pod, not the Service. Why a probe failed is in that server's log,
at most one line a minute (`[db] health: unreachable: ...`, then
`[db] health: ok again after ...`), never in the response. The optional account store
(`userManagement.dsn`) is not probed.

Table bloat, autovacuum, replication and connection limits are PostgreSQL's to report; monitor
them with the tools you already use for PostgreSQL.

`corescope-decrypt -db` also accepts a `postgres://` URL, opened read-only.

## Troubleshooting

Startup refusals are deliberate. Messages below are the text CoreScope prints; passwords are
never included.

### Server

**`postgres role "<role>" can write to tables in schema "<schema>" (...); the server must connect as a read-only role.`**
The server's DSN uses a role with write access (the writer, a superuser, an owner, or a role
that inherits write grants). Use the reader role in the server's DSN. The message includes the
`CREATE ROLE` and `GRANT` statements for a read-only role; `scripts/postgres-roles.sh` does the
same. If you gave the reader a write privilege later, re-run the script, which revokes it.

**`database schema is at version N, need M: start the ingestor first so it can create or upgrade the schema`**
The schema is missing or older than this server. Start the ingestor (it creates and migrates
the schema), then the server.

**`default_transaction_read_only is "off" after connecting, want "on"; remove any override of it from db.dsn and from the role or database settings`**
A setting overrides the read-only default. Remove any `default_transaction_read_only` override
from `db.dsn` and from the role and database settings (`ALTER ROLE ... SET`, `ALTER DATABASE ... SET`).

**`postgres role "<role>" has no current schema; set search_path in db.dsn to the CoreScope schema`**
The role's `search_path` resolves to no existing schema. Set `search_path` in the DSN, or use
the default `public`.

**`[db] WARNING: geo-prune and multibyte capability publishing are disabled: <reason>`**, and the geo-prune endpoints answer 503 (`geo-prune is unavailable: the server's Postgres role is not a member of corescope_control_client with the control grants; see the server log at startup`)
The server started without its control pool. The reason names the cause: the role
`corescope_control_client` does not exist, the server's role does not inherit it, or the group
does not hold exactly the control grants. Re-run `scripts/postgres-roles.sh` (it creates the
group role and grants it to the reader), then start the ingestor, which repairs the grants. The
ingestor logs `role corescope_control_client is missing or not set up` when it sees the group
missing. The rest of the server, and ingest, are unaffected.

**`postgres role "<role>" could gain write access to schema "<schema>": ...` naming `<role> has INSERT on corescope_control.<table>`, `PUBLIC has CREATE on schema corescope_control`, `role <role> owns corescope_control.<table>` and similar**
Something other than `corescope_control_client` holds write power in the control schema: a
direct grant to the reader, a grant to `PUBLIC`, a reachable role that owns a control table or
the schema, or `CREATE` on the schema. The server refuses to start. Revoke it, or re-run
`scripts/postgres-roles.sh`, which revokes everything on that schema from `PUBLIC` and the reader
and re-grants only the group's privileges.

**Queries fail with `canceling statement due to statement timeout`**
On PostgreSQL the server's sessions have a `statement_timeout` of 120 seconds by default. Raise
`db.statementTimeoutSec` in `config.json` for a slow query on a very large database, or set it to
`0` to disable the limit. Prefer fixing the cause (missing `ANALYZE`, an undersized server) over
disabling it.

**`db.dsn: unparseable postgres URL`**, **`db.dsn: malformed keyword=value connection string (expected keyword=value)`**, **`db.dsn: unterminated quoted value in connection string`**
The DSN is not valid. Use a `postgres://user:pass@host:5432/db?sslmode=...` URL and
percent-encode special characters in the password.

### Accounts

These apply to accounts in PostgreSQL (`userManagement.dsn` / `DB_DSN_ACCOUNTS`). The server
refuses to start; nothing else is changed.

**`userManagement.dsn connects as "<role>", the measurement reader role: give the account store its own role (one that owns schema corescope_users and can write nothing else), so the server's measurement connection stays read-only`**
The accounts DSN uses the same role as `db.dsn`. Create the accounts role with
`scripts/postgres-roles.sh` and `CORESCOPE_ACCOUNTS_PASSWORD`, and use it in the accounts DSN.

**`userManagement.dsn connects as postgres role "<role>", which could write outside the account store: <list>. The accounts role may own schema corescope_users and nothing else: revoke these (and any membership granting them), so the server cannot write measurement data (schema "<schema>") or the control tables (schema "corescope_control")`**
The list names each way the role could write the measurement or control schema, for example
`role <role> has SUPERUSER`, `role <role> owns schema <schema>`, `can write <schema>.<table>
(via role <other>)` or `can advance or set sequence ...`. Revoke the privilege or the role
membership that grants it. Re-running `scripts/postgres-roles.sh` resets the role it created.
Do not use a superuser or the writer role as the accounts role.

**`users: the account schema does not exist in this database, and the account store does not create it (schema corescope_users): run scripts/postgres-roles.sh with CORESCOPE_ACCOUNTS_PASSWORD set, which creates it owned by the accounts role`**
The schema was never created: the store does not create it. Run the roles script with an accounts
password (see [Create the role](#create-the-role)), check that the accounts DSN names the
CoreScope database, and start the server again. `corescope-migrate copy-users` prints the same.

**`users: the account store's Postgres role holds more than the accounts role may: it may own schema corescope_users and nothing more, but <list>. ...`**
The accounts DSN connects as a role that could create schemas or roles: the list names each
finding, for example `role <role> has SUPERUSER`, `role <role> owns database <db>` or `role
<group> can CREATE in database <db>`. Connect as the role `scripts/postgres-roles.sh` created, or
revoke the attribute, the database privilege or the membership that grants it. Re-running the
script resets the role it created. `corescope-migrate copy-users` refuses a superuser `-to` the
same way.

**`userManagement.dsn: unparseable Postgres DSN`**, **`userManagement.dsn: no user to connect as`**
The DSN is not valid, or names no user (and `PGUSER` is unset). Use a `postgres://user:pass@host/db`
URL and percent-encode special characters in the password. The message never quotes the DSN.

**`accounts role check: ...`**
The check could not read the catalog on the measurement connection; the text after the colon names
the step and the database error.

**The ingestor does not see new approved channels or linked companions.**
It reads `corescope_users` through the group role `corescope_users_reader`, which the writer must
belong to; re-run `scripts/postgres-roles.sh`. Right after the script (with an accounts password)
and before the server's first start with the accounts DSN, the schema exists without tables, so
nothing is read until the server has created them. Without the schema the ingestor reads
`users.db` instead. The ingestor's log is the place to look.

**`GET /api/admin/users-backup` answers 501.**
Expected with the accounts in PostgreSQL. Use `pg_dump -n corescope_users`.

### Ingestor

**`refusing to start on an empty PostgreSQL database while <path> still holds N transmissions: ...`**
See [Moving an existing SQLite install](#moving-an-existing-sqlite-install): copy the SQLite
file first, or move it aside to start empty.

**`refusing to start on an empty PostgreSQL database: cannot tell whether <path> still holds data (...); move <path> aside to start with an empty database`**
The guard could not read the SQLite file at `dbPath`. Fix the cause shown in the parentheses
(permissions, a corrupt file), or move the file aside.

**`opening postgres: db.dsn is not a valid postgres:// URL`**
Fix the DSN as above.

**`pgschema: PostgreSQL N is not supported; CoreScope needs PostgreSQL 16 or newer`**
Upgrade the PostgreSQL server.

**`pgschema: database schema is at version N but this binary only knows up to M; a newer CoreScope has upgraded it, run that version`**
A newer CoreScope migrated this database. Run that version or newer; migrations are
forward-only.

**`applying postgres schema: ...` or permission denied when creating tables**
The ingestor's role cannot create tables. It must own the database and schema; use the writer
role from `scripts/postgres-roles.sh`.

### Configuration

**`db.driver "<value>" is not recognised; use "sqlite" (or sqlite3) or "postgres" (or postgresql, pg)`**
Fix the driver name.

**`db.driver=postgres requires db.dsn (or DB_DSN)`**
Set a DSN. In the Docker image, set `DB_DSN` (the ingestor container) and `DB_DSN_SERVER` (the
server container); in the single-container layout, `DB_DSN_INGESTOR` and `DB_DSN_SERVER`.

**`[entrypoint] DB_DSN / DB_DSN_INGESTOR / DB_DSN_SERVER must not contain a double quote, backslash or newline`**
Use a `postgres://` URL and percent-encode the password.

**Docker image refuses to start on PostgreSQL**
The entrypoint logs `[entrypoint] postgres: ...` and exits. Typical causes and fixes:
`config.json sets db.dsn` (remove it; pass the DSNs in the containers' environment);
`config.json selects PostgreSQL (db.driver), but the environment does not` (set `DB_DRIVER=postgres`
and the DSN on the container, and remove `db.driver` from `config.json`);
`DISABLE_INGESTOR=true but DB_DSN_INGESTOR is set` (the writer DSN must not be given to the
server container); `DB_DRIVER=... but a DB_DSN* is set` (unset one of them); `/app/data/.env is readable by corescope-server` (`chmod 600` it);
`config.json is not readable by corescope-server` (make it readable by others or by group
`corescope-share`); `SERVER_RUN_AS_UID` is not a number, is 0, equals the ingestor's uid, or
its uid or gid belongs to another account or group (choose another value);
`corescope-server cannot reach /app/data/shared` (`/app/data` must be searchable by others);
`/app/config.json must be a regular file in /app/data` (not a symlink or a file elsewhere).
`WARNING: userManagement.dbPath ... is outside /app/data/shared` is not fatal: move `users.db`
into the shared directory and point `dbPath` at it (or move the accounts to PostgreSQL, which
needs no file).

**A geo-filter save is logged as non-atomic**
Expected when `config.json`'s directory is not writable by the server (the Docker image on
PostgreSQL): it backed the file up to `config.json.bak` in `/app/data/shared` and rewrote it in
place. If the save failed midway, copy the `.bak` back.

**The ingestor container is up but sees no MQTT broker, or stopped working after `prod` restarted (Compose).**
The ingestor shares `prod`'s network namespace. Run `docker compose -f docker-compose.yml -f
docker-compose.postgres.yml up -d` so both are recreated together.

**The server connects with the wrong DSN.**
Remove `db.driver` and `db.dsn` from `config.json`; the server prefers `config.json` over the
environment, and on PostgreSQL in the image `config.json` may not select the database.

**The container warns "the ingestor runs in this container, so its writer DSN is in this container too."**
You are on the single-container layout. Use the Compose override, or run the ingestor as its own
container and set `DISABLE_INGESTOR=true` on the server's.

**The container warns that `/etc/caddy/Caddyfile` does not disable Caddy's admin API.**
Add a global block `{ admin off }` at the top of your custom Caddyfile.

### `corescope-migrate`

**`target is not empty (table <name> has rows); refusing to overwrite. ...`**
`copy` only writes to an empty target. Use a new PostgreSQL database, or a SQLite path that does
not exist yet. Nothing is dropped for you.

**`source <db> ... ; start the ingestor once on the source so its migrations finish, then rerun, or pass -allow-pending-migrations to copy it as it is`**
The SQLite source has unfinished async migrations or no `_async_migrations` table. Start the
ingestor on it and let the migrations finish. Use `-allow-pending-migrations` only as described
[above](#moving-an-existing-sqlite-install). A PostgreSQL source is always strict.

**`target SQLite file <path> already exists; refusing to overwrite. ...`**, **`<path>-wal exists (left over from an earlier database at this path); ...`**
Give a path that does not exist yet, or remove the leftover file.

**A failed copy into SQLite leaves `<path>.partial`.**
The tool prints the `rm` command. Run it and rerun the copy. A failed copy into PostgreSQL leaves
the target empty.

**`the source holds N values in M columns that Postgres cannot store (listed above). Nothing was copied. ...`**
The lines above it name each value: `rejected: table <table>, row <primary key>, column <column>:
<what is wrong>`, at most 20 per column, then a total. Text that is not valid UTF-8 or contains
a NUL byte can be copied with `-repair-text`, which stores U+FFFD in place of those bytes. The
rest (a primary-key value, text in a number column) must be corrected in the SQLite file, with
the ingestor stopped. The target is still empty, so rerun the copy afterwards.

**`COPY into <table> ...: duplicate key value violates unique constraint "<name>" (SQLSTATE 23505). -repair-text repaired N values in table <table> ...`**
A value that differed from another only in invalid UTF-8 or NUL bytes is the same value once
repaired, and the column is unique. The repaired values of that table are listed above the
error: correct such a row in the SQLite file and rerun. Nothing was committed.

**`COMMIT was sent to <target> but its answer did not arrive, so the outcome is unknown: ...`**
The connection was lost while the copy committed, so the target holds the whole copy or none of
it. Run `verify` (with `-repair-text` if the copy used it). If it passes, the copy is in: run
`ANALYZE;` and carry on. If the target is empty, rerun the copy.

**`verify: N of M tables differ; -repair-text accounts for K differing rows: ...`**
The copy was made with `-repair-text`, so those rows hold U+FFFD where the source holds bytes
PostgreSQL rejects. Run `verify -repair-text` to compare with that repair applied.

**`WARNING: no planner statistics for N of M tables (...): ...`**, **`WARNING: no planner statistics for any of the M tables: ...`**
The copy is committed and verified; only the planner statistics are missing, which makes the
first start slow until autovacuum has analyzed the tables. The text after the first colon is the
reason. Connect as the role that owns the tables (the writer; after `copy-users`, the accounts
role) or as a superuser and run `ANALYZE;`.

### `scripts/postgres-roles.sh`

**`PG_ADMIN_URL must not contain a password (it would be visible in ps); set PGPASSWORD or use ~/.pgpass`**
Remove the password from the URL and set `PGPASSWORD` or use `~/.pgpass`.

**`role <name> exists but was not set up by this script as the CoreScope writer|reader; set CORESCOPE_ADOPT=1 to take it over (its password is reset)`**, **`database <db> exists and is owned by <owner>, not <writer>; set CORESCOPE_ADOPT=1 to take it over`**
The script marks the roles it sets up and will not touch another application's role or database.
If the existing role or database really is meant for CoreScope, rerun with `CORESCOPE_ADOPT=1`
(the role's password is reset). It never touches a superuser, even then.

**`PG_ADMIN_URL must connect as a superuser (connected as <role>)`**, **`role <name> is a superuser; choose another name for CoreScope`**
Connect as a superuser, and pick role names that are not existing superusers; the script will not
demote an account.

**`... must match ^[a-z_][a-z0-9_]{0,62}$ and not start with pg_`**
Choose a valid role or database name.

**`psql not found`**, or an error near `\getenv`
Install `psql` 15 or newer.
