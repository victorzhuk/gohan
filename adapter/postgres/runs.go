package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Runs persists run rows, store-clock leases, the signal mailbox and the
// notice outbox on Postgres. RunForSession is the per-session lookup the
// lifecycle lane's Conversation.ActiveRun consumes; this store's lookup
// acceptance precedes that lane's cross-pod acceptance.
type Runs struct {
	db    *DB
	reg   *stores.SchemaRegistry
	info  stores.RunInfoSource
	notic *noticeOutbox
}

// RunOption configures NewRuns.
type RunOption func(*Runs)

// WithRunInfo injects the run info extractor used to scope an operation id
// to its tenant and to stamp the notice tenant.
func WithRunInfo(src stores.RunInfoSource) RunOption {
	return func(s *Runs) { s.info = src }
}

// NewRuns builds the runs store on db. Without WithRunInfo the store
// resolves the run info from ctx, so an unwired store can never stamp
// every run row, operation id and notice with an empty tenant.
func NewRuns(db *DB, opts ...RunOption) *Runs {
	s := &Runs{db: db, reg: stores.NewSchemaRegistry(), notic: &noticeOutbox{db: db}}
	for _, o := range opts {
		o(s)
	}
	if s.info == nil {
		s.info = types.RunInfoFrom
	}
	return s
}

func (s *Runs) tenant(ctx context.Context) string {
	if s.info == nil {
		return ""
	}
	ri, _ := s.info(ctx)
	return ri.Principal.Tenant
}

type runRow struct {
	runID       string
	sessionID   string
	tenant      string
	operationID *string
	state       stores.RunState
	seq         int64
	resultRef   string
	payload     []byte
	startedAt   time.Time
	heartbeatAt time.Time
	generation  uint64
	leaseExpiry *time.Time
	token       *string
	reason      string
}

const runColumns = `run_id, session_id, tenant, operation_id, state, seq, result_ref, payload, started_at, heartbeat_at, generation, lease_expires, resume_token, suspend_reason`

func scanRunRow(row pgx.Row) (*runRow, error) {
	var r runRow
	err := row.Scan(&r.runID, &r.sessionID, &r.tenant, &r.operationID, &r.state, &r.seq, &r.resultRef, &r.payload, &r.startedAt, &r.heartbeatAt, &r.generation, &r.leaseExpiry, &r.token, &r.reason)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func scanRunRows(rows pgx.Rows) ([]*runRow, error) {
	defer rows.Close()
	var out []*runRow
	for rows.Next() {
		r, err := scanRunRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Runs) decode(ctx context.Context, r *runRow) (stores.Run, error) {
	run, err := decode[stores.Run](ctx, s.reg, r.payload)
	if err != nil {
		return stores.Run{}, err
	}
	run.Uncertain = append([]types.CallKey(nil), run.Uncertain...)
	run.Pending = append([]types.ToolUse(nil), run.Pending...)
	return run, nil
}

func (s *Runs) encode(ctx context.Context, run stores.Run) ([]byte, error) {
	raw, err := encodeRecord("Run", run)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// scanRunRowStamp scans the run columns plus the statement's trailing
// store-instant column, so the caller reads one clock evaluation with the
// locked row instead of querying the clock separately.
func scanRunRowStamp(row pgx.Row) (*runRow, time.Time, error) {
	var r runRow
	var now time.Time
	err := row.Scan(&r.runID, &r.sessionID, &r.tenant, &r.operationID, &r.state, &r.seq, &r.resultRef, &r.payload, &r.startedAt, &r.heartbeatAt, &r.generation, &r.leaseExpiry, &r.token, &r.reason, &now)
	if err != nil {
		return nil, time.Time{}, err
	}
	return &r, now, nil
}

func (r *runRow) expiredAt(now time.Time) bool {
	return r.leaseExpiry != nil && !now.Before(*r.leaseExpiry)
}

func (r *runRow) active(now time.Time) bool {
	switch r.state {
	case stores.Running, stores.Resuming:
		return !r.expiredAt(now)
	default:
		return false
	}
}

func runNotFound(id, kind string) error {
	return fmt.Errorf("%w: %s %s", stores.ErrRunNotFound, kind, id)
}

func runNotActive(id string) error {
	return fmt.Errorf("%w: run %s", types.ErrRunNotActive, id)
}

func (s *Runs) held(r *runRow, l stores.Lease, now time.Time) error {
	if l.Generation == 0 || r.generation != l.Generation || r.leaseExpiry == nil || r.expiredAt(now) {
		return runNotActive(r.runID)
	}
	return nil
}

// nextGeneration mints the next lease generation from the counter row; a
// generation never repeats across restarts.
func nextGeneration(ctx context.Context, q executor) (uint64, error) {
	var generation uint64
	err := q.QueryRow(ctx, `UPDATE run_counter SET generation = generation + 1 WHERE id = 1 RETURNING generation`).Scan(&generation)
	if err != nil {
		return 0, fmt.Errorf("mint lease generation: %w", err)
	}
	return generation, nil
}

func lockSession(ctx context.Context, q executor, sessionID string) error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, sessionID); err != nil {
		return fmt.Errorf("lock session %s: %w", sessionID, err)
	}
	return nil
}

// operationLockKey encodes (tenant, operation_id) as a length-prefixed
// tuple so no tenant and operation id pair from a different split hashes to
// the same key.
func operationLockKey(tenant, operationID string) string {
	return strconv.Itoa(len(tenant)) + ":" + tenant + strconv.Itoa(len(operationID)) + ":" + operationID
}

// lockOperation takes the transaction advisory lock that serialises Start
// calls racing one tenant-scoped operation id across sessions. Every Start
// path takes it before the session lock, so the fixed order prevents
// deadlock.
func lockOperation(ctx context.Context, q executor, tenant, operationID string) error {
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, operationLockKey(tenant, operationID)); err != nil {
		return fmt.Errorf("lock operation %s: %w", operationID, err)
	}
	return nil
}

