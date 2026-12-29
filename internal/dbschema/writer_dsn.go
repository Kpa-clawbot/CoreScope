package dbschema

// WriterDSN builds the DSN every writer must open the database with.
//
// It lives here because this package is the one thing cmd/ingestor and
// cmd/migrate both import, and they are the only two writers. Keeping the
// string in one place is not tidiness: cmd/migrate previously opened with a
// bare path, which under github.com/mattn/go-sqlite3 silently means
// synchronous=NORMAL, so the durability the ingestor DSN carefully pins was
// lost the moment anyone ran the migrate CLI against the same database. Two
// copies of a DSN is how that happens.
//
// Every parameter is deliberate:
//
//   - _journal_mode=WAL — cmd/server reads concurrently and needs WAL.
//   - _synchronous=FULL — SQLite's own default, and what modernc.org/sqlite
//     left in place. mattn defaults this connection to NORMAL and executes the
//     pragma unconditionally, so it must be stated to be kept. NORMAL can lose
//     recent transactions on power loss.
//   - _auto_vacuum=incremental — cmd/ingestor/maintenance.go drives
//     incremental_vacuum. Only takes effect on a database created with it.
//   - _foreign_keys=on — the schema relies on FK enforcement.
//   - _busy_timeout=5000 — writers serialise behind the reader.
//   - _cache_size=-32768 — up to 32 MiB of page cache, pinned so it cannot
//     drift: it is a C allocation and therefore sits outside GOMEMLIMIT. A
//     writer has one connection, so this is the total. It keeps the interior
//     pages of a multi-million-row observations table and its indexes
//     resident; at SQLite's default of 2 MiB every insert re-reads them.
//   - _txlock=immediate — BEGIN takes the write lock up front. A deferred
//     transaction that reads before it writes cannot wait on _busy_timeout
//     for the upgrade: it fails at once with SQLITE_BUSY when another process
//     (cmd/migrate, a sqlite3 shell) holds or just released the lock.
//     Statements outside a transaction are not affected.
func WriterDSN(path string) string {
	return path +
		"?_journal_mode=WAL" +
		"&_synchronous=FULL" +
		"&_auto_vacuum=incremental" +
		"&_foreign_keys=on" +
		"&_busy_timeout=5000" +
		"&_cache_size=-32768" +
		"&_txlock=immediate"
}
