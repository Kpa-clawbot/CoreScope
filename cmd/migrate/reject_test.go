package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/meshcore-analyzer/dbx"
)

// seedBadText puts text Postgres rejects into three tables of a source made
// by newSource: a name cut inside a multi-byte character (what a byte-wise
// truncation leaves behind), NUL bytes and stray bytes. Two of them sit in
// observations, the last table in copy order, several batches apart at
// -batch 7.
func seedBadText(t testing.TB, path string) {
	t.Helper()
	db := openWriter(t, path)
	mustExec(t, db, `UPDATE dropped_packets SET node_name = ? WHERE id = 5`, "Caf\xc3")
	mustExec(t, db, `UPDATE dropped_packets SET observer_name = ? WHERE id = 900`, "ob\x00server")
	mustExec(t, db, `INSERT INTO dropped_packets (id, reason, node_name, dropped_at) VALUES (901, 'bad sig', ?, '2025-03-01 10:00:00')`, "\xff\xfe tail")
	mustExec(t, db, `UPDATE nodes SET name = ? WHERE public_key = 'ff01'`, "a\x00b\xf0\x9f")
	mustExec(t, db, `UPDATE observations SET path_json = ? WHERE id = 16`, "[\"A\xe2\x82\"]")
	mustExec(t, db, `UPDATE observations SET path_json = ? WHERE id = 151`, "\x00")
	db.Close()
}

// badTextLines are the report lines seedBadText's values produce, less the
// leading "rejected: " or "repaired: ".
var badTextLines = []string{
	`table dropped_packets, row id=5, column node_name: text is not valid UTF-8 at byte offset 3 (Postgres rejects it): "Caf\xc3"`,
	`table dropped_packets, row id=900, column observer_name: text contains a NUL byte at byte offset 2 (Postgres rejects it): "ob\x00server"`,
	`table dropped_packets, row id=901, column node_name: text is not valid UTF-8 at byte offset 0 (Postgres rejects it): "\xff\xfe tail"`,
	`table nodes, row public_key="ff01", column name: text is not valid UTF-8 at byte offset 3 and contains a NUL byte at byte offset 1 (Postgres rejects it): "a\x00b\xf0\x9f"`,
	`table observations, row id=16, column path_json: text is not valid UTF-8 at byte offset 3 (Postgres rejects it): "[\"A\xe2\x82\"]"`,
	`table observations, row id=151, column path_json: text contains a NUL byte at byte offset 0 (Postgres rejects it): "\x00"`,
}

// badTextTotals are the per-column totals for seedBadText's values.
var badTextTotals = []string{
	"dropped_packets.node_name: 2 values",
	"dropped_packets.observer_name: 1 value",
	"nodes.name: 1 value",
	"observations.path_json: 2 values",
}

func wantOnce(t *testing.T, out string, substrs ...string) {
	t.Helper()
	for _, s := range substrs {
		if n := strings.Count(out, s); n != 1 {
			t.Errorf("output has %q %d times, want once:\n%s", s, n, out)
		}
	}
}

func wantEmptyPostgres(t *testing.T, pg *sql.DB) {
	t.Helper()
	for _, tbl := range []string{"catalog_keys", "dropped_packets", "nodes", "transmissions", "observations"} {
		if n := count(t, pg, tbl); n != 0 {
			t.Errorf("%s has %d rows after a refused copy", tbl, n)
		}
	}
}

