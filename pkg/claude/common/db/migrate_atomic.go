package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
)

// runAtomically runs one unit of schema work so that a process killed at any
// point leaves either all of it or none of it, including its version bump.
//
// The migration steps were written against a plain *sql.DB: some use one
// transaction, some none, some change foreign_keys or write a VACUUM INTO
// backup first. Rather than rely on every step getting that right, fn gets a
// *sql.DB whose connections are all views of ONE SQLite connection (see
// atomicState), and everything it writes lands in a single transaction.
//
// expectVersion is the schema version the work starts from. It is checked
// again inside the transaction: a tclaude that predates the setup lock may
// still be migrating the same database, and applying a step on top of its
// progress would rewind the recorded version below the real schema, which no
// later open can recover from.
func runAtomically(db *sql.DB, expectVersion int, fn func(*sql.DB) error) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return conn.Raw(func(raw any) error {
		dc, ok := raw.(sqliteDriverConn)
		if !ok {
			return fmt.Errorf("schema setup needs a SQLite connection, got %T", raw)
		}
		st := &atomicState{conn: dc, expectVersion: expectVersion}
		view := sql.OpenDB(atomicConnector{st})
		defer func() { _ = view.Close() }()
		// Covers a failed fn and a panic; a no-op once committed.
		defer st.rollback()
		if err := fn(view); err != nil {
			return err
		}
		return st.commit()
	})
}

type sqliteDriverConn interface {
	driver.Conn
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
}

// atomicState is the one real connection behind every view, and the
// transaction around the work.
//
// The transaction starts at the first write, not up front, because SQLite
// refuses VACUUM inside a transaction and silently ignores PRAGMA foreign_keys
// there. A step that needs either does it first, before its own transaction,
// and so still runs it for real. Doing it after a write is an error here
// instead of a silent no-op: a table rebuild with foreign keys left on would
// cascade its deletes.
type atomicState struct {
	conn          sqliteDriverConn
	expectVersion int
	open          bool // the outer transaction is active
	restoreFK     bool // foreign_keys was turned off and must come back on
	savepoints    int
}

func (s *atomicState) exec(query string) error {
	_, err := s.conn.ExecContext(context.Background(), query, nil)
	return err
}

func (s *atomicState) begin() error {
	if s.open {
		return nil
	}
	if err := s.exec("BEGIN IMMEDIATE"); err != nil {
		return err
	}
	s.open = true
	version, err := s.schemaVersion()
	if err == nil && version != s.expectVersion {
		err = fmt.Errorf("database schema changed from v%d to v%d during setup, probably by an older tclaude running at the same time; try again",
			s.expectVersion, version)
	}
	if err != nil {
		s.rollback()
		return err
	}
	return nil
}

func (s *atomicState) commit() error {
	if s.open {
		if migrationStatementHook != nil {
			migrationStatementHook("COMMIT")
		}
		if err := s.exec("COMMIT"); err != nil {
			return err // the deferred rollback cleans up
		}
		s.open = false
	}
	return s.restoreForeignKeys()
}

func (s *atomicState) rollback() {
	if s.open {
		_ = s.exec("ROLLBACK")
		s.open = false
	}
	_ = s.restoreForeignKeys()
}

func (s *atomicState) restoreForeignKeys() error {
	if !s.restoreFK {
		return nil
	}
	s.restoreFK = false
	return s.exec("PRAGMA foreign_keys = ON")
}

// schemaVersion is readSchemaVersion on the driver connection: begin runs
// inside a driver call, below database/sql.
func (s *atomicState) schemaVersion() (int, error) {
	n, err := s.queryInt(schemaVersionTableQuery)
	if err != nil || n == 0 {
		return 0, err
	}
	return s.queryInt(schemaVersionQuery)
}

func (s *atomicState) queryInt(query string) (int, error) {
	rows, err := s.conn.QueryContext(context.Background(), query, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	row := make([]driver.Value, 1)
	if err := rows.Next(row); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, nil
		}
		return 0, err
	}
	n, ok := row[0].(int64)
	if !ok {
		return 0, fmt.Errorf("%s: got %T, want an integer", query, row[0])
	}
	return int(n), nil
}

