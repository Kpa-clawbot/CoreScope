package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"hash"
	"log"
	"sort"
	"strings"

	"github.com/meshcore-analyzer/dbx"
)

// side is one database being compared: a query surface (normally a snapshot
// transaction), its backend and its schema.
type side struct {
	q      queryer
	kind   backend
	schema *schema
	// redact hides secret columns' values in difference reports (the users
	// store, whose rows hold password hashes, tokens and email addresses).
	redact bool
}

type tableResult struct {
	name         string
	rowsA, rowsB int64
	digestA      string
	digestB      string
	extraB       int64 // seeded bookkeeping rows only b has (tolerated)
	unfinishedA  int64 // unfinished _async_migrations rows on a, never copied (tolerated)
	firstDiff    string
	ok           bool
	nullOnA      []string // columns only b has, read as NULL on a
}

// oneSided is a table (column empty) or a column that side a has and b's
// schema does not: copy does not carry it over and compareTables never reads
// it. n is the table's rows, or the column's non-NULL values.
type oneSided struct {
	table, column string
	n             int64
}

func (o oneSided) String() string {
	if o.column == "" {
		return fmt.Sprintf("table %s (%d rows)", o.table, o.n)
	}
	return fmt.Sprintf("column %s.%s (%d non-NULL values)", o.table, o.column, o.n)
}

// onlyOnA lists the tables and columns a has that the schema b lacks, less
// the tables skipped on purpose, in table order.
func onlyOnA(ctx context.Context, a side, b *schema) ([]oneSided, error) {
	var out []oneSided
	for _, name := range a.schema.sortedNames() {
		if skipReason(name) != "" {
			continue
		}
		bt := b.tables[name]
		if bt == nil {
			o := oneSided{table: name}
			if err := a.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+dbx.QuoteIdent(name)).Scan(&o.n); err != nil {
				return nil, fmt.Errorf("count %s: %w", name, err)
			}
			out = append(out, o)
			continue
		}
		for _, c := range a.schema.tables[name].cols {
			if bt.colIndex(c.name) >= 0 {
				continue
			}
			o := oneSided{table: name, column: c.name}
			if err := a.q.QueryRowContext(ctx, `SELECT COUNT(`+dbx.QuoteIdent(c.name)+`) FROM `+dbx.QuoteIdent(name)).Scan(&o.n); err != nil {
				return nil, fmt.Errorf("count %s.%s: %w", name, c.name, err)
			}
			out = append(out, o)
		}
	}
	return out, nil
}

// holdingData returns the items that hold rows or values.
func holdingData(items []oneSided) []oneSided {
	var out []oneSided
	for _, o := range items {
		if o.n > 0 {
			out = append(out, o)
		}
	}
	return out
}

func joinOneSided(items []oneSided) string {
	parts := make([]string, len(items))
	for i, o := range items {
		parts[i] = o.String()
	}
	return strings.Join(parts, ", ")
}

// compareTables compares every table in b's schema (less skipTables) against
// a. b is the reference schema: in copy it is the target. Columns are b's;
// a must have every one. Each side is streamed in primary-key order and
// merge-joined, so a missing, extra or differing row is located exactly, and
// each side's rows feed an ordered SHA-256 digest of their canonical
// encoding.
func compareTables(ctx context.Context, a, b side) ([]tableResult, error) {
	var out []tableResult
	for _, name := range b.schema.sortedNames() {
		if _, skip := skipTables[name]; skip {
			continue
		}
		bt := b.schema.tables[name]
		res := tableResult{name: name}
		at := a.schema.tables[name]
		if at == nil && bookkeepingTables[name] {
			// A source prepared by `-db` has no _async_migrations; copy
			// (with -allow-pending-migrations) leaves the target's own rows.
			if err := b.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+dbx.QuoteIdent(name)).Scan(&res.rowsB); err != nil {
				return nil, fmt.Errorf("side b: count %s: %w", name, err)
			}
			res.extraB = res.rowsB
			res.ok = true
			res.firstDiff = "table is missing on side a; tolerated for bookkeeping"
			out = append(out, res)
			continue
		}
		if at == nil {
			// A table that does not exist holds no rows: equal exactly when
			// b's table is empty (copy -allow-pending-migrations leaves it so).
			if err := b.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+dbx.QuoteIdent(name)).Scan(&res.rowsB); err != nil {
				return nil, fmt.Errorf("side b: count %s: %w", name, err)
			}
			res.ok = res.rowsB == 0
			res.firstDiff = "table is missing on side a"
			if res.ok {
				res.firstDiff += "; b's table is empty, so they agree"
			}
			out = append(out, res)
			continue
		}
		if len(bt.pk) == 0 {
			return nil, fmt.Errorf("table %s has no primary key; cannot compare it in order", name)
		}
		// A column a lacks is read as NULL there: equal only where b holds
		// NULL too. Primary-key columns must exist to order the rows.
		absent := map[string]bool{}
		for i, c := range bt.cols {
			if at.colIndex(c.name) >= 0 {
				continue
			}
			if containsInt(bt.pk, i) {
				res.firstDiff = "primary-key column missing on side a: " + c.name
				break
			}
			absent[c.name] = true
			res.nullOnA = append(res.nullOnA, c.name)
		}
		if res.firstDiff != "" {
			out = append(out, res)
			continue
		}
		if err := compareTable(ctx, a, b, bt, absent, &res); err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

