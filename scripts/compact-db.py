#!/usr/bin/env python3
"""Convert the existing observations of a CoreScope database to db.compactStorage.

With db.compactStorage the ingestor stores new observations in a compact form;
this does the same to the rows already there:

  observations.raw_hex        header and path only. The payload is the same in
                              every copy of a packet and stays in
                              transmissions.raw_hex; a row whose frame could not
                              be put back together exactly is left alone.
  observations.resolved_path  NULL. The server resolves the path when it shows
                              the packet. This cannot be undone: the names known
                              when the packet was heard are gone.

Stop CoreScope (server and ingestor) first and keep a backup. The version with
compactStorage must have run once, so that its migrations are complete. Then:

  python3 scripts/compact-db.py /path/to/meshcore.db --dry-run
  python3 scripts/compact-db.py /path/to/meshcore.db

and set "db": {"compactStorage": true} in config.json before starting again.

It can be interrupted and run again. The last step, VACUUM, gives the freed
space back to the file system and needs twice the size of the database in free
space next to it; skip it with --no-vacuum.
"""
import argparse
import contextlib
import os
import shutil
import sqlite3
import sys
import time


def header_prefix_len(raw):
    """packetpath.HeaderPrefixLen: hex characters before the payload, 0 if unknown."""
    try:
        head = bytes.fromhex(raw[:12])
    except (ValueError, TypeError):
        return 0
    at = 5 if head and head[0] & 3 in (0, 3) else 1  # after the transport codes
    if len(head) <= at:
        return 0
    size, hops = (head[at] >> 6) + 1, head[at] & 63
    if size > 3 or size * hops > 64:
        return 0
    n = 2 * (at + 1 + size * hops)
    return n if n <= len(raw) else 0


COMPACT_PREFIX = "+"


def compact_frame(raw, packet_raw):
    """The marked compact form of raw, or raw itself if it was not shortened."""
    if not isinstance(raw, str) or raw.startswith(COMPACT_PREFIX):
        return raw
    n, m = header_prefix_len(raw), header_prefix_len(packet_raw)
    if n and n < len(raw) and m and m < len(packet_raw) and packet_raw[m:] == raw[n:]:
        return COMPACT_PREFIX + raw[:n]
    return raw


def mib(n):
    return "%.1f MiB" % ((n or 0) / 1048576)


def fail(message):
    raise SystemExit("error: " + message)


def open_database(path, dry_run):
    if not os.path.isfile(path):
        fail("no database at %s" % path)
    uri = "file:%s?mode=%s" % (path.replace("%", "%25").replace("?", "%3f").replace("#", "%23"), "ro" if dry_run else "rw")
    db = sqlite3.connect(uri, uri=True, timeout=2, isolation_level=None)
    db.create_function("compact_frame", 2, compact_frame, deterministic=True)
    if not dry_run:
        # With exclusive locking the first access fails while any other process
        # has the database open, even one that is only reading.
        db.execute("PRAGMA locking_mode = EXCLUSIVE")
        try:
            db.execute("BEGIN EXCLUSIVE")
            db.execute("COMMIT")
        except sqlite3.OperationalError as e:
            db.close()
            fail("the database is in use (%s); stop the CoreScope server and ingestor first" % e)
    return db


def check_ready(db):
    """The rows may only shrink once every migration that reads them is done."""
    columns = {r[1] for r in db.execute("PRAGMA table_info(observations)")}
    if not {"raw_hex", "resolved_path", "transmission_id", "path_json"} <= columns:
        fail("not a current CoreScope database: observations lacks raw_hex or resolved_path")
    migrations = {}
    if db.execute("SELECT 1 FROM sqlite_master WHERE name = '_async_migrations'").fetchone():
        migrations = dict(db.execute("SELECT name, status FROM _async_migrations"))
    # Reads the payload length of adverts from observations.raw_hex.
    migrations.setdefault("advert_route_evidence_v1", "not run")
    unfinished = sorted("%s (%s)" % m for m in migrations.items() if m[1] != "done")
    if unfinished:
        fail("migrations not finished: %s; start this version of CoreScope and let them complete" % ", ".join(unfinished))


def sizes(db):
    return db.execute("SELECT COUNT(*), SUM(length(raw_hex)), SUM(length(resolved_path)) FROM observations").fetchone()


FRAME = "compact_frame(raw_hex, (SELECT raw_hex FROM transmissions WHERE id = transmission_id))"


def convert(db, batch):
    first, last = db.execute("SELECT MIN(id), MAX(id) FROM observations").fetchone()
    if first is None:
        return 0
    changed, start, shown = 0, first, time.monotonic()
    while start <= last:
        db.execute("BEGIN")
        changed += db.execute(
            "UPDATE observations SET raw_hex = " + FRAME + ", resolved_path = NULL WHERE id BETWEEN ? AND ?"
            " AND (resolved_path IS NOT NULL OR raw_hex IS NOT " + FRAME + ")", (start, start + batch - 1)).rowcount
        db.execute("COMMIT")
        start += batch
        if time.monotonic() - shown > 5:
            shown = time.monotonic()
            print("  %d%%" % (100 * (min(start, last) - first) / max(1, last - first)), flush=True)
    return changed


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("db", help="path of meshcore.db")
    p.add_argument("--dry-run", action="store_true", help="only report what would be saved")
    p.add_argument("--no-vacuum", action="store_true", help="keep the freed space inside the file")
    p.add_argument("--batch", type=int, default=50000, help="observations per transaction (default: %(default)s)")
    args = p.parse_args(argv)
    if args.batch < 1:
        p.error("--batch must be at least 1")

    with contextlib.closing(open_database(args.db, args.dry_run)) as db:
        return run(db, args)


def run(db, args):
    check_ready(db)
    rows, frames, paths = sizes(db)
    print("%d observations: raw_hex %s, resolved_path %s" % (rows, mib(frames), mib(paths)))
    if args.dry_run:
        after = db.execute("SELECT SUM(length(" + FRAME + ")) FROM observations").fetchone()[0]
        print("would become: raw_hex %s, resolved_path 0.0 MiB" % mib(after))
        return 0

    before = os.path.getsize(args.db)
    folder = os.path.dirname(os.path.abspath(args.db))
    if not args.no_vacuum and shutil.disk_usage(folder).free < before * 2:
        fail("VACUUM needs %s of free space next to the database; free some or pass --no-vacuum" % mib(before * 2))
    os.environ.setdefault("SQLITE_TMPDIR", folder)  # VACUUM's copy; /tmp may be small, or memory
    print("converting...", flush=True)
    changed = convert(db, args.batch)
    _, frames, _ = sizes(db)
    print("%d rows converted: raw_hex %s, resolved_path 0.0 MiB" % (changed, mib(frames)))
    if not args.no_vacuum:
        print("VACUUM...", flush=True)
        db.execute("VACUUM")
    db.execute("PRAGMA wal_checkpoint(TRUNCATE)")
    print("database file: %s -> %s" % (mib(before), mib(os.path.getsize(args.db))))
    return 0


if __name__ == "__main__":
    sys.exit(main())
