package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// allMatch is the summary verify prints only when nothing was left out.
const allMatch = "verify: all "

func wantNoTarget(t *testing.T, dst string) {
	t.Helper()
	for _, f := range []string{dst, dst + ".partial"} {
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Errorf("a refused copy left %s behind (%v)", f, err)
		}
	}
}

func wantNoAllMatch(t *testing.T, out string) {
	t.Helper()
	if strings.Contains(out, allMatch) {
		t.Errorf("output claims every table matches although data was left out:\n%s", out)
	}
}

// A source table the target schema does not know, holding rows, is refused
// before the target exists. With -allow-dropped-data the copy runs and the
// summary names the table; verify then reports it and fails.
func TestCopyRefusesUnknownTableWithRows(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `CREATE TABLE legacy_extra (id INTEGER PRIMARY KEY, v TEXT)`)
	mustExec(t, db, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 500)
		INSERT INTO legacy_extra (id, v) SELECT i, 'row ' || i FROM n`)
	mustExec(t, db, `CREATE TABLE legacy_other (id INTEGER PRIMARY KEY)`)
	mustExec(t, db, `INSERT INTO legacy_other (id) VALUES (1), (2)`)
	db.Close()

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantFail(t, code, out,
		"table legacy_extra (500 rows), table legacy_other (2 rows)",
		"Pass -allow-dropped-data")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	wantNoAllMatch(t, out)
	wantNoTarget(t, dst)

	code, out = run(t, "copy", "-allow-dropped-data", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantOK(t, code, out)
	wantNoAllMatch(t, out)
	for _, s := range []string{
		"WARNING: source table legacy_extra (500 rows) has no counterpart in the target schema; it is NOT copied",
		"NOT on side b (-allow-dropped-data): table legacy_extra (500 rows), table legacy_other (2 rows)",
		"-allow-dropped-data left out of the copy: table legacy_extra (500 rows), table legacy_other (2 rows)",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}

	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+dst)
	wantFail(t, code, out,
		"verify: table legacy_extra (500 rows) exists on side a only",
		"side a holds data side b has no counterpart for: table legacy_extra (500 rows), table legacy_other (2 rows)")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	wantNoAllMatch(t, out)
}

// An unknown table without rows and an unknown column holding only NULLs are
// not data: the copy warns and succeeds, and verify lists them as notes.
func TestCopyAllowsUnknownEmptyTableAndNullColumn(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `CREATE TABLE legacy_empty (id INTEGER PRIMARY KEY, v TEXT)`)
	mustExec(t, db, `ALTER TABLE nodes ADD COLUMN legacy_note TEXT`)
	db.Close()

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantOK(t, code, out)
	for _, s := range []string{
		"WARNING: source table legacy_empty (0 rows) has no counterpart in the target schema; it is NOT copied",
		"WARNING: source column nodes.legacy_note (0 non-NULL values) has no counterpart in the target schema; it is NOT copied",
		allMatch, "the copy is verified",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}

	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+dst)
	wantOK(t, code, out)
	for _, s := range []string{
		"verify: table legacy_empty (0 rows) exists on side a only",
		"verify: column nodes.legacy_note (0 non-NULL values) exists on side a only",
		allMatch,
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}
}

// A source column the target schema does not know is refused once one row
// holds a value in it.
func TestCopyRefusesUnknownColumnWithData(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `ALTER TABLE nodes ADD COLUMN legacy_note TEXT`)
	mustExec(t, db, `UPDATE nodes SET legacy_note = 'keep me' WHERE public_key = 'ff01'`)
	db.Close()

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantFail(t, code, out, "column nodes.legacy_note (1 non-NULL values)", "Pass -allow-dropped-data")
	wantNoAllMatch(t, out)
	wantNoTarget(t, dst)

	code, out = run(t, "copy", "-allow-dropped-data", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantOK(t, code, out)
	wantNoAllMatch(t, out)
	if s := "-allow-dropped-data left out of the copy: column nodes.legacy_note (1 non-NULL values)"; !strings.Contains(out, s) {
		t.Errorf("output lacks %q", s)
	}

	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+dst)
	wantFail(t, code, out, "verify: column nodes.legacy_note (1 non-NULL values) exists on side a only",
		"side a holds data side b has no counterpart for: column nodes.legacy_note (1 non-NULL values)")
	wantNoAllMatch(t, out)
}

// The tables skipped on purpose stay skipped without the flag, rows or not,
// in copy and in verify.
func TestSkippedTablesAreNotDroppedData(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `CREATE TABLE IF NOT EXISTS observation_hops (hop TEXT NOT NULL, timestamp INTEGER NOT NULL, observation_id INTEGER NOT NULL,
		PRIMARY KEY (hop, timestamp, observation_id)) WITHOUT ROWID`)
	mustExec(t, db, `INSERT INTO observation_hops (hop, timestamp, observation_id) VALUES ('ab', 1, 11), ('cd', 2, 11)`)
	db.Close()

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantOK(t, code, out)
	for _, s := range []string{"skipping observation_hops: ", allMatch, "the copy is verified"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}
	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+dst)
	wantOK(t, code, out)
	if !strings.Contains(out, allMatch) || strings.Contains(out, "side a only") {
		t.Errorf("verify should not report a skipped table:\n%s", out)
	}
}

// verify reports a table only one side has, with its row count, and fails
// when it holds rows, whichever side that is.
func TestVerifyReportsOneSidedTable(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantOK(t, code, out)

	db := openWriter(t, src)
	mustExec(t, db, `CREATE TABLE only_here (id INTEGER PRIMARY KEY, v TEXT)`)
	mustExec(t, db, `INSERT INTO only_here (id, v) VALUES (1, 'a'), (2, 'b'), (3, 'c')`)
	db.Close()

	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+dst)
	wantFail(t, code, out, "verify: table only_here (3 rows) exists on side a only",
		"side a holds data side b has no counterpart for: table only_here (3 rows)")
	wantNoAllMatch(t, out)

	code, out = run(t, "verify", "-a", "sqlite:"+dst, "-b", "sqlite:"+src)
	wantFail(t, code, out, "verify only_here", "MISMATCH rows a=0 b=3 — table is missing on side a")
	wantNoAllMatch(t, out)
}
