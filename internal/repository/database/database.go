// Package database owns the PostgreSQL connection pool. Every pod talks to the
// same database, which is what lets Kubernetes run any number of them.
package database

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"sis4/internal/common/config"
	"sis4/internal/common/errs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

var pool *pgxpool.Pool

// Connect opens the pool, creates the schema if it is missing and takes a
// Snowflake worker number from a sequence, so two pods never share one.
func Connect(ctx context.Context, cfg config.PostgresConfig) error {
	pcfg, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return err
	}
	// pods x MaxConns must stay below the server's max_connections (100).
	pcfg.MaxConns = cfg.MaxConns
	p, err := pgxpool.NewWithConfig(ctx, pcfg)
	if err != nil {
		return err
	}
	// An advisory lock keeps pods that start together from racing on CREATE.
	err = pgx.BeginFunc(ctx, p, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(4)"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
	if err != nil {
		p.Close()
		return err
	}
	var worker uint64
	if err = p.QueryRow(ctx, "SELECT nextval('snowflake_worker')").Scan(&worker); err != nil {
		p.Close()
		return err
	}
	ids = NewSnowflake(worker)
	pool = p
	return nil
}

func Close() {
	if pool != nil {
		pool.Close()
	}
}

// Ping is the readiness check: a pod that cannot reach PostgreSQL must not
// receive traffic.
func Ping(ctx context.Context) error {
	if pool == nil {
		return errors.New("database is not connected")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return pool.Ping(ctx)
}

// PoolStat is what /stats reports: requests that had to wait for a free
// connection are the first sign that the pool is the bottleneck.
type PoolStat struct {
	Max, Acquired int32
	Waited        int64   // acquires that found the pool empty
	WaitMs        float64 // total time spent waiting for a connection
}

func Stat() PoolStat {
	s := pool.Stat()
	return PoolStat{
		Max: s.MaxConns(), Acquired: s.AcquiredConns(),
		Waited: s.EmptyAcquireCount(), WaitMs: float64(s.AcquireDuration()) / float64(time.Millisecond),
	}
}

// Querier is the part of pgx that both a pool and a transaction offer.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

type txKey struct{}

// Transactional runs fn in one transaction: it commits if fn returns nil and
// rolls back otherwise. Repositories called with the returned context use it.
func Transactional(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return fn(ctx)
	}
	return Err(pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	}))
}

// Err turns a driver error into one the API can report: no row is "not
// found"; a lost connection or a timeout is "dependency unavailable", which
// clients may retry. Errors the services made themselves pass through.
func Err(err error) error {
	var known *errs.Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &known):
		return err
	case errors.Is(err, pgx.ErrNoRows):
		return errs.ErrNotFound
	}
	return errs.ErrUnavailable.AddErrf("database: %v", err)
}

// Conn returns the context's transaction, or the pool outside of one.
func Conn(ctx context.Context) Querier {
	if tx, ok := ctx.Value(txKey{}).(pgx.Tx); ok {
		return tx
	}
	return pool
}

// IsUniqueViolation reports a broken UNIQUE constraint (SQLSTATE 23505).
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Reset empties every table; tests call it in their setup.
func Reset(ctx context.Context) error {
	_, err := pool.Exec(ctx, "TRUNCATE users, posts, post_tags, comments, likes, refresh_tokens")
	return err
}

// CopyFrom bulk-loads rows with COPY; only the seeder uses it.
func CopyFrom(ctx context.Context, table string, columns []string, rows [][]any) error {
	_, err := pool.CopyFrom(ctx, pgx.Identifier{table}, columns, pgx.CopyFromRows(rows))
	return err
}

// IsEmpty reports whether the table has no rows.
func IsEmpty(ctx context.Context, table string) (bool, error) {
	var exists bool
	err := pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+pgx.Identifier{table}.Sanitize()+")").Scan(&exists)
	return !exists, err
}
