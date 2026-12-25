# corescope-migrate

Operator tool that brings a CoreScope database to the current schema and moves
an installation between SQLite and PostgreSQL. Built with the other binaries
(`make build` puts `corescope-migrate` in `dist/`). The Docker image ships it too, at `/app/corescope-migrate`.

Modes:

| Mode | Command | Use |
|------|---------|-----|
| Legacy | `corescope-migrate -db <sqlite path>` | Bring a SQLite file to the current schema |
| Copy | `corescope-migrate copy -from <db> -to <db>` | Copy a whole database between backends, verified |
| Verify | `corescope-migrate verify -a <db> -b <db>` | Compare two databases |
| Copy users | `corescope-migrate copy-users -from sqlite:<users.db> -to postgres://…` | Move the optional accounts store to PostgreSQL, verified |
| Verify users | `corescope-migrate verify-users -a <db> -b <db>` | Compare two account stores |

## `<db>` forms

- `sqlite:<path>` for a SQLite file, e.g. `sqlite:/data/meshcore.db`
- `postgres://…` or `postgresql://…` for PostgreSQL

Credentials come from the URL or the standard PostgreSQL environment
(`PGPASSWORD`, `PGSSLMODE`, ...). Prefer a password-less URL plus `PGPASSWORD` or
`~/.pgpass`: a password inside a URL on the command line shows in `ps` and your
shell history. Passwords are redacted in all output.

## Legacy mode

```bash
corescope-migrate -db data/meshcore.db
```

Applies the schema migrations to one SQLite file and exits. CI uses it to
prepare a fixture without starting the ingestor. In production the ingestor
migrates its own database at start, so you rarely need this.

## copy

```bash
corescope-migrate copy -from <db> -to <db> [-batch 5000] [-allow-pending-migrations] [-allow-dropped-data]
```

| Flag | Default | Meaning |
|------|---------|---------|
| `-from` | required | Source database. Must be fully migrated |
| `-to` | required | Target database. Must be empty |
| `-batch` | 5000 | Rows per COPY call (PostgreSQL target) or per transaction (SQLite target) |
| `-allow-pending-migrations` | off | Accept a SQLite source whose `_async_migrations` table is missing or unfinished |
| `-allow-dropped-data` | off | Accept a source holding data the target schema has no table or column for; that data is not copied |

Safety behaviour:

- **Stop the ingestor first.** The copy reads one snapshot; rows written after
  it are not copied. The tool prints a warning.
- **The source must be fully migrated.** A SQLite source must pass the schema
  readiness check and have every `_async_migrations` row done. If not, start the
  ingestor once on the source and let it finish.
- **`-allow-pending-migrations` skips that check and copies the data as it is.**
  A table the source lacks is created empty in the target, and a nullable column
  it lacks is copied as NULL (the tool warns about each). A missing NOT NULL
  column is never papered over: the copy fails and tells you to start the
  ingestor once on the source. PostgreSQL will not run the skipped backfills
  afterwards. Use the flag only for a source you know does not need them, such
  as a file prepared with `-db`.
- **Data the target has no place for is refused.** A source table the target
  schema does not have, holding rows, or a source column it does not have,
  holding a non-NULL value, fails the copy before any row is written (a SQLite
  target file is not created), and the error lists every such table with its row
  count and every such column. An empty table or an all-NULL column only gets a
  warning. **`-allow-dropped-data` copies without that data:** each item is
  warned about and named again in the final summary, which then no longer says
  that all tables match. The tables skipped on purpose (`observation_hops`,
  below) are not affected.
- **The target schema is created if absent. A non-empty target is refused.**
  The tool never drops or deletes anything. A PostgreSQL schema that holds
  tables but no `schema_version` is not a CoreScope database and is refused
  before anything is created. A SQLite target path that already exists, even an
  empty file or a symlink, is always refused, as are leftover `-wal`, `-shm` or
  `.partial` files next to it: give a path that does not exist yet.
- **Into PostgreSQL:** one transaction using COPY, verified before COMMIT. A
  failure leaves the target empty; fix the cause and rerun.
- **Into SQLite:** builds `<path>.partial`, verifies it, then publishes it as
  `<path>` with a hard link and removes the `.partial` name. The link fails
  rather than replace anything, so an existing target is never overwritten. On
  failure the `.partial` file stays (it is not a usable database) and the tool
  prints the exact `rm` command.