func pgText(t *testing.T, pg *sql.DB, query string, args ...any) string {
	t.Helper()
	var s string
	if err := pg.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

// One run lists every value Postgres would reject, in every table, and
// leaves the target empty. Before, the copy stopped at the first one.
func TestCopyListsEveryRejectedValue(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	seedBadText(t, src)

	for attempt := 0; attempt < 2; attempt++ { // the rerun finds the target still empty
		code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
		wantFail(t, code, out, "rolled back", "Nothing was copied", "-repair-text",
			"the source holds 6 values in 4 columns that Postgres cannot store")
		if code != 1 {
			t.Errorf("exit %d, want 1", code)
		}
		for _, l := range badTextLines {
			wantOnce(t, out, "rejected: "+l)
		}
		for _, l := range badTextTotals {
			wantOnce(t, out, "rejected: "+l)
		}
		// Tables before the first rejected value were copied (and rolled
		// back); from that table on, rows are only checked.
		for _, s := range []string{"copied catalog_keys", "checked dropped_packets", "checked nodes", "checked observations"} {
			if !strings.Contains(out, s) {
				t.Errorf("output lacks %q", s)
			}
		}
		// The same command would fail again: the remedy is in the FAILED line.
		for _, s := range []string{"copied dropped_packets", "copied nodes", "copied observations", "verify nodes", "OK:", "rerun the same command"} {
			if strings.Contains(out, s) {
				t.Errorf("output has %q after a rejected value", s)
			}
		}
		wantEmptyPostgres(t, pg)
	}
}

// The first rejected value can sit deep in a table, several COPY calls in:
// the rows after it in that table are still checked, each exactly once.
func TestRejectedValueDeepInATable(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `UPDATE observations SET path_json = ? WHERE id = 151`, "mid\xff")
	mustExec(t, db, `UPDATE observations SET resolved_path = ? WHERE id = 190`, "end\x00")
	db.Close()

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
	wantFail(t, code, out, "the source holds 2 values in 2 columns that Postgres cannot store", "copied transmissions")
	wantOnce(t, out,
		`rejected: table observations, row id=151, column path_json: text is not valid UTF-8 at byte offset 3 (Postgres rejects it): "mid\xff"`,
		`rejected: table observations, row id=190, column resolved_path: text contains a NUL byte at byte offset 3 (Postgres rejects it): "end\x00"`)
	if !regexp.MustCompile(`checked observations\s+61 rows`).MatchString(out) {
		t.Errorf("observations should be reported as checked, all 61 rows of it:\n%s", out)
	}
	wantEmptyPostgres(t, pg)
}

// A rejected value in a column whose values are never printed (a channel
// secret) is listed with its size only.
func TestRejectedSecretColumnIsRedacted(t *testing.T) {
	_, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `UPDATE catalog_keys SET key_hex = ? WHERE kind = 'channel'`, catalogSecretA+"\x00")
	db.Close()

	const line = `table catalog_keys, row kind="channel", name="#saarland", column key_hex: text contains a NUL byte at byte offset 32 (Postgres rejects it): <redacted, 33 bytes>`
	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL)
	wantFail(t, code, out, "rejected: "+line)
	if strings.Contains(out, catalogSecretA) {
		t.Errorf("output contains the catalog_keys secret:\n%s", out)
	}
	code, out = run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL)
	wantOK(t, code, out)
	wantOnce(t, out, "repaired: "+line)
	if strings.Contains(out, catalogSecretA) {
		t.Errorf("output contains the catalog_keys secret:\n%s", out)
	}
}

// At most maxListedValues rows are listed per table and column; the rest are
// counted.
func TestRejectedValuesAreCappedPerColumn(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	const extra = 5
	db := openWriter(t, src)
	for i := 0; i < maxListedValues+extra; i++ {
		mustExec(t, db, `INSERT INTO dropped_packets (id, reason, node_name, dropped_at) VALUES (?, 'bad sig', ?, '2025-03-01 10:00:00')`,
			1000+i, fmt.Sprintf("n%d\xff", i))
	}
	mustExec(t, db, `UPDATE dropped_packets SET observer_name = ? WHERE id = 5`, "o\x00")
	db.Close()

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
	wantFail(t, code, out,
		fmt.Sprintf("rejected: dropped_packets.node_name: %d values, the first %d listed above", maxListedValues+extra, maxListedValues),
		"rejected: dropped_packets.observer_name: 1 value",
		fmt.Sprintf("the source holds %d values in 2 columns that Postgres cannot store", maxListedValues+extra+1))
	if n := strings.Count(out, "rejected: table dropped_packets, row id="); n != maxListedValues+1 {
		t.Errorf("%d rows listed, want %d (the cap for node_name plus one observer_name):\n%s", n, maxListedValues+1, out)
	}
	last, next := fmt.Sprintf("row id=%d, column node_name", 1000+maxListedValues-1), fmt.Sprintf("row id=%d,", 1000+maxListedValues)
	if !strings.Contains(out, last) || strings.Contains(out, next) {
		t.Errorf("the list should end at %q and not reach %q:\n%s", last, next, out)
	}
	wantEmptyPostgres(t, pg)

	// With -repair-text every one of them is repaired, listed under the same cap.
	code, out = run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
	wantOK(t, code, out)
	if s := fmt.Sprintf("repaired: dropped_packets.node_name: %d values, the first %d listed above", maxListedValues+extra, maxListedValues); !strings.Contains(out, s) {
		t.Errorf("output lacks %q", s)
	}
	if n := strings.Count(out, "repaired: table dropped_packets, row id="); n != maxListedValues+1 {
		t.Errorf("%d repaired rows listed, want %d", n, maxListedValues+1)
	}
	var n int
	if err := pg.QueryRow(`SELECT COUNT(*) FROM dropped_packets WHERE node_name LIKE 'n%' AND right(node_name, 1) = ?`, "\uFFFD").Scan(&n); err != nil || n != maxListedValues+extra {
		t.Errorf("%d repaired node names in Postgres (%v), want %d", n, err, maxListedValues+extra)
	}
}