type atomicConnector struct{ st *atomicState }

func (c atomicConnector) Connect(context.Context) (driver.Conn, error) {
	return &atomicConn{c.st}, nil
}
func (c atomicConnector) Driver() driver.Driver { return atomicDriver{} }

type atomicDriver struct{}

func (atomicDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("schema setup connections cannot be opened by name")
}

// atomicConn is one view of the shared connection. Closing it does nothing;
// the real connection belongs to runAtomically's caller.
type atomicConn struct{ st *atomicState }

// migrationStatementHook runs before each statement of schema work. Tests set
// it, to stop a process at a chosen statement.
var migrationStatementHook func(query string)

func (c *atomicConn) Close() error { return nil }

func (c *atomicConn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func (c *atomicConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.before(query); err != nil {
		return nil, err
	}
	return c.st.conn.PrepareContext(ctx, query)
}

func (c *atomicConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	switch keyword, rest := statementKeyword(query); {
	case keyword == "VACUUM":
		if c.st.open {
			return nil, errors.New("migration step ran VACUUM after its first write; move it to the start of the step")
		}
		if migrationStatementHook != nil {
			migrationStatementHook(query)
		}
		return c.st.conn.ExecContext(ctx, query, args)
	case keyword == "PRAGMA" && strings.HasPrefix(rest, "FOREIGN_KEYS"):
		if strings.Contains(strings.TrimRight(rest, " ;\r\n\t"), ";") {
			// Only the first or the last of them would be looked at.
			return nil, errors.New("migration step set foreign_keys together with other statements; give it one of its own")
		}
		if strings.HasSuffix(strings.TrimRight(rest, " ;"), "ON") {
			// Turned back on once the work has committed or rolled back.
			return driver.ResultNoRows, nil
		}
		if c.st.open {
			return nil, errors.New("migration step turned foreign_keys off after its first write; move it to the start of the step")
		}
		c.st.restoreFK = true
		return c.st.conn.ExecContext(ctx, query, args)
	}
	if err := c.before(query); err != nil {
		return nil, err
	}
	return c.st.conn.ExecContext(ctx, query, args)
}

func (c *atomicConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	// A read ahead of the first write may still be followed by VACUUM.
	switch keyword, _ := statementKeyword(query); keyword {
	case "SELECT", "PRAGMA":
	default:
		if err := c.before(query); err != nil {
			return nil, err
		}
	}
	return c.st.conn.QueryContext(ctx, query, args)
}

func (c *atomicConn) before(query string) error {
	if migrationStatementHook != nil {
		migrationStatementHook(query)
	}
	return c.st.begin()
}

func (c *atomicConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx turns a step's own transaction into a savepoint of the outer one.
func (c *atomicConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	if err := c.st.begin(); err != nil {
		return nil, err
	}
	c.st.savepoints++
	name := fmt.Sprintf("tclaude_step_%d", c.st.savepoints)
	if err := c.st.exec("SAVEPOINT " + name); err != nil {
		return nil, err
	}
	return &atomicTx{st: c.st, name: name}, nil
}

type atomicTx struct {
	st   *atomicState
	name string
}

func (t *atomicTx) Commit() error { return t.st.exec("RELEASE " + t.name) }

func (t *atomicTx) Rollback() error {
	if err := t.st.exec("ROLLBACK TO " + t.name); err != nil {
		return err
	}
	return t.st.exec("RELEASE " + t.name)
}

// statementKeyword returns the first word of query and what follows it, both
// upper-cased and trimmed.
func statementKeyword(query string) (keyword, rest string) {
	query = strings.TrimSpace(query)
	end := strings.IndexAny(query, " \t\r\n;(")
	if end < 0 {
		return strings.ToUpper(query), ""
	}
	keyword = strings.ToUpper(query[:end])
	if keyword == "PRAGMA" {
		rest = strings.ToUpper(strings.TrimSpace(query[end:]))
	}
	return keyword, rest
}