// sessionOf reads the owning session of a run without locking, so the
// caller can take the session advisory lock before the run row lock.
func (s *Runs) sessionOf(ctx context.Context, q executor, runID string) (string, error) {
	var sessionID string
	err := q.QueryRow(ctx, `SELECT session_id FROM run_record WHERE run_id = $1`, runID).Scan(&sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", runNotFound(runID, "run")
	}
	if err != nil {
		return "", fmt.Errorf("run %s: %w", runID, err)
	}
	return sessionID, nil
}

// liveSessionOwner names any run of the session whose Running or Resuming
// lease is still live; an empty name means the session is free. The
// predicate ignores started_at order, so an older reclaimed or resumed run
// blocks a newer acquisition the same way a newer owner does. The instant
// is evaluated inside the statement unless WithClock overrides it. Callers
// hold the session advisory lock, so the answer stays stable until they
// commit.
func (s *Runs) liveSessionOwner(ctx context.Context, q executor, sessionID string) (string, error) {
	tsExpr, tsArgs := s.db.clockExpr(4)
	var liveID string
	err := q.QueryRow(ctx,
		`SELECT run_id FROM run_record
		 WHERE session_id = $1 AND state IN ($2, $3) AND lease_expires IS NOT NULL AND lease_expires > `+tsExpr+`
		 LIMIT 1`,
		append([]any{sessionID, stores.Running, stores.Resuming}, tsArgs...)...).Scan(&liveID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("live run for session %s: %w", sessionID, err)
	}
	return liveID, nil
}