// -repair-text stores each rejected text value with U+FFFD in place of every
// invalid byte and NUL byte. verify sees those rows as differences unless
// it is given the flag too; with it, source and copy match, in both
// directions and through a copy back to SQLite.
func TestRepairTextCopiesAndVerifies(t *testing.T) {
	pg, pgURL := pgTarget(t)
	dir := t.TempDir()
	src, back := filepath.Join(dir, "src.db"), filepath.Join(dir, "back.db")
	newSource(t, src, srcMigrations())
	seedBadText(t, src)

	code, out := run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
	wantOK(t, code, out)
	for _, l := range badTextLines {
		wantOnce(t, out, "repaired: "+l)
	}
	for _, l := range badTextTotals {
		wantOnce(t, out, "repaired: "+l)
	}
	for _, s := range []string{
		"verify dropped_packets", allMatch, "with 6 text values compared as repaired by -repair-text",
		"-repair-text stored 6 text values with U+FFFD in place of invalid UTF-8 and NUL bytes",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}
	if strings.Contains(out, "rejected:") || strings.Contains(out, "MISMATCH") {
		t.Errorf("a repaired copy reports rejected values or a mismatch:\n%s", out)
	}

	for _, c := range []struct{ query, want string }{
		{`SELECT node_name FROM dropped_packets WHERE id = 5`, "Caf\uFFFD"},
		{`SELECT observer_name FROM dropped_packets WHERE id = 900`, "ob\uFFFDserver"},
		{`SELECT node_name FROM dropped_packets WHERE id = 901`, "\uFFFD\uFFFD tail"}, // one U+FFFD for each of the two bytes
		{`SELECT name FROM nodes WHERE public_key = 'ff01'`, "a\uFFFDb\uFFFD\uFFFD"},
		{`SELECT path_json FROM observations WHERE id = 16`, "[\"A\uFFFD\uFFFD\"]"},
		{`SELECT path_json FROM observations WHERE id = 151`, "\uFFFD"},
		{`SELECT name FROM nodes WHERE public_key = 'Zz03'`, "日本"}, // valid text is untouched
	} {
		if got := pgText(t, pg, c.query); got != c.want {
			t.Errorf("%s = %q, want %q", c.query, got, c.want)
		}
	}

	// Without the flag verify reports the repaired rows as what they are,
	// differences, and says how to accept them.
	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", pgURL)
	wantFail(t, code, out, "verify dropped_packets", "MISMATCH", "3 of ",
		`first difference at id=5: column node_name is "Caf\xc3" on side a`,
		"(-repair-text accounts for 3 differing rows)", "(-repair-text accounts for 1 differing row)",
		"-repair-text accounts for 6 differing rows: pass -repair-text to verify")
	wantNoAllMatch(t, out)

	code, out = run(t, "verify", "-repair-text", "-a", "sqlite:"+src, "-b", pgURL)
	wantOK(t, code, out)
	for _, s := range []string{allMatch, "with 6 text values compared as repaired by -repair-text",
		"(3 text values on side a compared as repaired by -repair-text)",
		"(1 text value on side a compared as repaired by -repair-text)"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q", s)
		}
	}
	code, out = run(t, "verify", "-repair-text", "-a", pgURL, "-b", "sqlite:"+src)
	wantOK(t, code, out)
	if !strings.Contains(out, "(3 text values on side b compared as repaired by -repair-text)") {
		t.Errorf("reverse verify does not name side b:\n%s", out)
	}

	// Back to SQLite: the copy of the copy equals Postgres exactly, and the
	// original once the same repair is applied.
	code, out = run(t, "copy", "-from", pgURL, "-to", "sqlite:"+back, "-batch", "7")
	wantOK(t, code, out)
	code, out = run(t, "verify", "-a", pgURL, "-b", "sqlite:"+back)
	wantOK(t, code, out)
	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+back)
	wantFail(t, code, out, "MISMATCH", "pass -repair-text to verify")
	code, out = run(t, "verify", "-repair-text", "-a", "sqlite:"+src, "-b", "sqlite:"+back)
	wantOK(t, code, out)
}

