package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/meshcore-analyzer/dbx"
)

// normalize converts one value read from either driver into cls. Results are
// only ever nil, int64, float64, string or []byte. Every conversion is
// lossless; anything else is a *valueError the caller reports with its
// location.
//
// pgTarget says the value is bound for Postgres, whose types are strict:
// text must be valid UTF-8 without NUL bytes, and an integer column cannot
// hold a fraction. Otherwise (a SQLite target, or verify) SQLite's affinity
// rules apply: TEXT stores any bytes, and an INTEGER column keeps a
// non-integral REAL as REAL (the ingestor writes 0.75 into
// observations.score, declared INTEGER).
func normalize(cls colClass, v any, pgTarget bool) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case int:
		v = int64(x)
	case int32:
		v = int64(x)
	case int16:
		v = int64(x)
	case float32:
		v = float64(x)
	}
	switch cls {
	case clsInt:
		switch x := v.(type) {
		case int64:
			return x, nil
		case float64:
			// An integral, in-range real (3.0 from a Postgres DOUBLE
			// PRECISION column) becomes the integer SQLite's INTEGER
			// affinity would have stored.
			if x == math.Trunc(x) && x >= -(1<<63) && x < (1<<63) {
				return int64(x), nil
			}
			if !pgTarget {
				return x, nil
			}
			// Postgres keeps no fraction in an integer column: refused below.
		}
	case clsFloat:
		switch x := v.(type) {
		case float64:
			return x, nil
		case int64:
			if f := float64(x); f >= -(1<<63) && f < (1<<63) && int64(f) == x {
				return f, nil
			}
			return nil, &valueError{v: x, why: "has no exact float representation"}
		}
	case clsText:
		switch x := v.(type) {
		case string:
			if pgTarget && pgRejectsText(x) {
				return nil, &valueError{v: x, text: true}
			}
			return x, nil
		case int64:
			return strconv.FormatInt(x, 10), nil
		case float64:
			return strconv.FormatFloat(x, 'g', -1, 64), nil
		}
	case clsBlob:
		if b, ok := v.([]byte); ok {
			return b, nil
		}
	}
	article := "a"
	if cls == clsInt {
		article = "an"
	}
	return nil, &valueError{v: v, why: fmt.Sprintf("cannot be stored in %s %s column", article, cls)}
}

// valueError is why normalize, or the row check around it, refused a value.
type valueError struct {
	v    any    // the refused value; nil when why says it all
	why  string // what is wrong with v
	text bool   // v is text only Postgres refuses (invalid UTF-8, NUL bytes): what -repair-text repairs
}

func (e *valueError) Error() string { return e.describe(false) }

// describe renders the refusal. redact shows the size of a text value
// instead of its content, for a column whose values are never printed.
func (e *valueError) describe(redact bool) string {
	switch {
	case e.v == nil:
		return e.why
	case e.text:
		return describeTextFault(e.v.(string), redact)
	}
	return describe(e.v, redact) + " " + e.why
}

// describe names a refused value by kind and content: `text "abc"`,
// `integer 5`. redact shows the size of the content instead.
func describe(v any, redact bool) string {
	var kind, shown string
	switch x := v.(type) {
	case string:
		kind, shown = "text", preview(x)
	case int64:
		kind, shown = "integer", strconv.FormatInt(x, 10)
	case float64:
		kind, shown = "real", strconv.FormatFloat(x, 'g', -1, 64)
	case []byte:
		return fmt.Sprintf("blob of %d bytes", len(x))
	default:
		return fmt.Sprintf("value of Go type %T", v)
	}
	if redact {
		shown = redactedValue(v)
	}
	return kind + " " + shown
}

// preview quotes the start of s; see quoteAround.
func preview(s string) string { return quoteAround(s, 0) }

