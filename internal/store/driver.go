package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"

	"modernc.org/sqlite"
)

// driverName is modernc.org/sqlite with the correction below.
const driverName = "sqlite-begin"

//nolint:gochecknoinits // how database/sql drivers are registered
func init() { sql.Register(driverName, beginDriver{&sqlite.Driver{}}) }

// beginDriver ends a transaction whose BEGIN reports an error. When a request
// is canceled at the moment BEGIN runs, the driver answers "canceled" although
// the transaction has started. sqlitedb then returns the connection as it is,
// and since there is one connection for writing, every later write fails until
// the server restarts. Remove this when sqlitedb rolls back by itself.
type beginDriver struct{ driver.Driver }

func (d beginDriver) Open(name string) (driver.Conn, error) {
	c, err := d.Driver.Open(name)
	if err != nil {
		return nil, err
	}
	full, ok := c.(fullConn)
	if !ok {
		_ = c.Close()
		return nil, fmt.Errorf("the SQLite driver's connection %T lacks an interface that database/sql uses", c)
	}
	return beginConn{full}, nil
}

// fullConn is everything database/sql looks for in a connection. A wrapper
// that leaves one out would silently change how it behaves.
type fullConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type beginConn struct{ fullConn }

func (c beginConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	res, err := c.fullConn.ExecContext(ctx, query, args)
	if err != nil && strings.HasPrefix(query, "BEGIN") {
		// Fails when nothing had started, which is just as good.
		_, _ = c.fullConn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK", nil)
	}
	return res, err
}