// verify counts a differing row for -repair-text only when the repair
// explains all of it. A row that differs for another reason stays a
// mismatch, with the flag or without.
func TestVerifyRepairTextKeepsRealDifferences(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	seedBadText(t, src)
	code, out := run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL)
	wantOK(t, code, out)
	mustExec(t, pg, `UPDATE nodes SET name = 'changed' WHERE public_key = 'Zz03'`)
	mustExec(t, pg, `UPDATE dropped_packets SET node_name = 'Cafe' WHERE id = 5`) // not what the repair stores

	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", pgURL)
	wantFail(t, code, out, "3 of ",
		"(-repair-text accounts for 2 differing rows)", // dropped_packets: 900 and 901, not 5
		"(-repair-text accounts for 1 differing row)",  // nodes: ff01, not Zz03
		"-repair-text accounts for 5 differing rows: pass -repair-text to verify")

	code, out = run(t, "verify", "-repair-text", "-a", "sqlite:"+src, "-b", pgURL)
	wantFail(t, code, out, "2 of ",
		`first difference at id=5: column node_name is "Caf\ufffd" on side a, "Cafe" on side b`,
		`first difference at public_key="Zz03": column name is "日本" on side a, "changed" on side b`)
	if !regexp.MustCompile(`verify observations\s+ok rows a=61 b=61`).MatchString(out) {
		t.Errorf("observations differs only by the repair and should match under the flag:\n%s", out)
	}
	wantNoAllMatch(t, out)
}

// The bookkeeping tables are written row by row, not with COPY: the repair
// applies there too.
func TestRepairTextInBookkeepingTable(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `UPDATE _async_migrations SET error = ? WHERE name = 'legacy_v0'`, "boom\x00")
	db.Close()

	code, out := run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL)
	wantOK(t, code, out)
	wantOnce(t, out, `repaired: table _async_migrations, row name="legacy_v0", column error: text contains a NUL byte at byte offset 4 (Postgres rejects it): "boom\x00"`)
	if got := pgText(t, pg, `SELECT error FROM _async_migrations WHERE name = 'legacy_v0'`); got != "boom\uFFFD" {
		t.Errorf("error = %q, want the NUL repaired", got)
	}
	code, out = run(t, "verify", "-repair-text", "-a", "sqlite:"+src, "-b", pgURL)
	wantOK(t, code, out)
}

// A rejected value in a primary-key column is never repaired: the repair
// would change which row it is.
func TestRepairTextLeavesPrimaryKeys(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `UPDATE nodes SET public_key = ? WHERE public_key = 'Zz03'`, "Zz\xff")
	mustExec(t, db, `UPDATE nodes SET name = ? WHERE public_key = 'ff01'`, "a\x00b")
	db.Close()

	const pkLine = `rejected: table nodes, row public_key="Zz\xff", column public_key: text is not valid UTF-8 at byte offset 2 (Postgres rejects it): "Zz\xff"; a primary-key value is not repaired`
	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL)
	wantFail(t, code, out, pkLine, `rejected: table nodes, row public_key="ff01", column name`,
		"the source holds 2 values in 2 columns that Postgres cannot store",
		"-repair-text repairs 1 of them", "the other 1 must be corrected in the source")
	wantEmptyPostgres(t, pg)

	code, out = run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL)
	wantFail(t, code, out, pkLine,
		"the source holds 1 value in 1 column that Postgres cannot store",
		"-repair-text repairs only text with invalid UTF-8 or NUL bytes outside a primary key: correct the source")
	if strings.Contains(out, `rejected: table nodes, row public_key="ff01"`) {
		t.Errorf("a repairable value is listed as rejected with -repair-text:\n%s", out)
	}
	wantEmptyPostgres(t, pg)
}

