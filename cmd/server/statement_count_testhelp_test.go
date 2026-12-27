package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
)

// The statement counter: a database/sql driver wrapper that counts every
// statement the server sends through its pool, on SQLite and on Postgres
// alike. A test can then pin how many statements one request takes, whatever
// code issues them, and can make chosen statements fail to reach the code
// that handles a failed read.

// statementCounter counts executed statements (ad hoc and prepared; not
// Prepare, Ping, BEGIN or COMMIT) and keeps their texts.
type statementCounter struct {
	mu       sync.Mutex
	n        int
	texts    map[string]int
	failIf   func(query string) bool
	failLeft int // matching statements still to fail; negative: all of them

	// The next breakLeft queries that breakIf accepts return breakAfter rows
	// and then fail, as a connection lost while the rows are read does.
	breakIf               func(query string) bool
	breakLeft, breakAfter int
}

// take returns the statements counted since the last take.
func (c *statementCounter) take() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.n
	c.n = 0
	return n
}

// takeTexts returns how often each statement text ran since the last
// takeTexts.
func (c *statementCounter) takeTexts() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	texts := c.texts
	c.texts = nil
	return texts
}

// failWhere makes every later statement whose text match accepts fail
// instead of reaching the database. nil stops that.
func (c *statementCounter) failWhere(match func(query string) bool) {
	c.failNext(-1, match)
}

// failNext makes the next n statements whose text match accepts fail instead
// of reaching the database; the ones after them run.
func (c *statementCounter) failNext(n int, match func(query string) bool) {
	c.mu.Lock()
	c.failIf, c.failLeft = match, n
	c.mu.Unlock()
}

// breakRowsNext makes the result of the next n queries whose text match
// accepts break off with an error after its first rows have been read.
func (c *statementCounter) breakRowsNext(n, rows int, match func(query string) bool) {
	c.mu.Lock()
	c.breakIf, c.breakLeft, c.breakAfter = match, n, rows
	c.mu.Unlock()
}

// breaking wraps rows so that they break off, when query is due for that.
func (c *statementCounter) breaking(query string, rows driver.Rows) driver.Rows {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.breakIf == nil || c.breakLeft == 0 || !c.breakIf(query) {
		return rows
	}
	c.breakLeft--
	return &brokenRows{Rows: rows, left: c.breakAfter}
}

// brokenRows hands on its first rows and then fails.
type brokenRows struct {
	driver.Rows
	left int
}

func (r *brokenRows) Next(dest []driver.Value) error {
	if r.left == 0 {
		return errInjectedStatementFailure
	}
	r.left--
	return r.Rows.Next(dest)
}

var errInjectedStatementFailure = errors.New("statement failed by the test")

// begin counts one statement and reports whether it must fail.
func (c *statementCounter) begin(query string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	if c.texts == nil {
		c.texts = make(map[string]int)
	}
	c.texts[query]++
	if c.failIf != nil && c.failLeft != 0 && c.failIf(query) {
		if c.failLeft > 0 {
			c.failLeft--
		}
		return errInjectedStatementFailure
	}
	return nil
}

// skipped takes back a statement the driver declined (driver.ErrSkip):
// database/sql sends it again through a prepared statement, which counts it.
func (c *statementCounter) skipped(query string) {
	c.mu.Lock()
	c.n--
	c.texts[query]--
	if c.texts[query] == 0 {
		delete(c.texts, query)
	}
	c.mu.Unlock()
}

