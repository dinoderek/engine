package control

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// stmtCacheSize bounds a stmtCache. Every query text is built from
// constants, so the set is small; past the bound a query runs unprepared.
const stmtCacheSize = 512

// prepareWait bounds the prepares that follow a transaction, which wait for
// a free connection of their database.
const prepareWait = time.Second

// stmtCache holds one prepared statement per query text on one database, so
// a repeated query is parsed once per connection rather than on every call.
//
// A transaction never prepares on another connection of its database: the
// writer has one connection, which the transaction holds, and nested reads
// can hold every reader. A query that misses runs unprepared, and its text is
// prepared on the database once the transaction has ended (prepare); a
// transaction on a connection without the statement yet prepares it on its
// own connection (Tx.StmtContext).
type stmtCache struct {
	db     *sql.DB
	mu     sync.Mutex
	closed bool
	stmts  map[string]*sql.Stmt
	// prepared counts the statements this cache prepared and kept.
	prepared int
	// hits counts the queries run on a cached statement.
	hits atomic.Int64
}

func newStmtCache(db *sql.DB) *stmtCache {
	return &stmtCache{db: db, stmts: map[string]*sql.Stmt{}}
}

// get is the cached statement for query, or nil; want says whether a miss
// should be prepared after the transaction.
func (c *stmtCache) get(query string) (stmt *sql.Stmt, want bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stmt = c.stmts[query]
	return stmt, stmt == nil && !c.closed && len(c.stmts) < stmtCacheSize
}

// prepare caches a statement for each query not yet cached. It runs after
// a transaction ends. A query that fails to prepare stays unprepared: it
// failed, or will fail, the same way when run.
func (c *stmtCache) prepare(ctx context.Context, queries []string) {
	if len(queries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, prepareWait)
	defer cancel()
	for _, query := range queries {
		if _, want := c.get(query); !want {
			continue
		}
		stmt, err := c.db.PrepareContext(ctx, query)
		if err != nil {
			continue
		}
		c.keep(query, stmt)
	}
}

// keep caches stmt for query, closing it instead when the cache closed or
// another transaction cached the query first.
func (c *stmtCache) keep(query string, stmt *sql.Stmt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.stmts[query] != nil || len(c.stmts) >= stmtCacheSize {
		_ = stmt.Close()
		return
	}
	c.stmts[query] = stmt
	c.prepared++
}

// close closes every cached statement and caches no more. A transaction
// still using one keeps it until the transaction ends (database/sql holds
// the statement for it).
func (c *stmtCache) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	var errs []error
	for query, stmt := range c.stmts {
		errs = append(errs, stmt.Close())
		delete(c.stmts, query)
	}
	return errors.Join(errs...)
}

// caching is the querier of one transaction: it runs a cached query on the
// transaction's copy of the statement, and any other query as text, noting
// it for the cache.
//
// A connection holds one SQLite statement per text, so a text whose rows are
// still open (scanning) runs as text: running its statement again would
// restart the rows being read. Tx.rows reports each scan's end (scanned).
type caching struct {
	tx       *sql.Tx
	cache    *stmtCache
	copies   map[string]*sql.Stmt
	scanning map[string]int
	missed   []string
}

func newCaching(tx *sql.Tx, cache *stmtCache) *caching {
	return &caching{tx: tx, cache: cache, copies: map[string]*sql.Stmt{}, scanning: map[string]int{}}
}

// stmt is the transaction's copy of query's cached statement, or nil.
// database/sql closes the copy when the transaction ends.
func (c *caching) stmt(ctx context.Context, query string) *sql.Stmt {
	if c.scanning[query] > 0 {
		return nil
	}
	if stmt := c.copies[query]; stmt != nil {
		c.cache.hits.Add(1)
		return stmt
	}
	stmt, want := c.cache.get(query)
	if stmt != nil {
		c.cache.hits.Add(1)
		c.copies[query] = c.tx.StmtContext(ctx, stmt)
		return c.copies[query]
	}
	if want {
		c.missed = append(c.missed, query)
	}
	return nil
}

func (c *caching) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if stmt := c.stmt(ctx, query); stmt != nil {
		return stmt.ExecContext(ctx, args...)
	}
	return c.tx.ExecContext(ctx, query, args...)
}

// QueryContext counts query as scanning until Tx.rows reports it scanned.
func (c *caching) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	stmt := c.stmt(ctx, query)
	var rows *sql.Rows
	var err error
	if stmt != nil {
		rows, err = stmt.QueryContext(ctx, args...)
	} else {
		rows, err = c.tx.QueryContext(ctx, query, args...)
	}
	if err == nil {
		c.scanning[query]++
	}
	return rows, err
}

// QueryRowContext's row must be scanned before the transaction runs query
// again, as every caller does at once.
func (c *caching) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if stmt := c.stmt(ctx, query); stmt != nil {
		return stmt.QueryRowContext(ctx, args...)
	}
	return c.tx.QueryRowContext(ctx, query, args...)
}

// scanned ends a scan of query that QueryContext began.
func (c *caching) scanned(query string) { c.scanning[query]-- }

// scanner is a querier that is told when a scan's rows are closed.
type scanner interface{ scanned(query string) }