// normRow normalises a raw row into dst for comparison. A value that cannot
// be normalised is kept raw, so it still compares (unequal to anything but
// itself) instead of aborting the comparison.
func normRow(t *table, raw, dst []any) {
	for i, c := range t.cols {
		v, err := normalize(c.class, raw[i], false)
		if err != nil {
			v = raw[i]
		}
		dst[i] = v
	}
}

func compareTable(ctx context.Context, a, b side, t *table, absentOnA map[string]bool, res *tableResult) error {
	cols := t.colNames()
	sa, err := openStream(ctx, a.q, a.kind, t, cols, absentOnA, true)
	if err != nil {
		return fmt.Errorf("side a: %w", err)
	}
	defer sa.close()
	sb, err := openStream(ctx, b.q, b.kind, t, cols, nil, true)
	if err != nil {
		return fmt.Errorf("side b: %w", err)
	}
	defer sb.close()

	ha, hb := sha256.New(), sha256.New()
	na, nb := make([]any, len(cols)), make([]any, len(cols))
	var buf []byte
	hashRow := func(h hash.Hash, row []any) []byte {
		buf = buf[:0]
		for _, v := range row {
			buf = appendValue(buf, v)
		}
		h.Write(buf)
		return buf
	}
	note := func(s string) {
		if res.firstDiff == "" {
			res.firstDiff = s
		}
	}

	advance := func(s *rowStream, dst []any, label string) (bool, error) {
		ok, err := s.next()
		if err != nil {
			return false, fmt.Errorf("side %s: read %s: %w", label, t.name, err)
		}
		if ok {
			normRow(t, s.vals, dst)
		}
		return ok, nil
	}
	okA, err := advance(sa, na, "a")
	if err != nil {
		return err
	}
	okB, err := advance(sb, nb, "b")
	if err != nil {
		return err
	}
	show := func(idx int, v any) string {
		if ((a.redact || b.redact) && secretColumn(cols[idx])) || analyzerSecretColumns[t.name][cols[idx]] {
			return redactedValue(v)
		}
		return formatValue(v)
	}
	describe := func(row []any) string {
		parts := make([]string, len(t.pk))
		for i, idx := range t.pk {
			parts[i] = t.cols[idx].name + "=" + show(idx, row[idx])
		}
		return strings.Join(parts, ", ")
	}
	diffs := 0
	for okA || okB {
		c := 0
		switch {
		case !okA:
			c = 1
		case !okB:
			c = -1
		default:
			for _, idx := range t.pk {
				if c = compareValues(na[idx], nb[idx]); c != 0 {
					break
				}
			}
		}
		switch {
		case c < 0: // row only in a
			res.rowsA++
			hashRow(ha, na)
			if unfinishedAsync(t, na) {
				res.unfinishedA++
			} else {
				diffs++
				note(fmt.Sprintf("first difference at %s: row exists on side a only", describe(na)))
			}
			if okA, err = advance(sa, na, "a"); err != nil {
				return err
			}
		case c > 0: // row only in b
			res.rowsB++
			hashRow(hb, nb)
			if bookkeepingTables[t.name] {
				res.extraB++
			} else {
				diffs++
				note(fmt.Sprintf("first difference at %s: row exists on side b only", describe(nb)))
			}
			if okB, err = advance(sb, nb, "b"); err != nil {
				return err
			}
		default:
			res.rowsA++
			res.rowsB++
			ea := string(hashRow(ha, na))
			eb := hashRow(hb, nb)
			if ea != string(eb) && unfinishedAsync(t, na) {
				res.unfinishedA++
			} else if ea != string(eb) {
				diffs++
				for i := range cols {
					if string(appendValue(nil, na[i])) != string(appendValue(nil, nb[i])) {
						note(fmt.Sprintf("first difference at %s: column %s is %s on side a, %s on side b",
							describe(na), cols[i], show(i, na[i]), show(i, nb[i])))
						break
					}
				}
			}
			if okA, err = advance(sa, na, "a"); err != nil {
				return err
			}
			if okB, err = advance(sb, nb, "b"); err != nil {
				return err
			}
		}
	}
	res.digestA = hex.EncodeToString(ha.Sum(nil))
	res.digestB = hex.EncodeToString(hb.Sum(nil))
	res.ok = diffs == 0
	return nil
}

