package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// maxListedValues caps the rows a report lists per table and column. The
// rest are only counted, so a source with a million bad rows does not flood
// the terminal.
const maxListedValues = 20

// repairTextHelp is the -repair-text help text of copy and copy-users.
const repairTextHelp = "store text Postgres rejects (invalid UTF-8, NUL bytes) with U+FFFD in place of each invalid byte and each NUL byte, instead of failing the copy. A primary-key value is never changed, and neither is the source"

// repairTextVerifyHelp is the -repair-text help text of verify and verify-users.
const repairTextVerifyHelp = "compare text as copy -repair-text stores it (each invalid byte and each NUL byte as U+FFFD, on both sides): for a copy made with that flag"

// pgRejectsText reports whether Postgres refuses s as text: it stores only
// valid UTF-8 without NUL bytes.
func pgRejectsText(s string) bool {
	return !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0
}

// repairText is what -repair-text stores, and what verify -repair-text
// compares, for text Postgres rejects: every byte that is not part of a valid
// UTF-8 sequence and every NUL byte becomes one U+FFFD (the Unicode
// replacement character). Text Postgres accepts comes back as it is, without
// an allocation, so a second application changes nothing. copy and verify
// must agree byte for byte: both call this one function.
//
// One U+FFFD per invalid byte is what the ingestor stores for such text
// (cmd/ingestor, dbText), except an advert name it cut inside a character,
// whose cut bytes it now drops: such a copied name keeps them as U+FFFD
// until the node's next advert. The ingestor drops a NUL where this keeps a U+FFFD:
// a row that already exists is copied with a visible mark of what was
// replaced, and fewer distinct values become equal under a unique index.
func repairText(s string) string {
	if !pgRejectsText(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 2*utf8.UTFMax)
	for _, r := range s { // an invalid byte ranges as U+FFFD
		if r == 0 {
			r = utf8.RuneError
		}
		b.WriteRune(r)
	}
	return b.String()
}

// repairable reports whether -repair-text may change column i of t: text
// outside the primary key. A key says which row it is and orders verify's
// comparison, so it is never rewritten.
func (t *table) repairable(i int) bool {
	return t.cols[i].class == clsText && !containsInt(t.pk, i)
}

// invalidUTF8At returns the offset of the first byte of s that is not part
// of a valid UTF-8 sequence, or -1.
func invalidUTF8At(s string) int {
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			return i
		}
		i += size
	}
	return -1
}

// describeTextFault says what Postgres rejects in s and where, and shows s
// around the first such byte (its size only when redact).
func describeTextFault(s string, redact bool) string {
	bad, nul := invalidUTF8At(s), strings.IndexByte(s, 0)
	var what string
	first := bad
	switch {
	case bad >= 0 && nul >= 0:
		what = fmt.Sprintf("is not valid UTF-8 at byte offset %d and contains a NUL byte at byte offset %d", bad, nul)
		first = min(bad, nul)
	case bad >= 0:
		what = fmt.Sprintf("is not valid UTF-8 at byte offset %d", bad)
	default:
		what = fmt.Sprintf("contains a NUL byte at byte offset %d", nul)
		first = nul
	}
	shown := redactedValue(s)
	if !redact {
		shown = quoteAround(s, first)
	}
	return "text " + what + " (Postgres rejects it): " + shown
}

// previewBytes is how much of a text value a report line quotes.
const previewBytes = 60

