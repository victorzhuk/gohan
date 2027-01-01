package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Journal records tool calls so a retried call replays the recorded result
// instead of re-executing.
type Journal struct {
	db      *DB
	schemas *stores.SchemaRegistry
	ttl     time.Duration
}

// JournalOption configures NewJournal.
type JournalOption func(*Journal)

// WithJournalTTL overrides the replay window.
func WithJournalTTL(ttl time.Duration) JournalOption {
	return func(s *Journal) { s.ttl = ttl }
}

// NewJournal builds the journal store on db.
func NewJournal(db *DB, opts ...JournalOption) *Journal {
	j := &Journal{db: db, schemas: stores.NewSchemaRegistry(), ttl: stores.DefaultJournalTTL}
	for _, opt := range opts {
		opt(j)
	}
	return j
}

// Reserve pins the call key to a reserved entry, or returns the live entry
// a retry reuses. A fresh call key serialises concurrent reservations on a
// per-key advisory transaction lock before the insert, so exactly one
// caller sees created=true.
// A fingerprint mismatch on a live entry is refused with
// stores.ErrJournalFingerprintMismatch; an expired entry is replaced.
func (j *Journal) Reserve(ctx context.Context, k types.CallKey, tool string, fp stores.Fingerprint, args json.RawMessage) (stores.Entry, bool, error) {
	tx, err := j.db.pool.Begin(ctx)
	if err != nil {
		return stores.Entry{}, false, fmt.Errorf("journal reserve: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	entry, created, err := reserveOnTx(ctx, txConn{tx}, j.db, j.schemas, k, tool, fp, args, j.ttl)
	if err != nil {
		return stores.Entry{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.Entry{}, false, fmt.Errorf("journal reserve: %w", err)
	}
	return entry, created, nil
}

// ReserveTx is the transaction-taking variant of Reserve: the caller-owned
// transaction carries the reservation and the tool's own write to one
// commit. It shares the advisory-lock statement path with Reserve, so both
// entry points stay atomic inside a caller transaction.
func (j *Journal) ReserveTx(ctx context.Context, tx pgx.Tx, k types.CallKey, tool string, fp stores.Fingerprint, args json.RawMessage) (stores.Entry, bool, error) {
	return reserveOnTx(ctx, txConn{tx}, j.db, j.schemas, k, tool, fp, args, j.ttl)
}

// Complete records the result on the pool. The entry must be live and
// unsettled — Reserved, or Completed with an Unknown outcome — else
// stores.ErrJournalCompleteMissed.
func (j *Journal) Complete(ctx context.Context, k types.CallKey, res types.ToolResult) error {
	return j.completePool(ctx, k, res, stores.ModelCompletion{})
}

// CompleteModel records the result and the model step's extended fields.
func (j *Journal) CompleteModel(ctx context.Context, k types.CallKey, res types.ToolResult, mc stores.ModelCompletion) error {
	return j.completePool(ctx, k, res, mc)
}

// CompleteTx records the result on the caller-owned transaction tx. It
// shares one guarded statement path with Complete and never commits: the
// caller owns the transaction, so a tool's own row and the journal entry
// reach one commit or neither survives.
func (j *Journal) CompleteTx(ctx context.Context, tx pgx.Tx, k types.CallKey, res types.ToolResult) error {
	_, err := completeOnTx(ctx, j.db, txConn{tx}, j.schemas, k, res, stores.ModelCompletion{}, j.ttl)
	return err
}

// CompleteModelTx is the transaction-taking variant of CompleteModel: a
// model step's extended entry fields and a caller write commit together.
func (j *Journal) CompleteModelTx(ctx context.Context, tx pgx.Tx, k types.CallKey, res types.ToolResult, mc stores.ModelCompletion) error {
	_, err := completeOnTx(ctx, j.db, txConn{tx}, j.schemas, k, res, mc, j.ttl)
	return err
}

func (j *Journal) completePool(ctx context.Context, k types.CallKey, res types.ToolResult, mc stores.ModelCompletion) error {
	tx, err := j.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("journal complete: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if _, err := completeOnTx(ctx, j.db, txConn{tx}, j.schemas, k, res, mc, j.ttl); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("journal complete: %w", err)
	}
	return nil
}

// ByFingerprint lists the session's non-expired entries for a fingerprint,
// newest first.
func (j *Journal) ByFingerprint(ctx context.Context, sessionID string, fp stores.Fingerprint) ([]stores.Entry, error) {
	now, err := j.db.now(ctx, poolConn{j.db.pool})
	if err != nil {
		return nil, fmt.Errorf("journal list: %w", err)
	}
	return j.list(ctx, `SELECT payload FROM journal_record WHERE session_id = $1 AND fingerprint = $2 AND expires_at > $3 ORDER BY at DESC`, sessionID, string(fp), now)
}

// Unknown lists the reserved and provisionally unknown entries whose outcome
// the process never settled, so a crash window is visible per session.
func (j *Journal) Unknown(ctx context.Context, sessionID string) ([]stores.Entry, error) {
	now, err := j.db.now(ctx, poolConn{j.db.pool})
	if err != nil {
		return nil, fmt.Errorf("journal list: %w", err)
	}
	unknownOutcome := fmt.Sprint(int(types.Unknown))
	return j.list(ctx,
		`SELECT payload FROM journal_record WHERE session_id = $1
		   AND (state = 0 OR (state = 1 AND result->>'Outcome' = $3))
		   AND expires_at > $2 ORDER BY at`,
		sessionID, now, unknownOutcome)
}

func (j *Journal) list(ctx context.Context, sql string, args ...any) ([]stores.Entry, error) {
	rows, err := j.db.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("journal list: %w", err)
	}
	defer rows.Close()
	var out []stores.Entry
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("journal list: %w", err)
		}
		e, err := decodeEntry(ctx, j.schemas, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// executor is the SQL surface shared by the pool and a caller-owned
// transaction, so the guarded statements run unchanged on either.
type executor interface {
	Exec(ctx context.Context, sql string, args ...any) (commandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type commandTag interface {
	RowsAffected() int64
}

type poolConn struct{ pool *pgxpool.Pool }

type txConn struct{ tx pgx.Tx }

func (c poolConn) Exec(ctx context.Context, sql string, args ...any) (commandTag, error) {
	return c.pool.Exec(ctx, sql, args...)
}

func (c poolConn) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return c.pool.QueryRow(ctx, sql, args...)
}

func (c txConn) Exec(ctx context.Context, sql string, args ...any) (commandTag, error) {
	return c.tx.Exec(ctx, sql, args...)
}

func (c txConn) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return c.tx.QueryRow(ctx, sql, args...)
}

func (c poolConn) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return c.pool.Query(ctx, sql, args...)
}

func (c txConn) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return c.tx.Query(ctx, sql, args...)
}

// reader is the read surface the transaction-aware paths use: one statement
// runs unchanged on the caller's transaction or on the pool.
type reader interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// txCtxKey carries the transaction a read context is bound to.
type txCtxKey struct{}

// withTx binds a read context to a transaction: retention predicates run
// inside the eviction transaction and read session, run and checkpoint rows
// through it, so one pool connection serves the whole pass.
func withTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txCtxKey{}, tx)
}