// seedTypeFailures puts three values of the wrong type into two tables of a
// source made by newSource, and a NUL into a bookkeeping table.
func seedTypeFailures(t testing.TB, path string) {
	t.Helper()
	db := openWriter(t, path)
	mustExec(t, db, `UPDATE _async_migrations SET error = ? WHERE name = 'legacy_v0'`, "boom\x00")
	mustExec(t, db, `UPDATE observers SET packet_count = 'many' WHERE idx = 7`)
	mustExec(t, db, `UPDATE observations SET score = 'abc', snr = 'loud' WHERE id = 16`)
	db.Close()
}

// typeFailureLines are seedTypeFailures' report lines; scoreClass is the
// class of observations.score in the target (integer on SQLite, float on
// Postgres).
func typeFailureLines(scoreClass string) []string {
	return []string{
		`rejected: table observers, row idx=7, column packet_count: text "many" cannot be stored in an integer column`,
		`rejected: table observations, row id=16, column snr: text "loud" cannot be stored in a float column`,
		`rejected: table observations, row id=16, column score: text "abc" cannot be stored in ` + scoreClass + ` column`,
	}
}

// The same one-run list covers values of the wrong type, on a SQLite target
// too. SQLite stores any text, so the NUL is not among them.
func TestCopyListsEveryTypeFailure(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	seedTypeFailures(t, src)

	code, out := run(t, "copy", "-from", "sqlite:"+src, "-to", "sqlite:"+dst, "-batch", "7")
	wantFail(t, code, out, "the source holds 3 values in 3 columns that the target's column type cannot take (listed above). Correct the source and rerun",
		"was NOT created", "rm -f '"+dst+".partial'")
	wantOnce(t, out, typeFailureLines("an integer")...)
	if strings.Contains(out, "-repair-text") || strings.Contains(out, "_async_migrations, row") {
		t.Errorf("a SQLite target stores any text; nothing here is for -repair-text:\n%s", out)
	}
	// observers is where writing stopped, at its second row: both it and the
	// tables after it are checked to the end.
	for _, re := range []string{`checked observers\s+3 rows`, `checked observations\s+61 rows`} {
		if !regexp.MustCompile(re).MatchString(out) {
			t.Errorf("output lacks %s:\n%s", re, out)
		}
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("target path exists after a failed copy")
	}
}

// Into Postgres the list holds the values of the wrong type and the text
// Postgres rejects, here in a bookkeeping table, the first one copied.
// -repair-text takes care of the text only.
func TestCopyListsTypeFailuresWithRejectedText(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	seedTypeFailures(t, src)

	code, out := run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
	wantFail(t, code, out, "the source holds 3 values in 3 columns that Postgres cannot store (listed above). Nothing was copied.",
		"-repair-text repairs only text", "rerun the same command")
	wantOnce(t, out, typeFailureLines("a float")...)
	if strings.Contains(out, "repaired:") || strings.Contains(out, "_async_migrations, row") {
		t.Errorf("a copy that failed stored nothing, so it lists no repaired value:\n%s", out)
	}
	wantEmptyPostgres(t, pg)

	code, out = run(t, "copy", "-from", "sqlite:"+src, "-to", pgURL, "-batch", "7")
	wantFail(t, code, out, "the source holds 4 values in 4 columns that Postgres cannot store",
		`rejected: table _async_migrations, row name="legacy_v0", column error`,
		"-repair-text repairs 1 of them", "the other 3 must be corrected in the source")
	wantOnce(t, out, typeFailureLines("a float")...)
	wantEmptyPostgres(t, pg)
}

// A SQLite target stores text as it is: nothing is rejected or repaired,
// with or without the flag.
func TestRepairTextIsANoOpForSQLiteTarget(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.db"), filepath.Join(dir, "dst.db")
	newSource(t, src, srcMigrations())
	seedBadText(t, src)

	code, out := run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", "sqlite:"+dst)
	wantOK(t, code, out)
	if !strings.Contains(out, "-repair-text has no effect on a SQLite target") || strings.Contains(out, "repaired:") {
		t.Errorf("the flag should be reported as without effect:\n%s", out)
	}
	db := openWriter(t, dst)
	var hex string
	if err := db.QueryRow(`SELECT hex(node_name) FROM dropped_packets WHERE id = 5`).Scan(&hex); err != nil || hex != "436166C3" {
		t.Errorf("node_name bytes in the SQLite copy = %s (%v), want 436166C3", hex, err)
	}
	db.Close()
	code, out = run(t, "verify", "-a", "sqlite:"+src, "-b", "sqlite:"+dst)
	wantOK(t, code, out)
}