// quoteAround quotes at most previewBytes of s as a Go string literal: from
// the start, or around byte offset off when that lies further in. Each side
// that was cut gets an ellipsis. It cuts between characters, so the preview
// never shows a broken sequence the value does not have.
func quoteAround(s string, off int) string {
	start, end := 0, len(s)
	if lead := previewBytes / 3; off > lead {
		start = off - lead
		for start < off && !utf8.RuneStart(s[start]) {
			start++
		}
	}
	if end-start > previewBytes {
		end = start + previewBytes
		// A character is at most UTFMax bytes: further back than that the
		// bytes are not one, and cutting among them breaks nothing.
		for n := 1; n < utf8.UTFMax && end > off+1 && !utf8.RuneStart(s[end]); n++ {
			end--
		}
	}
	out := s[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(s) {
		out += "…"
	}
	// Quote prints U+FFFD as the character it is, which a terminal shows like
	// a byte it could not decode. Invalid bytes are \x escapes by now, so
	// every U+FFFD left is a real one: spell it out.
	return strings.ReplaceAll(strconv.Quote(out), "\uFFFD", `\ufffd`)
}

// valueReport counts values per table and column, in the order first seen,
// and keeps the first maxListedValues of each column as rendered lines.
type valueReport struct {
	cols  []*columnValues
	byCol map[[2]string]*columnValues
	total int64
}

type columnValues struct {
	table, column string
	n             int64
	listed        []string
}

// add counts one value. line renders it, and is called only while the
// column's list has room.
func (r *valueReport) add(table, column string, line func() string) {
	k := [2]string{table, column}
	c := r.byCol[k]
	if c == nil {
		if r.byCol == nil {
			r.byCol = map[[2]string]*columnValues{}
		}
		c = &columnValues{table: table, column: column}
		r.byCol[k] = c
		r.cols = append(r.cols, c)
	}
	c.n++
	r.total++
	if len(c.listed) < maxListedValues {
		c.listed = append(c.listed, line())
	}
}

// inTable returns how many values of table the report holds.
func (r *valueReport) inTable(table string) (n int64) {
	for _, c := range r.cols {
		if c.table == table {
			n += c.n
		}
	}
	return n
}

// log prints, column by column, the listed values and then the column's
// total, every line led by tag. only, when not empty, limits it to one table.
func (r *valueReport) log(lg *log.Logger, tag, only string) {
	for _, c := range r.cols {
		if only != "" && c.table != only {
			continue
		}
		for _, l := range c.listed {
			lg.Printf("%s: %s", tag, l)
		}
		total := fmt.Sprintf("%s: %s.%s: %s", tag, c.table, c.column, plural(c.n, "value"))
		if c.n > int64(len(c.listed)) {
			total += fmt.Sprintf(", the first %d listed above", len(c.listed))
		}
		lg.Print(total)
	}
}

// plural renders a count with its noun: "1 value", "2 values".
func plural(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.FormatInt(n, 10) + " " + noun + "s"
}

// errRejected stops a COPY whose source holds a value the target cannot
// store. pgx sends its text to the server with CopyFail, so it names no row.
var errRejected = errors.New("the source holds a value the target cannot store; corescope-migrate lists it")

// checkOnly reports whether the target has refused a value. From then on
// nothing more is written: the remaining rows are only checked, so that one
// run lists every such value.
func (j *copyJob) checkOnly() bool { return j.rejected.total > 0 }

// normalizeRow normalises raw (in t.cols order) into dst and reports whether
// the row can be written. A value the target cannot store does not stop it:
// refuse records the value and the rest of the row is still checked.
// pgTarget: see normalize.
func (j *copyJob) normalizeRow(t *table, raw, dst []any, pgTarget bool) bool {
	ok := true
	for i, c := range t.cols {
		v, err := normalize(c.class, raw[i], pgTarget)
		if err == nil && v == nil && containsInt(t.pk, i) {
			err = &valueError{why: "NULL in a primary-key column"}
		}
		if err != nil {
			var repaired bool
			if v, repaired = j.refuse(t, raw, i, err); !repaired {
				ok = false
				continue
			}
		}
		dst[i] = v
	}
	return ok
}

// refuse handles the value in column i of row raw that normalize refused
// with err. With -repair-text, text only Postgres refuses is listed in
// j.repaired and returned repaired. Anything else is listed in j.rejected,
// which fails the copy, and refuse reports false.
func (j *copyJob) refuse(t *table, raw []any, i int, err error) (any, bool) {
	var ve *valueError
	if !errors.As(err, &ve) {
		ve = &valueError{why: err.Error()}
	}
	line := func() string {
		s := fmt.Sprintf("table %s, row %s, column %s: %s", t.name, describePK(t, raw, j.users), t.cols[i].name, ve.describe(t.secret(i, j.users)))
		if ve.text && !t.repairable(i) {
			s += "; a primary-key value is not repaired"
		}
		return s
	}
	repairable := ve.text && t.repairable(i)
	if repairable && j.repairText {
		j.repaired.add(t.name, t.cols[i].name, line)
		return repairText(ve.v.(string)), true
	}
	if !j.checkOnly() {
		j.lg.Printf("%s holds a value the target cannot store. Nothing more is written: the remaining rows and tables are only checked, so that this run lists every such value", t.name)
	}
	if repairable {
		j.repairableRejects++
	}
	j.rejected.add(t.name, t.cols[i].name, line)
	return nil, false
}

// rejectedErr is how a copy ends when the target cannot store some of the
// source's values: it prints the list and returns the failure summing it up.
// It returns nil when there is none.
func (j *copyJob) rejectedErr(target backend) error {
	n := j.rejected.total
	if n == 0 {
		return nil
	}
	j.rejected.log(j.lg, "rejected", "")
	// SQLite itself would store them; the copy keeps every column to its type.
	why := "the target's column type cannot take (listed above)."
	if target == postgresBackend {
		why = "Postgres cannot store (listed above). Nothing was copied."
	}
	msg := fmt.Sprintf("the source holds %s in %s that %s", plural(n, "value"), plural(int64(len(j.rejected.cols)), "column"), why)
	switch {
	case j.repairableRejects == n:
		msg += " Pass -repair-text to copy with U+FFFD in place of the invalid UTF-8 and NUL bytes, or correct the source"
	case j.repairableRejects > 0:
		msg += fmt.Sprintf(" -repair-text repairs %d of them (text with invalid UTF-8 or NUL bytes outside a primary key); the other %d must be corrected in the source",
			j.repairableRejects, n-j.repairableRejects)
	case j.repairText:
		msg += " -repair-text repairs only text with invalid UTF-8 or NUL bytes outside a primary key: correct the source"
	default:
		msg += " Correct the source and rerun"
	}
	return errors.New(msg)
}

// uniqueViolation is the SQLSTATE of a duplicate key.
const uniqueViolation = "23505"

// repairCollision explains a duplicate key in a table -repair-text repaired
// values in: a value that differed from another only in the bytes the repair
// replaces is the same value once repaired. It lists the table's repaired
// values and names the constraint in the error. Any other error, and a
// duplicate key in a table without repaired values, comes back unchanged.
func (j *copyJob) repairCollision(t *table, err error) error {
	var pgErr *pgconn.PgError
	n := j.repaired.inTable(t.name)
	if n == 0 || !errors.As(err, &pgErr) || pgErr.Code != uniqueViolation {
		return err
	}
	j.repaired.log(j.lg, "repaired", t.name)
	return fmt.Errorf("%w. -repair-text repaired %s in table %s (listed above), and a repaired value may now equal another row's: "+
		"values that differed only in invalid UTF-8 or NUL bytes are the same once repaired, which the unique constraint %s refuses. "+
		"Correct such a row in the source", err, plural(n, "value"), t.name, pgErr.ConstraintName)
}

// checkTable reads t without writing anything, recording every value the
// target cannot store.
func (j *copyJob) checkTable(ctx context.Context, t *table, pgTarget bool) error {
	s, err := openStream(ctx, j.src.q, j.src.kind, t, t.colNames(), j.absentCols[t.name], bookkeepingTables[t.name] || j.src.kind == sqliteBackend)
	if err != nil {
		return err
	}
	defer s.close()
	return j.checkRows(t, s, make([]any, len(t.cols)), pgTarget, newProgress(j.lg, t.name))
}

// checkRows is checkTable from where s stands: what a writer runs for the
// rows after the first one refused.
func (j *copyJob) checkRows(t *table, s *rowStream, row []any, pgTarget bool, p *progress) error {
	for {
		ok, err := s.next()
		if err != nil {
			return fmt.Errorf("read source %s: %w", t.name, err)
		}
		if !ok {
			break
		}
		if !unfinishedAsync(t, s.vals) { // never copied, so never refused
			j.normalizeRow(t, s.vals, row, pgTarget)
		}
		p.add(1)
	}
	p.checked()
	return nil
}

// copyTables runs write for each table of the plan the source has, in
// order. Once the target has refused a value the rest is only checked, and
// the copy fails with the whole list.
func (j *copyJob) copyTables(ctx context.Context, plan []*table, target backend, write func(*table) error) error {
	for _, t := range plan {
		if j.absent[t.name] {
			continue
		}
		var err error
		if j.checkOnly() {
			err = j.checkTable(ctx, t, target == postgresBackend)
		} else {
			err = write(t)
		}
		if err != nil {
			if j.checkOnly() {
				j.rejected.log(j.lg, "rejected", "")
				j.lg.Printf("the check stopped early (error below): the source may hold more such values than listed above")
			}
			return err
		}
	}
	return j.rejectedErr(target)
}