// readerOf returns the transaction the context carries, or the pool.
func readerOf(ctx context.Context, pool *pgxpool.Pool) reader {
	if tx, ok := ctx.Value(txCtxKey{}).(pgx.Tx); ok {
		return txConn{tx}
	}
	return poolConn{pool}
}

func encodeEntry(e stores.Entry) ([]byte, error) {
	payload, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("encode Entry: %w", err)
	}
	raw, err := json.Marshal(stores.RecordEnvelope{Shape: "Entry", SchemaVersion: int(stores.CurrentSchemaVersion), Payload: payload})
	if err != nil {
		return nil, fmt.Errorf("encode Entry envelope: %w", err)
	}
	return raw, nil
}

func decodeEntry(ctx context.Context, reg *stores.SchemaRegistry, raw []byte) (stores.Entry, error) {
	var env stores.RecordEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return stores.Entry{}, fmt.Errorf("decode Entry envelope: %w", err)
	}
	return stores.DecodeRecord[stores.Entry](ctx, reg, env)
}

// completeOnTx is the one guarded statement path Complete, CompleteTx,
// CompleteModel and CompleteModelTx share, so the guards cannot diverge.
// The store instant is read alongside the locked row: the statement's
// clock_timestamp guards the expiry and stamps the entry unless WithClock
// overrides it, so no separate clock read runs.
func completeOnTx(ctx context.Context, db *DB, q executor, reg *stores.SchemaRegistry, k types.CallKey, res types.ToolResult, mc stores.ModelCompletion, ttl time.Duration) (stores.Entry, error) {
	unknownOutcome := fmt.Sprint(int(types.Unknown))
	tsExpr, tsArgs := db.clockExpr(4)
	var raw []byte
	var at time.Time
	err := q.QueryRow(ctx, `
SELECT payload, `+tsExpr+` FROM journal_record
WHERE session_id = $1 AND call_id = $2
  AND (state = 0 OR (state = 1 AND result->>'Outcome' = $3))
  AND expires_at > `+tsExpr+`
FOR UPDATE`, append([]any{k.SessionID, k.CallID, unknownOutcome}, tsArgs...)...).Scan(&raw, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Entry{}, stores.ErrJournalCompleteMissed
	}
	if err != nil {
		return stores.Entry{}, fmt.Errorf("journal complete: %w", err)
	}
	entry, err := decodeEntry(ctx, reg, raw)
	if err != nil {
		return stores.Entry{}, err
	}
	entry.State = stores.Completed
	entry.Result = res
	entry.Attempts = mc.Attempts
	entry.Endpoint = mc.Endpoint
	entry.Finish = mc.Finish
	entry.At = at
	encoded, err := encodeEntry(entry)
	if err != nil {
		return stores.Entry{}, err
	}
	tag, err := q.Exec(ctx, `
UPDATE journal_record
SET state = 1, result = $3, at = $4, attempts = $5, endpoint = $6, payload = $7
WHERE session_id = $1 AND call_id = $2
  AND (state = 0 OR (state = 1 AND result->>'Outcome' = $8))`,
		k.SessionID, k.CallID, res, at, mc.Attempts, mc.Endpoint, encoded, unknownOutcome)
	if err != nil {
		return stores.Entry{}, fmt.Errorf("journal complete: %w", mapPartitionErr(err))
	}
	if tag.RowsAffected() == 0 {
		return stores.Entry{}, stores.ErrJournalCompleteMissed
	}
	return entry, nil
}

