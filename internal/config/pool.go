package config

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresSchema is the Postgres schema that holds the tables of beehest. Each connection of the pool puts it first in its search path.
const PostgresSchema = "beehest"

// PoolSize is the most connections that every store on one Postgres database holds together.
const PoolSize = 8

// errPoolClosed is what Pool gives after Close.
var errPoolClosed = errors.New("the pool of the database is closed")

// sharedPool is the pool of connections to one database. The first call to Pool opens it, and Close ends it for every copy.
// Each Database that ParseDatabase or Named makes owns one, and every copy of that Database points at it.
type sharedPool struct {
	mu     sync.Mutex
	pool   *pgxpool.Pool
	err    error
	opened bool
	closed bool
}

// Pool returns the one pool of connections to the database, with at most PoolSize connections. Every copy of the Database gives the same pool.
// The error holds the text of the driver, which can hold the password, so a caller passes it through Redact. The zero Database has no pool.
func (d Database) Pool(ctx context.Context) (*pgxpool.Pool, error) {
	if d.shared == nil {
		return nil, errors.New("the database is not a Postgres database")
	}

	d.shared.mu.Lock()
	defer d.shared.mu.Unlock()

	if d.shared.closed {
		return nil, errPoolClosed
	}

	if !d.shared.opened {
		d.shared.opened = true
		d.shared.pool, d.shared.err = openPool(ctx, d.URL())
	}

	return d.shared.pool, d.shared.err
}

// Connection returns the setup of one connection to the database outside the pool. The pool_ settings of the address are not in it: a server refuses a connection that sends them.
// The error holds the text of the driver, so a caller passes it through Redact.
func (d Database) Connection() (*pgx.ConnConfig, error) {
	settings, err := pgxpool.ParseConfig(d.URL())
	if err != nil {
		return nil, err
	}

	return settings.ConnConfig, nil
}

// openPool opens the pool for the address, with the schema of beehest first in the search path of each connection.
func openPool(ctx context.Context, address string) (*pgxpool.Pool, error) {
	settings, err := pgxpool.ParseConfig(address)
	if err != nil {
		return nil, err
	}

	settings.MaxConns = PoolSize
	settings.ConnConfig.RuntimeParams["search_path"] = PostgresSchema

	return pgxpool.NewWithConfig(context.WithoutCancel(ctx), settings)
}

// Close closes the pool when a call to Pool opened it. A later call to Pool on any copy gives an error.
// Close returns after every connection that a query holds is released. A call to Pool during that wait gives the error at once.
func (d Database) Close() {
	if d.shared == nil {
		return
	}

	d.shared.mu.Lock()
	d.shared.closed = true
	pool := d.shared.pool
	d.shared.mu.Unlock()

	if pool != nil {
		pool.Close()
	}
}
