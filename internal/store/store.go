// Package store owns the PostgreSQL connection, migrations and client keys.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is the database.
type Store struct {
	Pool *pgxpool.Pool
	*db.Queries
	// SecondTryOnly, for tests: a search the index can serve runs as its
	// second try straight away (SearchMessages).
	SecondTryOnly bool
	// BoundedTryOnly, for tests: the same with the bounded try, then the second
	// if the bounded try doesn't find them all.
	BoundedTryOnly bool
	// FirstTry, for tests: how long a first try runs, if set.
	FirstTry time.Duration
	// SearchLimit, for tests: how long a try may run at most, if set.
	SearchLimit time.Duration
}

// Schema is PagerArchive's own schema (R84r, ADR 0068). A new install's tables
// are made in it; an install from before it has them in public until
// deploy/postgres/api-role.sh own-schema moves them.
const Schema = "pagerarchive"

// searchPath finds PagerArchive's tables and functions in either layout, and
// the extensions', which stay in public. Migrations make new ones in the first
// of these that exists. It's set by name, not left to the server's default
// ("$user", public), so it holds whoever the API connects as.
const searchPath = Schema + ", public"

// Open connects and applies pending migrations. A tracer, if given, traces
// database calls (Tracer).
func Open(ctx context.Context, url string, tracer ...pgx.QueryTracer) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database: %s", SafeError(err))
	}
	if len(tracer) > 0 {
		cfg.ConnConfig.Tracer = tracer[0]
	}
	// Plan each query for its own values (R33b, ADR 0017). pgx prepares
	// statements, and after five runs PostgreSQL may keep one generic plan,
	// which can't use the search index for a rare term or skip a filter
	// that isn't set.
	cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	if cfg.ConnConfig.RuntimeParams["search_path"] == "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = searchPath
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("database: %s", SafeError(err))
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %s", SafeError(err))
	}
	if err := oneLayout(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{Pool: pool, Queries: db.New(pool)}, nil
}

// errTwoLayouts: see oneLayout.
var errTwoLayouts = errors.New("database: PagerArchive's tables are in the public schema, but there's a schema pagerarchive too, so nothing was started: see docs/deploy.md, \"PagerArchive's own schema\"")

// oneLayout refuses a database with PagerArchive's tables in public and a
// schema pagerarchive as well. The migrations look for what they've done in
// the first schema of the search path, so they'd find nothing there and make a
// new, empty archive beside the real one. Nothing PagerArchive runs leaves a
// database like that: the schema and the tables move in one transaction.
func oneLayout(ctx context.Context, pool *pgxpool.Pool) error {
	var both bool
	if err := pool.QueryRow(ctx, `SELECT to_regnamespace('pagerarchive') IS NOT NULL AND to_regclass('public.goose_db_version') IS NOT NULL`).Scan(&both); err != nil {
		return fmt.Errorf("database: %s", SafeError(err))
	}
	if both {
		return errTwoLayouts
	}
	return nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, sub, goose.WithLogger(goose.NopLogger()))
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("migrations: %s", SafeError(err))
	}
	return nil
}

// Close closes the pool.
func (s *Store) Close() { s.Pool.Close() }

// InTx runs fn in a transaction.
func (s *Store) InTx(ctx context.Context, fn func(*db.Queries) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		return fn(s.Queries.WithTx(tx))
	})
}

// ReadOnly runs fn in a read-only transaction on one snapshot (repeatable
// read), for a report: everything it reads is of one moment, and it can
// write nothing.
func (s *Store) ReadOnly(ctx context.Context, fn func(*db.Queries) error) error {
	return pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return fn(s.Queries.WithTx(tx))
	})
}

// SafeError describes a database error without its message text, which can
// echo values (P1). PostgreSQL errors are reduced to their SQLSTATE.
func SafeError(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return "SQLSTATE " + pgErr.Code
	}
	var connErr *pgconn.ConnectError
	if errors.As(err, &connErr) {
		return "can't connect to the database"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err.Error()
	}
	return fmt.Sprintf("%T", err)
}

// SafeErr is SafeError as an error, after prefix and ": " unless prefix is
// "": "search: SQLSTATE 57014". A cancelled or timed-out context stays in
// its chain, so errors.Is still tells an abandoned request (R73a) or a
// timeout from other failures; nothing else does, so the database error's
// text never comes out through it (P1).
func SafeErr(prefix string, err error) error {
	msg := SafeError(err)
	if prefix != "" {
		msg = prefix + ": " + msg
	}
	e := &safeErr{msg: msg}
	switch {
	case errors.Is(err, context.Canceled):
		e.ctx = context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		e.ctx = context.DeadlineExceeded
	}
	return e
}

type safeErr struct {
	msg string
	ctx error
}

func (e *safeErr) Error() string { return e.msg }
func (e *safeErr) Unwrap() error { return e.ctx }

// HashKey hashes a client API key. Keys are 256-bit random, so a plain
// SHA-256 is enough.
func HashKey(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// NewKey returns a new client API key.
func NewKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "pa_" + base64.RawURLEncoding.EncodeToString(b)
}

// AddClient creates a client and returns its API key, shown only once.
func (s *Store) AddClient(ctx context.Context, id, name string) (string, error) {
	key := NewKey()
	if name == "" {
		name = id
	}
	if err := s.CreateClient(ctx, db.CreateClientParams{ID: id, Name: name, KeyHash: HashKey(key)}); err != nil {
		return "", fmt.Errorf("add client %s: %s", id, SafeError(err))
	}
	return key, nil
}

// PageSpan is when the archive's first and last pages were sent (nil when
// it has none), for the calendar's years (R33a's Dates). Each end is one
// read of the index on sent_at.
func (s *Store) PageSpan(ctx context.Context) (first, last *time.Time, err error) {
	err = s.Pool.QueryRow(ctx, `SELECT min(sent_at), max(sent_at) FROM messages`).Scan(&first, &last)
	return first, last, err
}

// OwnSchema reports whether PagerArchive's tables are in its own schema
// (R84r), not in public, where an install from before it has them.
func (s *Store) OwnSchema(ctx context.Context) (bool, error) {
	var own bool
	err := s.Pool.QueryRow(ctx, `SELECT to_regclass('pagerarchive.goose_db_version') IS NOT NULL`).Scan(&own)
	return own, err
}

// Superuser reports whether the API's database login is a superuser. From
// R84i it's the API's own role, pagerarchive, which isn't; an install from
// before that still connects as the superuser until it's switched over.
func (s *Store) Superuser(ctx context.Context) (bool, error) {
	var su bool
	err := s.Pool.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&su)
	return su, err
}