func reserveOnTx(ctx context.Context, q executor, db *DB, reg *stores.SchemaRegistry, k types.CallKey, tool string, fp stores.Fingerprint, args json.RawMessage, ttl time.Duration) (stores.Entry, bool, error) {
	// The exactly-once point is an advisory transaction lock: the
	// partitioned journal has no (session_id, call_id) unique index, so
	// concurrent first reservations serialise on the lock, the loser
	// sees the winner's committed row and no duplicate insert occurs.
	if _, err := q.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('gohan:journal:' || $1 || ':' || $2))`,
		k.SessionID, k.CallID); err != nil {
		return stores.Entry{}, false, fmt.Errorf("journal reserve: %w", err)
	}
	// The statement reads store time after the advisory lock and locks any
	// existing row in the same round trip.
	tsExpr, tsArgs := db.clockExpr(3)
	var now, expiresAt time.Time
	var raw []byte
	err := q.QueryRow(ctx, `
SELECT `+tsExpr+`,
       coalesce((SELECT payload FROM journal_record WHERE session_id = $1 AND call_id = $2 FOR UPDATE), ''::bytea),
       coalesce((SELECT expires_at FROM journal_record WHERE session_id = $1 AND call_id = $2), 'epoch'::timestamptz)`,
		append([]any{k.SessionID, k.CallID}, tsArgs...)...).Scan(&now, &raw, &expiresAt)
	if err != nil {
		return stores.Entry{}, false, fmt.Errorf("journal reserve: %w", err)
	}
	if len(raw) == 0 {
		fresh := stores.Entry{
			State:       stores.Reserved,
			Fingerprint: fp,
			Tool:        tool,
			Key:         k.CallID,
			Args:        append(json.RawMessage(nil), args...),
			At:          now,
		}
		encoded, err := encodeEntry(fresh)
		if err != nil {
			return stores.Entry{}, false, err
		}
		if _, err := q.Exec(ctx, `
INSERT INTO journal_record
    (session_id, call_id, state, fingerprint, tool, args, at, expires_at, payload)
VALUES ($1, $2, 0, $3, $4, $5, $6, $7, $8)`,
			k.SessionID, k.CallID, string(fp), tool, args, now, now.Add(ttl), encoded); err != nil {
			return stores.Entry{}, false, fmt.Errorf("journal reserve: %w", mapPartitionErr(err))
		}
		return fresh, true, nil
	}
	entry, err := decodeEntry(ctx, reg, raw)
	if err != nil {
		return stores.Entry{}, false, err
	}
	if entry.State == stores.Completed && now.Before(expiresAt) {
		if entry.Fingerprint != fp {
			return stores.Entry{}, false, stores.ErrJournalFingerprintMismatch
		}
		return entry, false, nil
	}
	if entry.State == stores.Reserved && now.Before(expiresAt) {
		if entry.Fingerprint != fp {
			return stores.Entry{}, false, stores.ErrJournalFingerprintMismatch
		}
		return entry, false, nil
	}
	fresh := stores.Entry{
		State:       stores.Reserved,
		Fingerprint: fp,
		Tool:        tool,
		Key:         k.CallID,
		Args:        append(json.RawMessage(nil), args...),
		At:          now,
	}
	encoded, err := encodeEntry(fresh)
	if err != nil {
		return stores.Entry{}, false, err
	}
	tag, err := q.Exec(ctx, `
UPDATE journal_record
SET state = 0, fingerprint = $3, tool = $4, args = $5, result = NULL,
    at = $6, attempts = 0, endpoint = '', expires_at = $7, payload = $8
WHERE session_id = $1 AND call_id = $2`,
		k.SessionID, k.CallID, string(fp), tool, args, now, now.Add(ttl), encoded)
	if err != nil {
		return stores.Entry{}, false, fmt.Errorf("journal reserve: %w", mapPartitionErr(err))
	}
	if tag.RowsAffected() == 0 {
		return stores.Entry{}, false, stores.ErrJournalCompleteMissed
	}
	return fresh, true, nil
}