// Start records a new run and mints its lease. A live lease on the session
// refuses with types.ErrRunActive; a recorded operation id refuses with
// stores.OperationExistsError naming the recorded run. For a non-empty
// OperationID the operation lock is taken before the session lock and the
// duplicate lookup runs only under it, so run_record_operation stays the
// uniqueness authority and a cross-session race never surfaces a raw
// unique-violation.
func (s *Runs) Start(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	tenant := s.tenant(ctx)
	if r.OperationID != "" {
		if err := lockOperation(ctx, txConn{tx}, tenant, r.OperationID); err != nil {
			return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
		}
	}
	if err := lockSession(ctx, txConn{tx}, r.SessionID); err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	if s.db.schemaVersion >= 11 {
		var erased bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM run_erased WHERE run_id = $1)`, r.RunID).Scan(&erased); err != nil {
			return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
		}
		if erased {
			return stores.Lease{}, fmt.Errorf("%w: run %s awaits erasure cleanup", stores.ErrRunIDExists, r.RunID)
		}
	}
	if s.db.schemaVersion >= runtimeSchemaVersion {
		var evicting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM run_eviction WHERE run_id = $1)`, r.RunID).Scan(&evicting); err != nil {
			return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
		}
		if evicting {
			return stores.Lease{}, fmt.Errorf("%w: run %s awaits eviction cleanup", stores.ErrRunIDExists, r.RunID)
		}
	}
	var existingSession string
	err = tx.QueryRow(ctx, `SELECT session_id FROM run_record WHERE run_id = $1`, r.RunID).Scan(&existingSession)
	switch {
	case err == nil:
		if existingSession != r.SessionID {
			return stores.Lease{}, fmt.Errorf("%w: run %s", stores.ErrRunIDExists, r.RunID)
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	if r.OperationID != "" {
		var recorded string
		err := tx.QueryRow(ctx, `SELECT run_id FROM run_record WHERE tenant = $1 AND operation_id = $2`, tenant, r.OperationID).Scan(&recorded)
		switch {
		case err == nil:
			return stores.Lease{}, stores.OperationExistsError{RunID: recorded}
		case !errors.Is(err, pgx.ErrNoRows):
			return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
		}
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	owner, err := s.liveSessionOwner(ctx, txConn{tx}, r.SessionID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	if owner != "" {
		return stores.Lease{}, fmt.Errorf("%w: run %s", types.ErrRunActive, owner)
	}

	generation, err := nextGeneration(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	r.State = stores.Running
	r.StartedAt = now
	r.Heartbeat = now
	expires := now.Add(ttl)
	payload, err := s.encode(ctx, r)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	var opID *string
	if r.OperationID != "" {
		opID = &r.OperationID
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO run_record (run_id, session_id, tenant, operation_id, state, seq, result_ref, payload, started_at, heartbeat_at, generation, lease_expires)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		 ON CONFLICT (run_id) DO UPDATE SET
			tenant = EXCLUDED.tenant, operation_id = EXCLUDED.operation_id, state = EXCLUDED.state,
			seq = EXCLUDED.seq, result_ref = EXCLUDED.result_ref, payload = EXCLUDED.payload,
			started_at = EXCLUDED.started_at, heartbeat_at = EXCLUDED.heartbeat_at,
			generation = EXCLUDED.generation, lease_expires = EXCLUDED.lease_expires,
			resume_token = NULL, suspend_reason = ''`,
		r.RunID, r.SessionID, tenant, opID, r.State, r.Seq, r.ResultRef, payload, r.StartedAt, r.Heartbeat, generation, expires); err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.Lease{}, fmt.Errorf("start run %s: %w", r.RunID, err)
	}
	return stores.Lease{RunID: r.RunID, Generation: generation, Expires: expires}, nil
}

// Heartbeat refreshes the lease by store time; an expired or foreign lease
// refuses the refresh. The session advisory lock precedes the run row
// lock, matching Start's order, so a renewal cannot extend a lease past a
// concurrent admission decision for the same session.
func (s *Runs) Heartbeat(ctx context.Context, l stores.Lease) (stores.Lease, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat run %s: %w", l.RunID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	sessionID, err := s.sessionOf(ctx, txConn{tx}, l.RunID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat run %s: %w", l.RunID, err)
	}
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat run %s: %w", l.RunID, err)
	}
	tsExpr, tsArgs := s.db.clockExpr(2)
	r, now, err := scanRunRowStamp(tx.QueryRow(ctx,
		`SELECT `+runColumns+`, `+tsExpr+` FROM run_record WHERE run_id = $1 FOR UPDATE`,
		append([]any{l.RunID}, tsArgs...)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Lease{}, runNotFound(l.RunID, "run")
	}
	if err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat run %s: %w", l.RunID, err)
	}
	if err := s.held(r, l, now); err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat: %w", err)
	}
	ttl := r.leaseExpiry.Sub(r.heartbeatAt)
	if ttl <= 0 {
		ttl = stores.LeaseTTL
	}
	expires, err := s.renew(ctx, tx, r, now, ttl)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat run %s: %w", l.RunID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.Lease{}, fmt.Errorf("heartbeat run %s: %w", l.RunID, err)
	}
	return stores.Lease{RunID: l.RunID, Generation: l.Generation, Expires: expires}, nil
}

func (s *Runs) persist(ctx context.Context, tx pgx.Tx, r *runRow) error {
	if _, err := tx.Exec(ctx,
		`UPDATE run_record SET state = $1, seq = $2, result_ref = $3, payload = $4, heartbeat_at = $5, generation = $6, lease_expires = $7, resume_token = $8, suspend_reason = $9 WHERE run_id = $10`,
		r.state, r.seq, r.resultRef, r.payload, r.heartbeatAt, r.generation, r.leaseExpiry, r.token, r.reason, r.runID); err != nil {
		return err
	}
	return nil
}

// renew persists one lease renewal inside tx: the decoded run takes the
// row's state and the store instant as its heartbeat, and the row takes the
// heartbeat instant and the new expiry. It never commits: the caller owns
// the transaction end and has already applied its state, token and
// generation guards to the row.
func (s *Runs) renew(ctx context.Context, tx pgx.Tx, r *runRow, now time.Time, ttl time.Duration) (time.Time, error) {
	run, err := s.decode(ctx, r)
	if err != nil {
		return time.Time{}, err
	}
	run.State = r.state
	run.Heartbeat = now
	expires := now.Add(ttl)
	r.heartbeatAt = now
	r.leaseExpiry = &expires
	if r.payload, err = s.encode(ctx, run); err != nil {
		return time.Time{}, err
	}
	if err := s.persist(ctx, tx, r); err != nil {
		return time.Time{}, err
	}
	return expires, nil
}

// ByOperation returns the run recorded for the tenant and operation id;
// the mapping survives Finish.
func (s *Runs) ByOperation(ctx context.Context, tenant, operationID string) (stores.Run, error) {
	r, err := scanRunRow(s.db.pool.QueryRow(ctx,
		`SELECT `+runColumns+` FROM run_record WHERE tenant = $1 AND operation_id = $2`, tenant, operationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Run{}, runNotFound(operationID, "operation")
	}
	if err != nil {
		return stores.Run{}, fmt.Errorf("run for operation %s: %w", operationID, err)
	}
	return s.decode(ctx, r)
}

// ByID returns the run with the given id in any state.
func (s *Runs) ByID(ctx context.Context, runID string) (stores.Run, error) {
	r, err := scanRunRow(s.db.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM run_record WHERE run_id = $1`, runID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Run{}, runNotFound(runID, "run")
	}
	if err != nil {
		return stores.Run{}, fmt.Errorf("run %s: %w", runID, err)
	}
	return s.decode(ctx, r)
}

// Resuming takes a fresh lease on a suspended run and marks it Resuming, so
// a crash after this point leaves a stale Resuming run Stale lists. The
// session advisory lock precedes the run row lock and a live run in the
// same session refuses the resume without changing either row.
func (s *Runs) Resuming(ctx context.Context, runID string, ttl time.Duration) (stores.Lease, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	sessionID, err := s.sessionOf(ctx, txConn{tx}, runID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	r, err := scanRunRow(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM run_record WHERE run_id = $1 FOR UPDATE`, runID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Lease{}, runNotFound(runID, "run")
	}
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	if r.state != stores.Suspended {
		return stores.Lease{}, runNotActive(runID)
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	owner, err := s.liveSessionOwner(ctx, txConn{tx}, sessionID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	if owner != "" {
		return stores.Lease{}, fmt.Errorf("%w: run %s", types.ErrRunActive, owner)
	}
	generation, err := nextGeneration(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	r.state = stores.Resuming
	r.generation = generation
	expires, err := s.renew(ctx, tx, r, now, ttl)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.Lease{}, fmt.Errorf("resume run %s: %w", runID, err)
	}
	return stores.Lease{RunID: runID, Generation: generation, Expires: expires}, nil
}

// SuspensionToken returns the token the suspended run currently waits on;
// a run that is not suspended or carries no token reports
// types.ErrTokenMismatch.
func (s *Runs) SuspensionToken(ctx context.Context, runID string) (types.ResumeToken, error) {
	r, err := scanRunRow(s.db.pool.QueryRow(ctx, `SELECT `+runColumns+` FROM run_record WHERE run_id = $1`, runID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", runNotFound(runID, "run")
	}
	if err != nil {
		return "", fmt.Errorf("suspension token run %s: %w", runID, err)
	}
	if r.state != stores.Suspended || r.token == nil || *r.token == "" {
		return "", fmt.Errorf("%w: run %s", types.ErrTokenMismatch, runID)
	}
	return types.ResumeToken(*r.token), nil
}

// ResumingCheckpoint mints a resume lease only while the run is suspended
// on exactly t and no other run holds the session; the session advisory
// lock precedes the run row lock, matching Start's serialization order. A
// token mismatch refuses without touching the newer suspension.
func (s *Runs) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (stores.Lease, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	sessionID, err := s.sessionOf(ctx, txConn{tx}, runID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	r, err := scanRunRow(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM run_record WHERE run_id = $1 FOR UPDATE`, runID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Lease{}, runNotFound(runID, "run")
	}
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	if r.state != stores.Suspended {
		return stores.Lease{}, runNotActive(runID)
	}
	if r.token == nil || *r.token != string(t) {
		return stores.Lease{}, fmt.Errorf("%w: run %s", types.ErrTokenMismatch, runID)
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	owner, err := s.liveSessionOwner(ctx, txConn{tx}, sessionID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	if owner != "" {
		return stores.Lease{}, fmt.Errorf("%w: run %s", types.ErrRunActive, owner)
	}
	generation, err := nextGeneration(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	r.state = stores.Resuming
	r.generation = generation
	expires, err := s.renew(ctx, tx, r, now, ttl)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.Lease{}, fmt.Errorf("resume checkpoint %s: %w", runID, err)
	}
	return stores.Lease{RunID: runID, Generation: generation, Expires: expires}, nil
}

// Stale lists up to limit runs whose heartbeat is older than staleAfter by
// the store's clock, in heartbeat order with ties broken by run id,
// covering Running and Resuming. A limit of zero or less returns no runs.
func (s *Runs) Stale(ctx context.Context, staleAfter time.Duration, limit int) ([]stores.Run, error) {
	if limit <= 0 {
		return []stores.Run{}, nil
	}
	now, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return nil, fmt.Errorf("list stale runs: %w", err)
	}
	cutoff := now.Add(-staleAfter)
	rows, err := s.db.pool.Query(ctx,
		`SELECT `+runColumns+` FROM run_record WHERE state IN ($1, $2) AND heartbeat_at <= $3 ORDER BY heartbeat_at, run_id LIMIT $4`,
		stores.Running, stores.Resuming, cutoff, limit)
	if err != nil {
		return nil, fmt.Errorf("list stale runs: %w", err)
	}
	rs, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("list stale runs: %w", err)
	}
	return s.decodeAll(ctx, rs)
}

// Preempted lists up to limit suspended runs in heartbeat order with ties
// broken by run id whose stored suspension reason is Preempted, or whose
// reasonless legacy row is suspended on the checkpoint its resume token
// names when that checkpoint's payload proves Preempted; every other
// suspended reason stays out. The reason filter runs before the limit.
// A limit of zero or less returns no runs.
func (s *Runs) Preempted(ctx context.Context, limit int) ([]stores.Run, error) {
	if limit <= 0 {
		return []stores.Run{}, nil
	}
	rows, err := s.db.pool.Query(ctx,
		`SELECT `+runColumns+` FROM run_record WHERE state = $1 AND (
		    suspend_reason = $2
		    OR (suspend_reason = '' AND EXISTS (
		        SELECT 1 FROM checkpoint_record
		        WHERE checkpoint_record.token = run_record.resume_token
		          AND convert_from(checkpoint_record.payload, 'UTF8')::jsonb->'payload'->>'Reason' = $2))
		 ) ORDER BY heartbeat_at, run_id LIMIT $3`,
		stores.Suspended, string(types.Preempted), limit)
	if err != nil {
		return nil, fmt.Errorf("list preempted runs: %w", err)
	}
	rs, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("list preempted runs: %w", err)
	}
	return s.decodeAll(ctx, rs)
}

func (s *Runs) decodeAll(ctx context.Context, rs []*runRow) ([]stores.Run, error) {
	out := make([]stores.Run, 0, len(rs))
	for _, r := range rs {
		run, err := s.decode(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// Reclaim takes a fresh lease on a run Stale listed. Only an expired
// stored Running or Resuming row qualifies; a terminal or suspended run
// refuses without minting ownership. The session advisory lock precedes
// the run row lock and a live run in the same session refuses the
// reclaim, and the row lock plus the expiry recheck make exactly one
// concurrent reaper win.
func (s *Runs) Reclaim(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	sessionID, err := s.sessionOf(ctx, txConn{tx}, r.RunID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	row, err := scanRunRow(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM run_record WHERE run_id = $1 FOR UPDATE`, r.RunID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Lease{}, runNotFound(r.RunID, "run")
	}
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	switch row.state {
	case stores.Running, stores.Resuming:
	default:
		return stores.Lease{}, runNotActive(r.RunID)
	}
	if !row.expiredAt(now) {
		return stores.Lease{}, fmt.Errorf("%w: run %s lease is live", types.ErrRunNotActive, r.RunID)
	}
	owner, err := s.liveSessionOwner(ctx, txConn{tx}, sessionID)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	if owner != "" {
		return stores.Lease{}, fmt.Errorf("%w: run %s", types.ErrRunActive, owner)
	}
	generation, err := nextGeneration(ctx, txConn{tx})
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	row.generation = generation
	expires, err := s.renew(ctx, tx, row, now, ttl)
	if err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.Lease{}, fmt.Errorf("reclaim run %s: %w", r.RunID, err)
	}
	return stores.Lease{RunID: r.RunID, Generation: generation, Expires: expires}, nil
}

// SessionLease implements SessionLeaseProbe: the same live-lease predicate
// SessionLeaseActive answers, with an explicit error slot so the session
// store can tell "no live lease" from "the probe failed". Only a session
// without a live run maps to (false, nil); database and cancellation
// errors propagate.
func (s *Runs) SessionLease(ctx context.Context, sessionID string) (bool, error) {
	tsExpr, tsArgs := s.db.clockExpr(4)
	var liveID string
	err := s.db.pool.QueryRow(ctx,
		`SELECT run_id FROM run_record
		 WHERE session_id = $1 AND state IN ($2, $3) AND lease_expires IS NOT NULL AND lease_expires > `+tsExpr+`
		 LIMIT 1`,
		append([]any{sessionID, stores.Running, stores.Resuming}, tsArgs...)...).Scan(&liveID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("probe session %s lease: %w", sessionID, err)
	}
	return true, nil
}

// SessionLeaseActive answers whether the session currently holds a live
// run lease: any Running or Resuming row whose lease is unexpired,
// regardless of which run started first.
func (s *Runs) SessionLeaseActive(ctx context.Context, sessionID string) bool {
	live, _ := s.SessionLease(ctx, sessionID)
	return live
}

// Signal appends one mailbox entry for a running run; the bound and the
// state check hold inside the insert transaction.
func (s *Runs) Signal(ctx context.Context, runID string, sig stores.Signal) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("signal run %s: %w", runID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	var state stores.RunState
	err = tx.QueryRow(ctx, `SELECT state FROM run_record WHERE run_id = $1 FOR UPDATE`, runID).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) {
		return runNotFound(runID, "run")
	}
	if err != nil {
		return fmt.Errorf("signal run %s: %w", runID, err)
	}
	if state != stores.Running && (state != stores.Resuming || sig.Kind != stores.SignalCancel) {
		return runNotActive(runID)
	}
	var pending int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM run_signal WHERE run_id = $1`, runID).Scan(&pending); err != nil {
		return fmt.Errorf("signal run %s: %w", runID, err)
	}
	if pending >= stores.MaxPendingSignals {
		return fmt.Errorf("%w: run %s", types.ErrMailboxFull, runID)
	}
	tsExpr, tsArgs := s.db.clockExpr(4)
	if _, err := tx.Exec(ctx,
		`INSERT INTO run_signal (run_id, kind, message, at) VALUES ($1, $2, $3, `+tsExpr+`)`,
		append([]any{runID, sig.Kind, sig.Message}, tsArgs...)...); err != nil {
		return fmt.Errorf("signal run %s: %w", runID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("signal run %s: %w", runID, err)
	}
	return nil
}

// Drain returns and removes the run's pending signals in arrival order,
// ordered by the insert sequence rather than the stamped timestamp; only
// the current lease holder may drain.
func (s *Runs) Drain(ctx context.Context, l stores.Lease) ([]stores.Signal, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	r, err := scanRunRow(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM run_record WHERE run_id = $1 FOR UPDATE`, l.RunID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, runNotFound(l.RunID, "run")
	}
	if err != nil {
		return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
	}
	if err := s.held(r, l, now); err != nil {
		return nil, fmt.Errorf("drain: %w", err)
	}
	rows, err := tx.Query(ctx,
		`WITH picked AS (
		     DELETE FROM run_signal WHERE run_id = $1
		     RETURNING seq, kind, message, at
		 )
		 SELECT kind, message, at FROM picked ORDER BY seq`, l.RunID)
	if err != nil {
		return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
	}
	defer rows.Close()
	var out []stores.Signal
	for rows.Next() {
		var sig stores.Signal
		if err := rows.Scan(&sig.Kind, &sig.Message, &sig.At); err != nil {
			return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
		}
		out = append(out, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("drain run %s: %w", l.RunID, err)
	}
	return out, nil
}

// sessionRunFinder is the structural shape of core's optional per-session
// run lookup. The adapter asserts it without importing core.
type sessionRunFinder interface {
	RunForSession(ctx context.Context, sessionID string) (stores.Run, error)
}

var _ sessionRunFinder = (*Runs)(nil)

var _ stores.SessionLeaseProbe = (*Runs)(nil)

// RunForSession returns the session's most recent run whose state is
// Running or Resuming and whose non-null lease expires strictly after the
// store clock, or stores.ErrRunNotFound when no row is eligible. It is a
// plain pool read that lets the lifecycle lane's Conversation.ActiveRun
// reach a run another pod started; owner authorization stays with that
// lane, and Signal remains the cross-pod control handle.
func (s *Runs) RunForSession(ctx context.Context, sessionID string) (stores.Run, error) {
	now, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return stores.Run{}, fmt.Errorf("run for session %s: %w", sessionID, err)
	}
	r, err := scanRunRow(s.db.pool.QueryRow(ctx,
		`SELECT `+runColumns+` FROM run_record
		 WHERE session_id = $1 AND state IN ($2, $3) AND lease_expires IS NOT NULL AND lease_expires > $4
		 ORDER BY started_at DESC, run_id DESC LIMIT 1`,
		sessionID, stores.Running, stores.Resuming, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.Run{}, runNotFound(sessionID, "session")
	}
	if err != nil {
		return stores.Run{}, fmt.Errorf("run for session %s: %w", sessionID, err)
	}
	return s.decode(ctx, r)
}

// deleteRunDependents removes the runs, signals and notices of one session
// through q. The pool and transaction entries share it, so both paths run
// the same statements in the same order. With erasing, the removal also
// records every removed run id in run_erased, so a subject erasure replays
// the ids until the event log released them; an ordinary delete or purge
// records nothing.
func deleteRunDependents(ctx context.Context, q executor, sessionID string, erasing bool) error {
	if _, err := q.Exec(ctx,
		`DELETE FROM run_signal WHERE run_id IN (SELECT run_id FROM run_record WHERE session_id = $1)`, sessionID); err != nil {
		return fmt.Errorf("delete signals of session %s: %w", sessionID, err)
	}
	if _, err := q.Exec(ctx, `DELETE FROM run_notice WHERE session_id = $1`, sessionID); err != nil {
		return fmt.Errorf("delete notices of session %s: %w", sessionID, err)
	}
	if erasing {
		if _, err := q.Exec(ctx,
			`WITH removed AS (
				DELETE FROM run_record WHERE session_id = $1
				RETURNING run_id, session_id, tenant
			)
			INSERT INTO run_erased (run_id, session_id, tenant)
			SELECT run_id, session_id, tenant FROM removed
			ON CONFLICT (run_id) DO NOTHING`, sessionID); err != nil {
			return fmt.Errorf("erase runs of session %s: %w", sessionID, err)
		}
		return nil
	}
	if _, err := q.Exec(ctx, `DELETE FROM run_record WHERE session_id = $1`, sessionID); err != nil {
		return fmt.Errorf("delete runs of session %s: %w", sessionID, err)
	}
	return nil
}

// DeleteSessionDependents removes the runs, signals and notices of one
// session on the pool. The ordinary cascade records nothing.
func (s *Runs) DeleteSessionDependents(ctx context.Context, sessionID string) error {
	return deleteRunDependents(ctx, poolConn{s.db.pool}, sessionID, false)
}

// deleteSessionDependentsTx removes the runs, signals and notices of one
// session inside the caller's transaction, so the session delete commits
// or rolls back with them.
func (s *Runs) deleteSessionDependentsTx(ctx context.Context, tx pgx.Tx, sessionID string) error {
	return deleteRunDependents(ctx, txConn{tx}, sessionID, false)
}

// EraseSessionDependents removes the session's runs, signals and notices in
// one pool transaction and records every removed run id, so the erasure
// entry a session log runs for a subject erasure replays the ids until
// CompleteRunErasure clears the ones the event log released.
func (s *Runs) EraseSessionDependents(ctx context.Context, sessionID string) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("erase runs of session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := s.eraseSessionDependentsTx(ctx, tx, sessionID); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("erase runs of session %s: %w", sessionID, err)
	}
	return nil
}

// eraseSessionDependentsTx runs the recording cascade inside the session
// erasure's own transaction.
func (s *Runs) eraseSessionDependentsTx(ctx context.Context, tx pgx.Tx, sessionID string) error {
	return deleteRunDependents(ctx, txConn{tx}, sessionID, true)
}

// CompleteRunErasure clears the run-erasure record rows of the run ids one
// driver call released to the event log. Ids left out keep their row, so
// one batch finishing its own ids cannot clear the record another batch
// still owes.
func (s *Runs) CompleteRunErasure(ctx context.Context, runIDs []string) error {
	if len(runIDs) == 0 {
		return nil
	}
	if _, err := s.db.pool.Exec(ctx, `DELETE FROM run_erased WHERE run_id = ANY($1)`, runIDs); err != nil {
		return fmt.Errorf("complete run erasure: %w", err)
	}
	return nil
}

// sessionErasureDependentTx is the package-local erasure entry a concrete
// dependent supplies: a subject erasure runs it inside the session
// erasure's own transaction, with the removal recorded.
type sessionErasureDependentTx interface {
	eraseSessionDependentsTx(ctx context.Context, tx pgx.Tx, sessionID string) error
}

var _ stores.SessionErasureDependent = (*Runs)(nil)

var _ stores.RunErasureCompleter = (*Runs)(nil)

// CopySessionDependents has no runs to move: a fork copies history, not
// executions.
func (s *Runs) CopySessionDependents(ctx context.Context, from, to string) error {
	return nil
}

var _ stores.SessionRunLister = (*Runs)(nil)

var _ stores.RunEvictor = (*Runs)(nil)

// evictSnapshot is the state EvictRuns rechecks at mutation time: the
// decoded run, the lease generation it carried when listed and the owning
// session.
type evictSnapshot struct {
	run        stores.Run
	generation uint64
	sessionID  string
}

// SessionRuns lists the session's runs in id order. Retention reads it to
// age a session and to pick expiry and eviction candidates. A context bound
// with withTx reads through that transaction, so a predicate inside the
// eviction transaction sees the locked, mutation-time rows.
func (s *Runs) SessionRuns(ctx context.Context, sessionID string) ([]stores.Run, error) {
	rows, err := readerOf(ctx, s.db.pool).Query(ctx,
		`SELECT `+runColumns+` FROM run_record WHERE session_id = $1 ORDER BY run_id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("runs of session %s: %w", sessionID, err)
	}
	rs, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("runs of session %s: %w", sessionID, err)
	}
	return s.decodeAll(ctx, rs)
}

// EvictRuns removes the named runs whose state and lease generation still
// match the selection and whose session holds no live lease at recheck
// time, together with their notices, signals, checkpoints and run-owned
// event state, in one committed transaction. The session advisory locks
// come first in id order, then the session row locks, then the run row
// locks, matching Start's order. stillEligible runs inside the transaction
// through a withTx-bound context: its session, run and checkpoint reads
// see the locked, mutation-time rows, so one pool connection serves the
// whole pass. The removed ids are reported once; a cleanup that fails
// after the commit stays with the caller's recovery record.
func (s *Runs) EvictRuns(
	ctx context.Context,
	runIDs []string,
	stillEligible func(context.Context, stores.Run) (bool, error),
) ([]string, error) {
	named := slices.Compact(slices.Sorted(slices.Values(runIDs)))
	if len(named) == 0 {
		return nil, nil
	}
	var pending []string
	if s.db.schemaVersion >= runtimeSchemaVersion {
		prows, err := s.db.pool.Query(ctx, `SELECT run_id FROM run_eviction WHERE run_id = ANY($1) ORDER BY run_id`, named)
		if err != nil {
			return nil, fmt.Errorf("evict runs: %w", err)
		}
		for prows.Next() {
			var id string
			if err := prows.Scan(&id); err != nil {
				prows.Close()
				return nil, fmt.Errorf("evict runs: %w", err)
			}
			pending = append(pending, id)
		}
		if err := prows.Err(); err != nil {
			prows.Close()
			return nil, fmt.Errorf("evict runs: %w", err)
		}
		prows.Close()
	}
	snapshots := make(map[string]evictSnapshot, len(named))
	var sessions []string
	bySession := make(map[string][]string, len(named))
	rows, err := s.db.pool.Query(ctx,
		`SELECT `+runColumns+` FROM run_record WHERE run_id = ANY($1)`, named)
	if err != nil {
		return nil, fmt.Errorf("evict runs: %w", err)
	}
	rs, err := scanRunRows(rows)
	if err != nil {
		return nil, fmt.Errorf("evict runs: %w", err)
	}
	for _, r := range rs {
		run, err := s.decode(ctx, r)
		if err != nil {
			return nil, fmt.Errorf("evict run %s: %w", r.runID, err)
		}
		snapshots[r.runID] = evictSnapshot{run: run, generation: r.generation, sessionID: r.sessionID}
		if _, seen := bySession[r.sessionID]; !seen {
			sessions = append(sessions, r.sessionID)
		}
		bySession[r.sessionID] = append(bySession[r.sessionID], r.runID)
	}
	sort.Strings(sessions)
	for _, sessionID := range sessions {
		sort.Strings(bySession[sessionID])
	}

	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("evict runs: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	for _, sessionID := range sessions {
		if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
			return nil, fmt.Errorf("evict runs: %w", err)
		}
	}
	for _, sessionID := range sessions {
		if _, err := tx.Exec(ctx,
			`SELECT 1 FROM session_record WHERE session_id = $1 FOR UPDATE`, sessionID); err != nil {
			return nil, fmt.Errorf("evict runs: lock session row %s: %w", sessionID, err)
		}
	}
	var rechecked []string
	for _, sessionID := range sessions {
		for _, runID := range bySession[sessionID] {
			r, err := scanRunRow(tx.QueryRow(ctx,
				`SELECT `+runColumns+` FROM run_record WHERE run_id = $1 FOR UPDATE`, runID))
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("evict run %s: %w", runID, err)
			}
			snap := snapshots[runID]
			if r.state != snap.run.State || r.generation != snap.generation {
				continue
			}
			rechecked = append(rechecked, runID)
		}
	}

	var eligible []string
	readCtx := withTx(ctx, tx)
	for _, runID := range rechecked {
		keep, err := stillEligible(readCtx, snapshots[runID].run)
		if err != nil {
			return nil, err
		}
		if keep {
			eligible = append(eligible, runID)
		}
	}

	eligibleSet := make(map[string]struct{}, len(eligible))
	for _, runID := range eligible {
		eligibleSet[runID] = struct{}{}
	}
	var removed []string
	for _, sessionID := range sessions {
		owner, err := s.liveSessionOwner(ctx, txConn{tx}, sessionID)
		if err != nil {
			return nil, fmt.Errorf("evict runs: %w", err)
		}
		if owner != "" {
			continue
		}
		for _, runID := range bySession[sessionID] {
			if _, ok := eligibleSet[runID]; !ok {
				continue
			}
			if snap, ok := snapshots[runID]; ok && s.db.schemaVersion >= runtimeSchemaVersion {
				if _, err := tx.Exec(ctx,
					`INSERT INTO run_eviction (run_id, session_id) VALUES ($1, $2) ON CONFLICT (run_id) DO NOTHING`,
					runID, snap.sessionID); err != nil {
					return nil, fmt.Errorf("evict run %s: %w", runID, err)
				}
			}
			if err := deleteEvictedRun(ctx, txConn{tx}, runID); err != nil {
				return nil, err
			}
			removed = append(removed, runID)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("evict runs: %w", err)
	}
	out := append(pending, removed...)
	sort.Strings(out)
	return slices.Compact(out), nil
}

// PendingEvictions reports the evicted run ids whose event cleanup is still
// unconfirmed, sorted by id.
func (s *Runs) PendingEvictions(ctx context.Context) ([]string, error) {
	if s.db.schemaVersion < runtimeSchemaVersion {
		return nil, nil
	}
	rows, err := s.db.pool.Query(ctx, `SELECT run_id FROM run_eviction ORDER BY run_id`)
	if err != nil {
		return nil, fmt.Errorf("pending evictions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("pending evictions: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("pending evictions: %w", err)
	}
	return out, nil
}

// CompleteRunEviction clears the records of the run ids whose event cleanup
// succeeded; an id an in-flight cleanup claimed stays pending.
func (s *Runs) CompleteRunEviction(ctx context.Context, runIDs []string) error {
	if s.db.schemaVersion < runtimeSchemaVersion || len(runIDs) == 0 {
		return nil
	}
	if _, err := s.db.pool.Exec(ctx, `DELETE FROM run_eviction WHERE run_id = ANY($1) AND NOT claimed`, runIDs); err != nil {
		return fmt.Errorf("complete run eviction: %w", err)
	}
	return nil
}

// CleanupEvictions pins the named pending ids against Start reuse and
// overlapping cleanups, calls erase without holding a store lock, releases the
// pins on every exit and clears the records only when erase succeeds.
func (s *Runs) CleanupEvictions(
	ctx context.Context,
	runIDs []string,
	erase func(context.Context, []string) (int, error),
) error {
	if s.db.schemaVersion < runtimeSchemaVersion || len(runIDs) == 0 {
		return nil
	}
	rows, err := s.db.pool.Query(ctx,
		`UPDATE run_eviction SET claimed = true WHERE run_id = ANY($1) AND NOT claimed RETURNING run_id`, runIDs)
	if err != nil {
		return fmt.Errorf("cleanup evictions: %w", err)
	}
	var claimed []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("cleanup evictions: %w", err)
		}
		claimed = append(claimed, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("cleanup evictions: %w", err)
	}
	rows.Close()
	if len(claimed) == 0 {
		return nil
	}
	sort.Strings(claimed)
	defer func() {
		_, _ = s.db.pool.Exec(context.WithoutCancel(ctx),
			`UPDATE run_eviction SET claimed = false WHERE run_id = ANY($1) AND claimed`, claimed)
	}()
	if _, err := erase(ctx, claimed); err != nil {
		return fmt.Errorf("cleanup evictions: %w", err)
	}
	if _, err := s.db.pool.Exec(ctx, `DELETE FROM run_eviction WHERE run_id = ANY($1) AND claimed`, claimed); err != nil {
		return fmt.Errorf("cleanup evictions: %w", err)
	}
	return nil
}

var (
	_ stores.RunEvictionCompleter     = (*Runs)(nil)
	_ stores.RunEvictionPendingLister = (*Runs)(nil)
	_ stores.RunEvictionCleaner       = (*Runs)(nil)
)

// deleteEvictedRun removes one run's dependents before its row: the notice
// outbox entries, signals, checkpoints and run-owned event state. The
// operation-index alias is the run_record unique index, so the row delete
// removes it.
func deleteEvictedRun(ctx context.Context, q executor, runID string) error {
	for _, table := range []string{
		"run_notice", "run_signal", "checkpoint_record",
		"event_record", "event_compaction_publication", "event_seq",
	} {
		if _, err := q.Exec(ctx, `DELETE FROM `+table+` WHERE run_id = $1`, runID); err != nil {
			return fmt.Errorf("evict run %s: delete %s: %w", runID, table, err)
		}
	}
	if _, err := q.Exec(ctx, `DELETE FROM run_record WHERE run_id = $1`, runID); err != nil {
		return fmt.Errorf("evict run %s: %w", runID, err)
	}
	return nil
}
