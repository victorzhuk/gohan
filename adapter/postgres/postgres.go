// Package postgres implements the gohan store ports on Postgres. A tool
// that needs its own row committed with a journal entry holds the pgx.Tx
// itself and calls Journal.CompleteTx on it.
//
// SessionLog.Sessions lists a session index over a materialized snapshot.
// The cursor it returns is opaque, scoped to the requesting owner and
// frozen to the membership the first page materialized; it expires a fixed
// stores.LeaseTTL after materialization and reading a page never extends
// it. A malformed, missing, expired or filter-mismatched cursor is refused
// with an error whose message begins "list sessions: invalid cursor", and
// a cursor another owner submits is refused with
// types.ErrSessionForbidden. The cursor lifetime is an adapter behaviour,
// not a shared contract for every SessionIndex implementation.
//
// The session delete cascade is transactional for the concrete dependents:
// Runs, Notes, Outputs and Checkpoints each supply a package-local delete
// entry that SessionLog.removeSession calls on the transaction it already
// holds, so Delete, Purge and EraseSessions
// commit or roll back the session and every dependent row as one. The
// guarantee is bounded to those four stores; a third-party
// stores.SessionDependent that supplies no transaction entry is deleted on
// the pool, outside the atomicity guarantee.
package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/core/types"
)

// DefaultSchema is the schema every store table lives in unless
// WithSchema overrides it.
const DefaultSchema = "gohan"

// MinSchema is the lowest schema version this release reads. postgres.New
// refuses a database below it before any store query runs.
const MinSchema = 1

// Telemetry carries the observability hooks the adapter reports through.
type Telemetry struct {
	Logger *slog.Logger
	// SchemaAhead is called with the number of applied versions newer
	// than the code knows.
	SchemaAhead func(delta int)
}

// erasureFenceSchemaVersion adds the notes clock stamp and the session
// erasure generation column.
const erasureFenceSchemaVersion = 13

// runtimeSchemaVersion adds cleanup records and eviction retry state.
const runtimeSchemaVersion = 14

// DB is the connection surface every store in this package is built from.
type DB struct {
	pool          *pgxpool.Pool
	schema        string
	region        string
	clock         func() time.Time
	checkpointTTL time.Duration
	autoMigrate   bool
	tel           Telemetry
	// schemaVersion is the applied migration version read at open. The
	// notice SQL branches on it, so a store opened before an expand
	// migration keeps using the row shape it was built for.
	schemaVersion int64
}

// Option configures New.
type Option func(*dbConfig)

type dbConfig struct {
	schema        string
	region        string
	clock         func() time.Time
	checkpointTTL time.Duration
	autoMigrate   bool
	tel           Telemetry
	poolConfig    *pgxpool.Config
}

// WithSchema moves every table into the named schema. Two stacks on one
// database with different schemas see disjoint data.
func WithSchema(name string) Option {
	return func(c *dbConfig) { c.schema = name }
}

// WithRegion names the region where the stores keep their data.
func WithRegion(region string) Option {
	return func(c *dbConfig) { c.region = region }
}

// WithAutoMigrate applies pending migrations at New. Development only: the
// stack builder must refuse it when the environment is production.
func WithAutoMigrate() Option {
	return func(c *dbConfig) { c.autoMigrate = true }
}

// WithClock replaces the store clock.
func WithClock(now func() time.Time) Option {
	return func(c *dbConfig) { c.clock = now }
}

// WithCheckpointTTL gives checkpoints without an explicit expiry a finite
// lifetime measured from store time at Put. Zero keeps them unexpired; a
// negative policy is refused before anything is written.
func WithCheckpointTTL(d time.Duration) Option {
	return func(c *dbConfig) { c.checkpointTTL = d }
}

// WithTelemetry wires the adapter's log and metric surface.
func WithTelemetry(t Telemetry) Option {
	return func(c *dbConfig) { c.tel = t }
}

// WithPool hands the adapter a prepared pgxpool config; the adapter applies
// its own AfterConnect search_path on top of it.
func WithPool(cfg *pgxpool.Config) Option {
	return func(c *dbConfig) { c.poolConfig = cfg }
}

// AutoMigrateEnabled reports whether the stack was built with
// WithAutoMigrate, so a production builder can refuse the stack.
func (db *DB) AutoMigrateEnabled() bool { return db.autoMigrate }

// Schema names the schema every store table lives in.
func (db *DB) Schema() string { return db.schema }

// Pool exposes the underlying pool for a caller that runs its own SQL
// beside the stores.
func (db *DB) Pool() *pgxpool.Pool { return db.pool }

// Close releases the pool.
func (db *DB) Close() { db.pool.Close() }

// now returns the store instant. The WithClock override wins for tests;
// otherwise clock_timestamp is read through q, so a caller inside a
// transaction stamps and compares one consistent database instant instead
// of the local process clock.
func (db *DB) now(ctx context.Context, q executor) (time.Time, error) {
	if db.clock != nil {
		return db.clock(), nil
	}
	var t time.Time
	if err := q.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&t); err != nil {
		return time.Time{}, fmt.Errorf("read store time: %w", err)
	}
	return t, nil
}

// clockExpr returns the SQL expression carrying the store instant at
// placeholder n and the bind value for it. The WithClock override binds its
// instant; without an override the expression evaluates clock_timestamp()
// inside the statement, so ownership and staleness decisions never read
// the Go process clock.
func (db *DB) clockExpr(n int) (string, []any) {
	if db.clock != nil {
		return fmt.Sprintf("$%d::timestamptz", n), []any{db.clock()}
	}
	return "clock_timestamp()", nil
}

// Begin opens the caller-owned transaction a tool joins its own write to
// its journal completion in.
func (db *DB) Begin(ctx context.Context) (pgx.Tx, error) {
	return db.pool.Begin(ctx)
}

// New opens the pool, pins the search_path, and checks the applied schema
// version before any store query runs. A database below MinSchema fails
// with types.ErrSchemaTooOld; a database newer than the embedded
// migrations warns through gohan.postgres.schema_ahead and builds.
func New(ctx context.Context, dsn string, opts ...Option) (*DB, error) {
	c := dbConfig{schema: DefaultSchema}
	for _, o := range opts {
		o(&c)
	}
	poolCfg := c.poolConfig
	if poolCfg == nil {
		var err error
		poolCfg, err = pgxpool.ParseConfig(dsn)
		if err != nil {
			return nil, fmt.Errorf("postgres: parse dsn: %w", err)
		}
	}
	schema := c.schema
	poolCfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET search_path TO "+quoteIdent(schema)+", public")
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	db := &DB{pool: pool, schema: schema, region: c.region, clock: c.clock, checkpointTTL: c.checkpointTTL, autoMigrate: c.autoMigrate, tel: c.tel}
	if c.autoMigrate {
		if _, err := Migrate(ctx, pool, MigrateOptions{Schema: schema}); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := db.checkVersion(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (db *DB) checkVersion(ctx context.Context) error {
	v, ok, err := appliedVersion(ctx, db.pool, db.schema)
	if err != nil {
		return err
	}
	db.schemaVersion = v
	if !ok || v < MinSchema {
		return fmt.Errorf("postgres: schema %s: %w", db.schema, types.ErrSchemaTooOld)
	}
	if ahead := v - headVersion; ahead > 0 {
		if db.tel.Logger != nil {
			db.tel.Logger.Warn("postgres schema is newer than this release", "metric", "gohan.postgres.schema_ahead", "ahead", ahead, "schema", db.schema)
		}
		if db.tel.SchemaAhead != nil {
			db.tel.SchemaAhead(int(ahead))
		}
	}
	return nil
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