// countStatements makes db send its statements through a counting pool on the
// same database, and returns the counter. db must be a file-backed SQLite
// handle from OpenDB or a Postgres handle from newPostgresTestDB.
func countStatements(t testing.TB, db *DB) *statementCounter {
	t.Helper()
	var dsn string
	if db.isPostgres() {
		var schema string
		if err := db.conn.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(os.Getenv("CORESCOPE_TEST_PG_DSN"))
		if err != nil {
			t.Fatal("unparseable test DSN")
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		if db.path == "" {
			t.Fatal("countStatements needs a file-backed SQLite database")
		}
		dsn = fmt.Sprintf("file:%s?mode=ro&_cache_size=-2000", db.path) // as OpenDB
	}
	drv := db.conn.Driver()
	var inner driver.Connector = dsnConnector{drv: drv, dsn: dsn}
	if dc, ok := drv.(driver.DriverContext); ok {
		c, err := dc.OpenConnector(dsn)
		if err != nil {
			t.Fatal("open a counting connection")
		}
		inner = c
	}
	counter := &statementCounter{}
	counted := sql.OpenDB(&countingConnector{inner: inner, c: counter})
	// Both pools are closed here: the handle's own cleanup closes whichever
	// pool db.conn names by then.
	replaced := db.conn
	t.Cleanup(func() {
		counted.Close()
		replaced.Close()
	})
	// The handle's prepared statements belong to the pool they were prepared
	// on, so they are prepared again on this one.
	db.conn = counted
	if err := db.prepareStatements(); err != nil {
		t.Fatalf("prepare statements on the counting pool: %v", err)
	}
	counter.take()
	counter.takeTexts()
	return counter
}

// dsnConnector opens connections of a driver that has no connector of its own.
type dsnConnector struct {
	drv driver.Driver
	dsn string
}

func (c dsnConnector) Connect(context.Context) (driver.Conn, error) { return c.drv.Open(c.dsn) }
func (c dsnConnector) Driver() driver.Driver                        { return c.drv }

type countingConnector struct {
	inner driver.Connector
	c     *statementCounter
}

func (cc *countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := cc.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &countingConn{inner: conn, c: cc.c}, nil
}

func (cc *countingConnector) Driver() driver.Driver { return cc.inner.Driver() }

// countingConn forwards every optional interface database/sql looks for to
// the wrapped connection, and answers as database/sql would for one the
// wrapped connection lacks, so a statement takes the path it takes in
// production.
type countingConn struct {
	inner driver.Conn
	c     *statementCounter
}

var (
	_ driver.ConnBeginTx        = (*countingConn)(nil)
	_ driver.ConnPrepareContext = (*countingConn)(nil)
	_ driver.QueryerContext     = (*countingConn)(nil)
	_ driver.ExecerContext      = (*countingConn)(nil)
	_ driver.Pinger             = (*countingConn)(nil)
	_ driver.SessionResetter    = (*countingConn)(nil)
	_ driver.Validator          = (*countingConn)(nil)
	_ driver.NamedValueChecker  = (*countingConn)(nil)
)

func (c *countingConn) wrapStmt(query string, s driver.Stmt, err error) (driver.Stmt, error) {
	if err != nil {
		return nil, err
	}
	return &countingStmt{inner: s, conn: c, query: query}, nil
}

func (c *countingConn) Prepare(query string) (driver.Stmt, error) {
	s, err := c.inner.Prepare(query)
	return c.wrapStmt(query, s, err)
}

func (c *countingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if p, ok := c.inner.(driver.ConnPrepareContext); ok {
		s, err := p.PrepareContext(ctx, query)
		return c.wrapStmt(query, s, err)
	}
	return c.Prepare(query)
}

func (c *countingConn) Close() error              { return c.inner.Close() }
func (c *countingConn) Begin() (driver.Tx, error) { return c.inner.Begin() }

func (c *countingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if b, ok := c.inner.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	return c.inner.Begin()
}

func (c *countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := c.inner.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	if err := c.c.begin(query); err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, query, args)
	if err == driver.ErrSkip {
		c.c.skipped(query)
	}
	if err == nil {
		rows = c.c.breaking(query, rows)
	}
	return rows, err
}

func (c *countingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	e, ok := c.inner.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	if err := c.c.begin(query); err != nil {
		return nil, err
	}
	res, err := e.ExecContext(ctx, query, args)
	if err == driver.ErrSkip {
		c.c.skipped(query)
	}
	return res, err
}

func (c *countingConn) Ping(ctx context.Context) error {
	if p, ok := c.inner.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *countingConn) ResetSession(ctx context.Context) error {
	if r, ok := c.inner.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *countingConn) IsValid() bool {
	if v, ok := c.inner.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *countingConn) CheckNamedValue(nv *driver.NamedValue) error {
	if ch, ok := c.inner.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

type countingStmt struct {
	inner driver.Stmt
	conn  *countingConn
	query string
}

var (
	_ driver.StmtQueryContext  = (*countingStmt)(nil)
	_ driver.StmtExecContext   = (*countingStmt)(nil)
	_ driver.NamedValueChecker = (*countingStmt)(nil)
	_ driver.ColumnConverter   = (*countingStmt)(nil)
)

func (s *countingStmt) Close() error  { return s.inner.Close() }
func (s *countingStmt) NumInput() int { return s.inner.NumInput() }

func (s *countingStmt) Exec(args []driver.Value) (driver.Result, error) {
	if err := s.conn.c.begin(s.query); err != nil {
		return nil, err
	}
	return s.inner.Exec(args)
}

func (s *countingStmt) Query(args []driver.Value) (driver.Rows, error) {
	if err := s.conn.c.begin(s.query); err != nil {
		return nil, err
	}
	return s.inner.Query(args)
}

func (s *countingStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if e, ok := s.inner.(driver.StmtExecContext); ok {
		if err := s.conn.c.begin(s.query); err != nil {
			return nil, err
		}
		return e.ExecContext(ctx, args)
	}
	vals, err := positionalValues(args)
	if err != nil {
		return nil, err
	}
	return s.Exec(vals)
}

func (s *countingStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if q, ok := s.inner.(driver.StmtQueryContext); ok {
		if err := s.conn.c.begin(s.query); err != nil {
			return nil, err
		}
		return q.QueryContext(ctx, args)
	}
	vals, err := positionalValues(args)
	if err != nil {
		return nil, err
	}
	return s.Query(vals)
}

// CheckNamedValue follows database/sql: the statement's checker, else the
// connection's.
func (s *countingStmt) CheckNamedValue(nv *driver.NamedValue) error {
	if ch, ok := s.inner.(driver.NamedValueChecker); ok {
		return ch.CheckNamedValue(nv)
	}
	return s.conn.CheckNamedValue(nv)
}

func (s *countingStmt) ColumnConverter(idx int) driver.ValueConverter {
	if cc, ok := s.inner.(driver.ColumnConverter); ok {
		return cc.ColumnConverter(idx)
	}
	return driver.DefaultParameterConverter
}

// positionalValues is database/sql's conversion for a statement without the
// context methods.
func positionalValues(args []driver.NamedValue) ([]driver.Value, error) {
	vals := make([]driver.Value, len(args))
	for i, a := range args {
		if a.Name != "" {
			return nil, errors.New("sql: driver does not support the use of Named Parameters")
		}
		vals[i] = a.Value
	}
	return vals, nil
}