// copy-users shares the machinery: every rejected value in one run, secret
// columns never shown, and -repair-text on copy-users and verify-users.
func TestCopyUsersRejectedTextIsRedactedAndRepairable(t *testing.T) {
	pgURL := usersPGTarget(t)
	path, _ := seedUsers(t)
	raw, err := sql.Open("sqlite3", dbschemaWriterDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	var bob, pending int64
	if err := raw.QueryRow(`SELECT id FROM users WHERE email = 'bob@example.org'`).Scan(&bob); err != nil {
		t.Fatal(err)
	}
	if err := raw.QueryRow(`SELECT id FROM users WHERE email = 'pending@example.org'`).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	mustExec(t, raw, `UPDATE users SET display_name = ? WHERE id = ?`, "Bo\x00b", bob)
	mustExec(t, raw, `UPDATE users SET email = ? WHERE id = ?`, "pend\x00ing@example.org", pending)
	raw.Close()

	leaks := func(out string) {
		t.Helper()
		for _, s := range []string{"ing@example.org", `pend\x00`} {
			if strings.Contains(out, s) {
				t.Errorf("output shows the mail address (%q):\n%s", s, out)
			}
		}
	}
	nameLine := fmt.Sprintf(`table users, row id=%d, column display_name: text contains a NUL byte at byte offset 2 (Postgres rejects it): "Bo\x00b"`, bob)
	mailLine := fmt.Sprintf(`table users, row id=%d, column email: text contains a NUL byte at byte offset 4 (Postgres rejects it): <redacted, 20 bytes>`, pending)
	code, out := run(t, "copy-users", "-from", "sqlite:"+path, "-to", pgURL, "-batch", "2")
	wantFail(t, code, out, "rejected: "+nameLine, "rejected: "+mailLine,
		"rejected: users.display_name: 1 value", "rejected: users.email: 1 value",
		"the source holds 2 values in 2 columns that Postgres cannot store", "Nothing was copied", "-repair-text")
	leaks(out)

	code, out = run(t, "copy-users", "-repair-text", "-from", "sqlite:"+path, "-to", pgURL, "-batch", "2")
	wantOK(t, code, out)
	wantOnce(t, out, "repaired: "+nameLine, "repaired: "+mailLine)
	leaks(out)

	scoped, err := usersPGURL(pgURL)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := sql.Open(dbx.PostgresDriverName, scoped)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if got := pgText(t, pg, `SELECT display_name FROM users WHERE id = ?`, bob); got != "Bo\uFFFDb" {
		t.Errorf("display_name = %q", got)
	}
	if got := pgText(t, pg, `SELECT email FROM users WHERE id = ?`, pending); got != "pend\uFFFDing@example.org" {
		t.Errorf("email = %q", got)
	}

	code, out = run(t, "verify-users", "-a", "sqlite:"+path, "-b", pgURL)
	wantFail(t, code, out, "verify users", "MISMATCH", "pass -repair-text to verify")
	leaks(out)
	code, out = run(t, "verify-users", "-repair-text", "-a", "sqlite:"+path, "-b", pgURL)
	wantOK(t, code, out)
	leaks(out)
}

func TestRepairText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"Zürich 🚀 日本", "Zürich 🚀 日本"},
		{"ok\uFFFD", "ok\uFFFD"}, // U+FFFD itself is valid text
		{"Caf\xc3", "Caf\uFFFD"},
		{"\xf0\x9f\x98 cut emoji", "\uFFFD\uFFFD\uFFFD cut emoji"}, // one U+FFFD per byte, as the ingestor stores it
		{"\xff\xfe tail", "\uFFFD\uFFFD tail"},
		{"a\x00b", "a\uFFFDb"}, // a NUL is replaced, not dropped
		{"a\x00\x00b", "a\uFFFD\uFFFDb"},
		{"\xff\x00\xfe", "\uFFFD\uFFFD\uFFFD"},
	} {
		got := repairText(c.in)
		if got != c.want {
			t.Errorf("repairText(%q) = %q, want %q", c.in, got, c.want)
		}
		if pgRejectsText(got) {
			t.Errorf("repairText(%q) = %q, which Postgres still rejects", c.in, got)
		}
		if again := repairText(got); again != got {
			t.Errorf("repairText is not idempotent on %q: %q then %q", c.in, got, again)
		}
		if pgRejectsText(c.in) == (got == c.in) {
			t.Errorf("repairText(%q) = %q: it must change exactly the text Postgres rejects", c.in, got)
		}
	}
	// Values that differ in an invalid byte stay apart unless one byte is all
	// that differs.
	if repairText("a\xff") == repairText("a\xff\xfe") || repairText("a\xff") != repairText("a\xfe") {
		t.Error("one U+FFFD per invalid byte: values of different length must stay different")
	}
	// Text Postgres accepts is handed back without an allocation.
	clean := strings.Repeat("Zürich 🚀 ", 20)
	if n := testing.AllocsPerRun(100, func() { repairText(clean) }); n != 0 {
		t.Errorf("repairText allocates %v times on clean text", n)
	}
}

