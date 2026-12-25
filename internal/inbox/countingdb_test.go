package inbox

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sync/atomic"
	"testing"
)

// errNoStatement is the answer of a counting database to anything but a query.
var errNoStatement = errors.New("the counting database only answers queries")

// countingDB is a database whose every query finds nothing and adds one to looks.
func countingDB(t *testing.T, looks *atomic.Int64) *sql.DB {
	t.Helper()

	db := sql.OpenDB(countingConn{looks: looks})
	t.Cleanup(func() { _ = db.Close() })

	return db
}

// countingConn is the connector, the driver and the connection of a counting database.
type countingConn struct{ looks *atomic.Int64 }

func (c countingConn) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c countingConn) Driver() driver.Driver                        { return c }
func (c countingConn) Open(string) (driver.Conn, error)             { return c, nil }
func (c countingConn) Prepare(string) (driver.Stmt, error)          { return nil, errNoStatement }
func (c countingConn) Begin() (driver.Tx, error)                    { return nil, errNoStatement }
func (c countingConn) Close() error                                 { return nil }

// QueryContext counts one query and returns no rows.
func (c countingConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	c.looks.Add(1)

	return noRows{}, nil
}

// noRows is an empty result.
type noRows struct{}

func (noRows) Columns() []string         { return []string{"run", "topic", "seq"} }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return io.EOF }