// secretColumn reports whether a users-store column holds a credential, a
// token or its hash, or an email address: never printed by verify-users.
func secretColumn(name string) bool {
	for _, w := range []string{"token", "hash", "secret", "password", "email", "challenge", "_enc", "key", "detail",
		"credential", "seed"} {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// analyzerSecretColumns are the analyzer-database columns verify never
// prints, whichever store it compares: catalog_keys.key_hex holds channel
// secrets (a private channel's key when includeExplicitSecrets promoted one).
var analyzerSecretColumns = map[string]map[string]bool{
	"catalog_keys": {"key_hex": true},
}

// redactedValue stands in for a secret value: its size only.
func redactedValue(v any) string {
	n := 0
	switch x := v.(type) {
	case nil:
	case string:
		n = len(x)
	case []byte:
		n = len(x)
	default:
		n = len(fmt.Sprint(x))
	}
	if n == 0 {
		return "<redacted>"
	}
	return fmt.Sprintf("<redacted, %d bytes>", n)
}

// reportResults logs one line per table and per item only side a has, and
// returns an error if a table differs or, unless allowOnlyA (copy with
// -allow-dropped-data), such an item holds data. It never reports that all
// tables match while a holds data b lacks.
func reportResults(lg *log.Logger, results []tableResult, onlyA []oneSided, allowOnlyA bool) error {
	sort.Slice(results, func(i, j int) bool { return results[i].name < results[j].name })
	bad := 0
	for _, r := range results {
		mark := "ok"
		if !r.ok {
			mark = "MISMATCH"
			bad++
		}
		line := fmt.Sprintf("verify %-28s %s rows a=%d b=%d", r.name, mark, r.rowsA, r.rowsB)
		if r.digestA != "" {
			if r.digestA == r.digestB {
				line += " digest " + r.digestA[:16]
			} else {
				line += fmt.Sprintf(" digest a=%s b=%s", r.digestA[:16], r.digestB[:16])
			}
		}
		if r.extraB > 0 {
			line += fmt.Sprintf(" (b also holds %d schema-seeded bookkeeping row(s) a lacks; tolerated)", r.extraB)
		}
		if r.unfinishedA > 0 {
			line += fmt.Sprintf(" (a has %d unfinished async migration row(s) that copy does not carry over; tolerated)", r.unfinishedA)
		}
		if r.firstDiff != "" {
			line += " — " + r.firstDiff
		}
		lg.Print(line)
		if len(r.nullOnA) > 0 {
			lg.Printf("verify %s: side a has no column %s; compared as NULL", r.name, strings.Join(r.nullOnA, ", "))
		}
	}
	for _, o := range onlyA {
		lg.Printf("verify: %s exists on side a only; it is not compared", o)
	}
	held := joinOneSided(holdingData(onlyA))
	switch {
	case bad > 0 && held != "" && !allowOnlyA:
		return fmt.Errorf("verify: %d of %d tables differ, and side a holds data side b has no counterpart for: %s", bad, len(results), held)
	case bad > 0:
		return fmt.Errorf("verify: %d of %d tables differ", bad, len(results))
	case held != "" && !allowOnlyA:
		return fmt.Errorf("verify: the %d tables side b has match, but side a holds data side b has no counterpart for: %s", len(results), held)
	case held != "":
		lg.Printf("verify: the %d tables side b has match; NOT on side b (-allow-dropped-data): %s", len(results), held)
	default:
		lg.Printf("verify: all %d tables match", len(results))
	}
	return nil
}

// runVerify implements `corescope-migrate verify -a <db> -b <db>`.
func runVerify(ctx context.Context, args []string, lg *log.Logger, sw *scrubWriter) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(lg.Writer())
	aArg := fs.String("a", "", "first database (sqlite:<path> or postgres://user@host/db)")
	bArg := fs.String("b", "", "second database; its schema is the reference (normally the copy)")
	fs.Usage = usageFor(fs, "verify -a <db> -b <db>",
		"corescope-migrate verify -a sqlite:/var/lib/corescope/meshcore.db -b postgres://corescope@db.example/corescope")
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if *aArg == "" || *bArg == "" {
		fs.Usage()
		return errUsage
	}
	a, err := parseDBRef(*aArg)
	if err != nil {
		return fmt.Errorf("-a: %w", err)
	}
	b, err := parseDBRef(*bArg)
	if err != nil {
		return fmt.Errorf("-b: %w", err)
	}
	sw.add(a, b)

	sa, closeA, err := openSnapshot(ctx, a)
	if err != nil {
		return err
	}
	defer closeA()
	sb, closeB, err := openSnapshot(ctx, b)
	if err != nil {
		return err
	}
	defer closeB()
	lg.Printf("verifying %s (a) against %s (b)", a.display, b.display)
	results, err := compareTables(ctx, sa, sb)
	if err != nil {
		return err
	}
	onlyA, err := onlyOnA(ctx, sa, sb.schema)
	if err != nil {
		return fmt.Errorf("side a: %w", err)
	}
	return reportResults(lg, results, onlyA, false)
}

var errUsage = errors.New("usage")