// Two source values that differ only in bytes the repair replaces are one
// value once repaired. Under a unique index the copy then fails with a
// duplicate key: the error says why, names the table and the constraint, and
// the repaired values are listed. Nothing is committed.
func TestRepairTextCollisionIsExplained(t *testing.T) {
	pg, pgURL := pgTarget(t)
	src := filepath.Join(t.TempDir(), "src.db")
	newSource(t, src, srcMigrations())
	db := openWriter(t, src)
	mustExec(t, db, `UPDATE transmissions SET hash = ? WHERE id = 1`, "dup\xff")
	mustExec(t, db, `UPDATE transmissions SET hash = ? WHERE id = 2`, "dup\xfe")
	mustExec(t, db, `UPDATE nodes SET name = ? WHERE public_key = 'ff01'`, "a\x00b") // repaired in another table
	db.Close()

	code, out := run(t, "copy", "-repair-text", "-from", "sqlite:"+src, "-to", pgURL)
	wantFail(t, code, out, "FAILED: COPY into transmissions", "(SQLSTATE 23505)",
		"-repair-text repaired 2 values in table transmissions (listed above), and a repaired value may now equal another row's: "+
			"values that differed only in invalid UTF-8 or NUL bytes are the same once repaired, which the unique constraint transmissions_hash_key refuses. "+
			"Correct such a row in the source",
		"rolled back")
	wantOnce(t, out,
		`repaired: table transmissions, row id=1, column hash: text is not valid UTF-8 at byte offset 3 (Postgres rejects it): "dup\xff"`,
		`repaired: table transmissions, row id=2, column hash: text is not valid UTF-8 at byte offset 3 (Postgres rejects it): "dup\xfe"`,
		"repaired: transmissions.hash: 2 values")
	if strings.Contains(out, "repaired: table nodes") {
		t.Errorf("the hint lists another table's repaired values:\n%s", out)
	}
	wantEmptyPostgres(t, pg)
}

// The hint is for a duplicate key in a table with repaired values, and for
// nothing else.
func TestRepairCollisionHintOnlyWhereItApplies(t *testing.T) {
	var buf bytes.Buffer
	j := &copyJob{lg: log.New(&buf, "", 0), repairText: true}
	tbl := &table{name: "t"}
	dup := &pgconn.PgError{Code: "23505", ConstraintName: "t_v_key", Message: "duplicate key"}
	j.repaired.add("other", "v", func() string { return "table other, row id=1, column v: x" })
	if got := j.repairCollision(tbl, dup); got != error(dup) || buf.Len() != 0 {
		t.Errorf("a table without repaired values got a hint: %v\n%s", got, buf.String())
	}
	j.repaired.add("t", "v", func() string { return "table t, row id=7, column v: y" })
	notUnique := &pgconn.PgError{Code: "23503", ConstraintName: "t_fk"}
	if got := j.repairCollision(tbl, notUnique); got != error(notUnique) || buf.Len() != 0 {
		t.Errorf("another error got the hint: %v", got)
	}
	got := j.repairCollision(tbl, fmt.Errorf("COPY into t: %w", dup))
	if !errors.Is(got, dup) || !strings.Contains(got.Error(), "repaired 1 value in table t") || !strings.Contains(got.Error(), "unique constraint t_v_key") {
		t.Errorf("hint = %v", got)
	}
	if out := buf.String(); !strings.Contains(out, "repaired: table t, row id=7") || strings.Contains(out, "other") {
		t.Errorf("the hint should list the repaired values of t only:\n%s", out)
	}
}

