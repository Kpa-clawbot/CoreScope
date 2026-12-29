# Database

CoreScope uses SQLite in WAL (Write-Ahead Log) mode for both the server
(read-only) and ingestor (read-write).

## WAL mode

WAL mode allows concurrent reads while writes happen. It is set automatically
at connection time via `PRAGMA journal_mode=WAL`. No operator action needed.

The WAL file (`meshcore.db-wal`) grows during writes and is checkpointed
(merged back into the main DB) periodically and at clean shutdown.

## Auto-vacuum

By default, SQLite does not shrink the database file after `DELETE` operations.
Deleted pages are marked free and reused by future writes, but the file size
on disk stays the same. This is surprising when lowering retention settings.

### New databases

Databases created after this feature was added automatically have
`PRAGMA auto_vacuum = INCREMENTAL`. After each retention reaper cycle,
CoreScope runs `PRAGMA incremental_vacuum(N)` to return free pages to the OS.

### Existing databases

The `auto_vacuum` mode is stored in the database header and can only be changed
by rewriting the entire file with `VACUUM`. CoreScope will **not** do this
automatically — on large databases (5+ GB seen in the wild) it takes minutes
and holds an exclusive lock.

**To migrate an existing database:**

1. At startup, CoreScope logs a warning:
   ```
   [db] auto_vacuum=NONE — DB needs one-time VACUUM to enable incremental auto-vacuum.
   ```
2. **Ensure at least 2× the database file size in free disk space.** Full VACUUM
   creates a temporary copy of the entire file — on a near-full disk it will fail.
3. Set `db.vacuumOnStartup: true` in your `config.json`:
   ```json
   {
     "db": {
       "vacuumOnStartup": true
     }
   }
   ```
4. Restart CoreScope. The one-time `VACUUM` will run and block startup.
5. After migration, remove or set `vacuumOnStartup: false` — it's not needed again.

### Configuration

| Field | Default | Description |
|-------|---------|-------------|
| `db.vacuumOnStartup` | `false` | One-time full VACUUM to enable incremental auto-vacuum |
| `db.incrementalVacuumPages` | `1024` | Pages returned to OS per reaper cycle |
| `db.compactStorage` | `false` | See [Compact storage](#compact-storage) |

## Manual VACUUM

You can also run a manual vacuum from the SQLite CLI:

```bash
sqlite3 data/meshcore.db "PRAGMA auto_vacuum = INCREMENTAL; VACUUM;"
```

This is equivalent to `vacuumOnStartup: true` but can be done offline.

> ⚠️ Full VACUUM requires **2× the database file size** in free disk space (it
> creates a temporary copy). Check with `ls -lh data/meshcore.db` before running.

## Compact storage

Off by default. With `db.compactStorage: true` the ingestor stores two columns of
each new observation in a shorter form:

- `raw_hex` holds the frame's header and path prefixed with `+` (marking rows
  that were shortened). The payload is the same in every copy of a packet and
  stays in `transmissions.raw_hex`; the server puts the two together. Frames
  that cannot be restored exactly, or genuinely truncated frames with no payload
  bytes to drop, are stored whole without the `+` marker.
- `resolved_path` stays empty. The server resolves the path when it shows the
  packet.

On a test database of 90,000 packets and 1,000,000 observations it halved the file
(510 MiB to 241 MiB).

What you give up:

- An old packet shows the nodes its hops mean **now**, not those they meant when it
  was heard: a relay that has left the node list since is no longer named, and a hop
  that a new node made ambiguous is not either.
- Other programs that read the database, and the `packets_v` view, get the shortened
  frames.
- Switching it off again stops compacting new observations, but observations
  already stored in compact form keep their shortened frames and empty resolved
  paths while the server also has `compactStorage: false`. Leave it enabled on
  the server until those rows age out if you want them reconstructed and
  resolved. A version of CoreScope without this setting shows the shortened
  frames as they are.

The server and the ingestor both read the setting: restart both. It applies to new
observations. To convert the existing ones, stop CoreScope, back up the database and
run:

```bash
python3 scripts/compact-db.py data/meshcore.db --dry-run   # what would it save?
python3 scripts/compact-db.py data/meshcore.db
```

It refuses to run while CoreScope has the database open, or before this version's
background migrations are complete. Like any full `VACUUM`, its last step needs **2×
the database file size** in free disk space (`--no-vacuum` skips it).

## Checking current mode

```bash
sqlite3 data/meshcore.db "PRAGMA auto_vacuum;"
```

- `0` = NONE (default for old databases)
- `1` = FULL (automatic, but slower writes)
- `2` = INCREMENTAL (recommended — CoreScope triggers vacuum after deletes)

See [#919](https://github.com/Kpa-clawbot/CoreScope/issues/919) for background on this feature.