- Every primary key is preserved and sequences are set afterwards. A value in a
  SQLite INTEGER column that cannot be converted fails the copy, naming the
  table, primary key and column.
- The `observation_hops` tables (an opt-in SQLite-only index) are not copied;
  the ingestor rebuilds them.

Throughput measured on one install: SQLite to PostgreSQL about 36.7k rows/s
(roughly 9 minutes per 20 million observations); PostgreSQL to SQLite about 61k
rows/s.

## verify

```bash
corescope-migrate verify -a <db> -b <db>
```

Compares row counts and an ordered content digest per table. On a mismatch it
prints the first differing primary key and exits 1. A table or column only one
side has is listed with its row count (for a column, its non-NULL values); it
exits 1 if any of them holds data, so a copy made with `-allow-dropped-data`
does not verify against its source. `copy` runs the same check
itself; run `verify` again later to confirm a restored or reloaded database.

## copy-users

```bash
corescope-migrate copy-users -from sqlite:<users.db> -to postgres://<accounts role>@host/db [-batch 5000] [-allow-dropped-data]
```

Moves the user-accounts store (`userManagement`, SQLite `users.db`) into the
PostgreSQL schema `corescope_users`. It reuses the `copy` machinery, so the
same guarantees apply: one transaction with COPY, digests verified before
COMMIT, a failure leaves the target empty, passwords redacted in all output.

- Source is a SQLite `users.db` only, opened read-only; the target is
  PostgreSQL only. **Stop the CoreScope server first.**
- The source `schema_version` must equal the one this binary's accounts store
  creates. If not, the tool refuses; start the server once on the source so it
  migrates `users.db`, then rerun.
- The schema `corescope_users` is created through the same code the server uses
  (`users.OpenPostgres`), so migrations match exactly. The connecting role must
  own the schema (or be able to create it); use the accounts role from
  [docs/postgresql.md](../../docs/postgresql.md), not the measurement writer.
- A non-empty target is refused (every table empty except `schema_version`).
  Every table present in the target schema is copied, in foreign-key order,
  with all ids preserved; identity sequences are set to MAX(id)+1.
  `schema_version` is not copied. `mail_events` keeps its insertion order
  (SQLite's implicit rowid becomes the Postgres `rowid` column).

## verify-users

```bash
corescope-migrate verify-users -a sqlite:<users.db> -b postgres://<accounts role>@host/db
```

`verify` for account stores: row counts and an ordered digest per table, on a
SQLite `users.db` or the Postgres `corescope_users` schema. Put the Postgres
store (the copy) as `-b`; its schema is the reference. `copy-users` runs the
same check itself.

## Examples

SQLite to PostgreSQL (the target role must own the schema; see
[docs/postgresql.md](../../docs/postgresql.md)):

```bash
# 1. stop the ingestor
export PGPASSWORD=…            # the writer role's password, from your secret store
corescope-migrate copy \
  -from sqlite:/data/meshcore.db \
  -to   postgres://corescope_writer@db:5432/corescope?sslmode=require
corescope-migrate verify \
  -a sqlite:/data/meshcore.db \
  -b postgres://corescope_writer@db:5432/corescope?sslmode=require
# 2. set db.driver=postgres and db.dsn (or DB_DRIVER / DB_DSN), start ingestor, then server
```

Back to SQLite:

```bash
corescope-migrate copy \
  -from postgres://corescope_writer@db:5432/corescope?sslmode=require \
  -to   sqlite:/data/meshcore.db
```

then set the driver back to `sqlite`.

The usage text shows only password-less URLs.

Accounts store, same way (stop the server first). The target schema must already exist:
run `scripts/postgres-roles.sh` with `CORESCOPE_ACCOUNTS_PASSWORD` set, which creates
`corescope_users` owned by the accounts role, and copy as that role. A superuser, the database
owner or a role with CREATE on the database is refused.

```bash
export PGPASSWORD=…            # the accounts role's password
corescope-migrate copy-users -from sqlite:/data/users.db -to postgres://corescope_accounts@db:5432/corescope
corescope-migrate verify-users -a sqlite:/data/users.db -b postgres://corescope_accounts@db:5432/corescope
```

Exit codes: 0 success, 1 failure or verify mismatch, 2 usage error.