func TestTextFaultPreview(t *testing.T) {
	// A short value is shown whole.
	if got, want := describeTextFault("Caf\xc3", false), `text is not valid UTF-8 at byte offset 3 (Postgres rejects it): "Caf\xc3"`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// A long one is cut around the first bad byte, between characters: the
	// cut must not show a broken sequence of its own.
	long := strings.Repeat("é", 40) + "\xff" + strings.Repeat("ü", 40)
	if got, want := quoteAround(long, 80), `"…`+strings.Repeat("é", 10)+`\xff`+strings.Repeat("ü", 19)+`…"`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got, want := preview("a"+strings.Repeat("é", 40)), `"a`+strings.Repeat("é", 29)+`…"`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// Bytes that are no character at all are still shown, and a U+FFFD the
	// value really holds is spelled out, so that it is not taken for a byte
	// the terminal could not decode.
	if got, want := preview(strings.Repeat("\x80", 100)), `"`+strings.Repeat(`\x80`, 57)+`…"`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got, want := preview("Caf\uFFFD \\ufffd"), `"Caf\ufffd \\ufffd"`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// A secret column shows the size only.
	if got, want := describeTextFault("pend\x00ing@example.org", true), `text contains a NUL byte at byte offset 4 (Postgres rejects it): <redacted, 20 bytes>`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// Every refused value of a row is recorded, not only the first.
func TestNormalizeRowRecordsEveryRefusedValue(t *testing.T) {
	tbl := &table{name: "t", pk: []int{0, 1}, cols: []column{
		{name: "id", class: clsInt}, {name: "k", class: clsText}, {name: "a", class: clsText}, {name: "n", class: clsInt}}}
	newJob := func(repair bool) (*copyJob, *bytes.Buffer) {
		var buf bytes.Buffer
		return &copyJob{lg: log.New(&buf, "", 0), repairText: repair}, &buf
	}
	bad := []any{int64(1), "k\xff", "a\x00", "x"}
	dst := make([]any, len(tbl.cols))

	j, _ := newJob(false)
	if j.normalizeRow(tbl, bad, dst, true) {
		t.Error("a row with refused values was reported writable")
	}
	if j.rejected.total != 3 || j.repairableRejects != 1 || len(j.rejected.cols) != 3 {
		t.Errorf("Postgres target: %d rejected in %d columns, %d repairable; want 3, 3, 1", j.rejected.total, len(j.rejected.cols), j.repairableRejects)
	}

	j, _ = newJob(false)
	if j.normalizeRow(tbl, bad, dst, false) || j.rejected.total != 1 || j.rejected.cols[0].column != "n" {
		t.Errorf("SQLite target: want only the text in the integer column refused, got %d", j.rejected.total)
	}

	// -repair-text repairs the text outside the key and nothing else.
	j, _ = newJob(true)
	if j.normalizeRow(tbl, bad, dst, true) || j.rejected.total != 2 || j.repaired.total != 1 {
		t.Errorf("-repair-text: %d rejected, %d repaired; want 2, 1", j.rejected.total, j.repaired.total)
	}
	j, _ = newJob(true)
	if !j.normalizeRow(tbl, []any{int64(1), "k", "a\x00", int64(5)}, dst, true) || dst[2] != "a\uFFFD" || j.repaired.total != 1 || j.checkOnly() {
		t.Errorf("-repair-text: row not repaired: dst=%q, %d repaired, %d rejected", dst, j.repaired.total, j.rejected.total)
	}

	j, buf := newJob(false)
	if j.normalizeRow(tbl, []any{nil, "k", "a", int64(5)}, dst, false) {
		t.Error("a NULL primary key was accepted")
	}
	j.rejected.log(j.lg, "rejected", "")
	if want := `rejected: table t, row id=NULL, k="k", column id: NULL in a primary-key column`; !strings.Contains(buf.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, buf.String())
	}
}
