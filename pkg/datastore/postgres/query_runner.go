package postgres

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
)

func RunQuery[E any](ctx context.Context, log *slog.Logger, db *sqlx.DB, builder squirrel.SelectBuilder, input map[string]any, resultFn func(e E) error) error {
	query, vals, err := builder.ToSql()
	if err != nil {
		return err
	}

	if log.Enabled(ctx, slog.LevelDebug) {
		log.Debug("query", "sql", query, "values", vals, "input", input)
	}

	rows, err := db.NamedQueryContext(ctx, query, input)
	if err != nil {
		return err
	}

	return scanRows(log, rows, resultFn)
}

// StatementCache holds named prepared statements for a database, keyed by their SQL.
// Statements are prepared lazily on first use and reused afterwards, which saves a round trip
// and the parse/plan step on the database for every subsequent execution.
type StatementCache struct {
	db    *sqlx.DB
	mu    sync.RWMutex
	stmts map[string]*sqlx.NamedStmt
}

func NewStatementCache(db *sqlx.DB) *StatementCache {
	return &StatementCache{
		db:    db,
		stmts: map[string]*sqlx.NamedStmt{},
	}
}

func (c *StatementCache) get(ctx context.Context, query string) (*sqlx.NamedStmt, error) {
	c.mu.RLock()
	stmt, ok := c.stmts[query]
	c.mu.RUnlock()
	if ok {
		return stmt, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if stmt, ok := c.stmts[query]; ok {
		return stmt, nil
	}

	// the statement must outlive the request context, so do not cancel the preparation with it
	stmt, err := c.db.PrepareNamedContext(context.WithoutCancel(ctx), query)
	if err != nil {
		return nil, err
	}

	c.stmts[query] = stmt

	return stmt, nil
}

// Close closes all prepared statements of the cache.
func (c *StatementCache) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	var errs []error
	for query, stmt := range c.stmts {
		errs = append(errs, stmt.Close())
		delete(c.stmts, query)
	}

	return errors.Join(errs...)
}

// RunPreparedQuery behaves like RunQuery but executes the query through a prepared statement from the given cache.
func RunPreparedQuery[E any](ctx context.Context, log *slog.Logger, cache *StatementCache, builder squirrel.SelectBuilder, input map[string]any, resultFn func(e E) error) error {
	query, vals, err := builder.ToSql()
	if err != nil {
		return err
	}

	if log.Enabled(ctx, slog.LevelDebug) {
		log.Debug("prepared query", "sql", query, "values", vals, "input", input)
	}

	stmt, err := cache.get(ctx, query)
	if err != nil {
		return err
	}

	rows, err := stmt.QueryxContext(ctx, input)
	if err != nil {
		return err
	}

	return scanRows(log, rows, resultFn)
}

func scanRows[E any](log *slog.Logger, rows *sqlx.Rows, resultFn func(e E) error) error {
	defer func() {
		if err := rows.Close(); err != nil {
			log.Error("error closing result rows", "error", err)
		}
	}()

	for rows.Next() {
		var e E

		err := rows.StructScan(&e)
		if err != nil {
			return err
		}

		err = resultFn(e)
		if err != nil {
			return err
		}
	}

	return rows.Err()
}