// appendValue appends the canonical digest encoding of a normalised value: a
// type tag, then the value. Variable-length values are length-prefixed so the
// encoding of a row is unambiguous. -0 is encoded as 0: SQLite stores an
// integral REAL as an integer and so cannot keep the sign of zero.
func appendValue(buf []byte, v any) []byte {
	switch x := v.(type) {
	case nil:
		return append(buf, 'N')
	case int64:
		buf = append(buf, 'I')
		return binary.BigEndian.AppendUint64(buf, uint64(x))
	case float64:
		if x == 0 {
			x = 0
		}
		s := strconv.FormatFloat(x, 'g', -1, 64)
		buf = append(buf, 'F')
		buf = binary.AppendUvarint(buf, uint64(len(s)))
		return append(buf, s...)
	case string:
		buf = append(buf, 'T')
		buf = binary.AppendUvarint(buf, uint64(len(x)))
		return append(buf, x...)
	case []byte:
		buf = append(buf, 'B')
		buf = binary.AppendUvarint(buf, uint64(len(x)))
		return append(buf, x...)
	}
	// Only reached for raw values verify could not normalise: encode them
	// with their Go type so they compare equal only to the same raw value.
	s := fmt.Sprintf("%T:%v", v, v)
	buf = append(buf, 'R')
	buf = binary.AppendUvarint(buf, uint64(len(s)))
	return append(buf, s...)
}

// typeRank orders storage classes as SQLite does: NULL, numbers, text, blob.
func typeRank(v any) int {
	switch v.(type) {
	case nil:
		return 0
	case int64, float64:
		return 1
	case string:
		return 2
	case []byte:
		return 3
	}
	return 4
}

// compareValues orders normalised values the way both databases order
// primary keys: numbers numerically, text and blobs bytewise (SQLite BINARY,
// Postgres COLLATE "C").
func compareValues(a, b any) int {
	ra, rb := typeRank(a), typeRank(b)
	if ra != rb {
		return ra - rb
	}
	switch x := a.(type) {
	case int64:
		switch y := b.(type) {
		case int64:
			return cmp3(x < y, x > y)
		case float64:
			return cmp3(float64(x) < y, float64(x) > y)
		}
	case float64:
		switch y := b.(type) {
		case int64:
			return cmp3(x < float64(y), x > float64(y))
		case float64:
			return cmp3(x < y, x > y)
		}
	case string:
		return strings.Compare(x, b.(string))
	case []byte:
		return bytes.Compare(x, b.([]byte))
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}

func cmp3(lt, gt bool) int {
	switch {
	case lt:
		return -1
	case gt:
		return 1
	}
	return 0
}

// formatValue renders a value for an error or report line.
func formatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return preview(x)
	case []byte:
		return fmt.Sprintf("x'%x'", x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	return fmt.Sprintf("%v", v)
}

// rowStream streams a table's rows with one reused scan buffer.
type rowStream struct {
	rows *sql.Rows
	vals []any
	ptrs []any
}

// openStream selects cols of t (by name) from q; a column in absent is
// selected as NULL (it does not exist on that side). On SQLite each column is
// read as +"col": the unary plus is a no-op on the value but drops the
// declared type, which otherwise makes mattn/go-sqlite3 turn DATETIME text
// into time.Time and BOOLEAN integers into bool.
func openStream(ctx context.Context, q queryer, kind backend, t *table, cols []string, absent map[string]bool, ordered bool) (*rowStream, error) {
	var sb strings.Builder
	sb.WriteString("SELECT ")
	for i, c := range cols {
		if i > 0 {
			sb.WriteString(", ")
		}
		if absent[c] {
			sb.WriteString("NULL")
			continue
		}
		if kind == sqliteBackend {
			sb.WriteByte('+')
		}
		sb.WriteString(dbx.QuoteIdent(c))
	}
	sb.WriteString(" FROM ")
	sb.WriteString(dbx.QuoteIdent(t.name))
	if ordered {
		sb.WriteString(" ORDER BY ")
		for i, idx := range t.pk {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(dbx.QuoteIdent(t.cols[idx].name))
		}
	}
	rows, err := q.QueryContext(ctx, sb.String())
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", t.name, err)
	}
	s := &rowStream{rows: rows, vals: make([]any, len(cols)), ptrs: make([]any, len(cols))}
	for i := range s.vals {
		s.ptrs[i] = &s.vals[i]
	}
	return s, nil
}

// next advances to the next row; s.vals then holds its raw values.
func (s *rowStream) next() (bool, error) {
	if !s.rows.Next() {
		return false, s.rows.Err()
	}
	return true, s.rows.Scan(s.ptrs...)
}

func (s *rowStream) close() { s.rows.Close() }

// describePK renders the primary key of the row vals, e.g. "id=42". redact:
// see table.secret.
func describePK(t *table, vals []any, redact bool) string {
	parts := make([]string, len(t.pk))
	for i, idx := range t.pk {
		parts[i] = t.cols[idx].name + "=" + t.show(idx, vals[idx], redact)
	}
	return strings.Join(parts, ", ")
}
