package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/core/stores"
)

// Backfill phases stored in session_message_backfill.phase. The reset
// phase wipes leftover session_message rows, the copy phase mirrors
// history into them, and the done phase marks a session verified.
const (
	historyPhaseReset int16 = 0
	historyPhaseCopy  int16 = 1
	historyPhaseDone  int16 = 2
)

// defaultHistoryBatch bounds the ordinals of one committed step.
const defaultHistoryBatch = 500

// HistoryBackfillOptions select the sessions and step size of a
// BackfillHistory run.
type HistoryBackfillOptions struct {
	Schema string
	// Batch is the ordinal count of one committed step; 0 means 500.
	Batch int
	// MaxBatches caps the committed steps of the whole run; 0 runs to
	// completion.
	MaxBatches int
	// SessionID restricts the run to one session; empty means all.
	SessionID string
}

// HistoryBackfillReport carries what one BackfillHistory run committed.
// Batches counts committed steps, Rows the rows those steps copied.
type HistoryBackfillReport struct {
	Sessions  int
	Rows      int64
	Completed int
	Pending   int
	Batches   int
}

// BackfillHistory copies session_record.history into session_message, one
// committed transaction per bounded step, so an interrupted run resumes
// from the persisted progress row without repeating committed work. A
// session whose progress row is already at the done phase is skipped.
func BackfillHistory(ctx context.Context, pool *pgxpool.Pool, opts HistoryBackfillOptions) (HistoryBackfillReport, error) {
	schema := historySchema(opts.Schema)
	batch := opts.Batch
	if batch <= 0 {
		batch = defaultHistoryBatch
	}
	sessions, err := historySessionIDs(ctx, poolConn{pool}, schema, opts.SessionID)
	if err != nil {
		return HistoryBackfillReport{}, err
	}
	var report HistoryBackfillReport
	for _, sessionID := range sessions {
		// MaxBatches budgets the whole run: each session gets only the
		// steps the earlier sessions left.
		remaining := opts.MaxBatches
		if remaining > 0 {
			remaining -= report.Batches
			if remaining <= 0 {
				break
			}
		}
		steps, rows, completed, touched, err := backfillSession(ctx, pool, schema, sessionID, batch, remaining)
		report.Batches += steps
		report.Rows += rows
		if touched {
			report.Sessions++
			if completed {
				report.Completed++
			} else {
				report.Pending++
			}
		}
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

// backfillSession advances one session until it reaches the done phase,
// the batch budget is spent, or a step fails. touched reports the session
// existed and sat below the done phase, so the caller can count it.
func backfillSession(ctx context.Context, pool *pgxpool.Pool, schema, sessionID string, batch, maxBatches int) (steps int, rows int64, completed, touched bool, err error) {
	for {
		if maxBatches > 0 && steps >= maxBatches {
			return steps, rows, false, true, nil
		}
		res, err := historyStep(ctx, pool, schema, sessionID, batch)
		if err != nil {
			return steps, rows, false, true, err
		}
		if !res.touched {
			return steps, rows, false, false, nil
		}
		steps++
		rows += res.rows
		if res.completed {
			return steps, rows, true, true, nil
		}
	}
}

// historyStepResult carries one committed step's effect.
type historyStepResult struct {
	touched   bool
	completed bool
	rows      int64
}

// historyStep runs one bounded step in its own transaction: it locks the
// session row, ensures and reads the progress row, and acts on the stored
// phase. A vanished session commits an empty step and reports untouched.
func historyStep(ctx context.Context, pool *pgxpool.Pool, schema, sessionID string, batch int) (historyStepResult, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	var exists bool
	err = tx.QueryRow(ctx,
		`SELECT true FROM `+quoteIdent(schema)+`.session_record WHERE session_id = $1 FOR UPDATE`,
		sessionID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		// The session and its cascaded rows are gone; nothing to advance.
		if cerr := tx.Commit(ctx); cerr != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, cerr)
		}
		return historyStepResult{}, nil
	}
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: lock session row: %w", sessionID, err)
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO `+quoteIdent(schema)+`.session_message_backfill (session_id)
		 VALUES ($1) ON CONFLICT (session_id) DO NOTHING`,
		sessionID); err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: progress row: %w", sessionID, err)
	}
	var phase int16
	var nextOrdinal, resetThrough int64
	err = tx.QueryRow(ctx,
		`SELECT phase, next_ordinal, reset_through
		 FROM `+quoteIdent(schema)+`.session_message_backfill
		 WHERE session_id = $1 FOR UPDATE`,
		sessionID).Scan(&phase, &nextOrdinal, &resetThrough)
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: read progress: %w", sessionID, err)
	}

	switch phase {
	case historyPhaseDone:
		if cerr := tx.Commit(ctx); cerr != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, cerr)
		}
		return historyStepResult{}, nil
	case historyPhaseReset:
		return historyResetStep(ctx, tx, schema, sessionID, batch, resetThrough)
	default:
		return historyCopyStep(ctx, tx, schema, sessionID, batch, nextOrdinal)
	}
}

// historyResetStep deletes one bounded ordinal batch of leftover
// session_message rows and persists how far the wipe reached. A short
// delete means nothing is left to wipe, so the step flips the session to
// the copy phase; later runs never delete copied rows again.
func historyResetStep(ctx context.Context, tx pgx.Tx, schema, sessionID string, batch int, resetThrough int64) (historyStepResult, error) {
	deleted, err := tx.Query(ctx,
		`DELETE FROM `+quoteIdent(schema)+`.session_message m
		 USING (
		   SELECT ordinal FROM `+quoteIdent(schema)+`.session_message
		   WHERE session_id = $1 AND ordinal > $2
		   ORDER BY ordinal
		   LIMIT $3
		 ) b
		 WHERE m.session_id = $1 AND m.ordinal = b.ordinal
		 RETURNING m.ordinal`,
		sessionID, resetThrough, batch)
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: reset delete: %w", sessionID, err)
	}
	newThrough := resetThrough
	var count int
	for deleted.Next() {
		var ordinal int64
		if err := deleted.Scan(&ordinal); err != nil {
			deleted.Close()
			return historyStepResult{}, fmt.Errorf("backfill session %s: reset delete: %w", sessionID, err)
		}
		newThrough = ordinal
		count++
	}
	deleted.Close()
	if err := deleted.Err(); err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: reset delete: %w", sessionID, err)
	}

	if count < batch {
		if _, err := tx.Exec(ctx,
			`UPDATE `+quoteIdent(schema)+`.session_message_backfill
			 SET phase = $2, next_ordinal = 1, reset_through = $3, updated_at = clock_timestamp()
			 WHERE session_id = $1`,
			sessionID, historyPhaseCopy, newThrough); err != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: persist progress: %w", sessionID, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, err)
		}
		return historyStepResult{touched: true}, nil
	}
	if _, err := tx.Exec(ctx,
		`UPDATE `+quoteIdent(schema)+`.session_message_backfill
		 SET reset_through = $2, updated_at = clock_timestamp()
		 WHERE session_id = $1`,
		sessionID, newThrough); err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: persist progress: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, err)
	}
	return historyStepResult{touched: true}, nil
}

// historyCopyStep copies one bounded ordinal range of history into
// session_message under the session row lock, refuses a length that
// disagrees with the version, compares every copied envelope with its
// history element, and completes the session when the range reaches the
// end and the row set proves contiguous.
func historyCopyStep(ctx context.Context, tx pgx.Tx, schema, sessionID string, batch int, nextOrdinal int64) (historyStepResult, error) {
	var version, length int64
	err := tx.QueryRow(ctx,
		`SELECT version, jsonb_array_length(history)
		 FROM `+quoteIdent(schema)+`.session_record
		 WHERE session_id = $1`,
		sessionID).Scan(&version, &length)
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: read history: %w", sessionID, err)
	}
	if length != version {
		return historyStepResult{}, fmt.Errorf("backfill session %s: history length %d does not match version %d", sessionID, length, version)
	}

	// The copy ran to the end in earlier committed steps: verify the row
	// set and complete, or finish an empty history explicitly.
	if nextOrdinal > length {
		if err := verifySessionRows(ctx, tx, schema, sessionID, length); err != nil {
			return historyStepResult{}, err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE `+quoteIdent(schema)+`.session_message_backfill
			 SET phase = $2, next_ordinal = $3, rows_expected = $4, updated_at = clock_timestamp()
			 WHERE session_id = $1`,
			sessionID, historyPhaseDone, nextOrdinal, length); err != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: persist progress: %w", sessionID, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, err)
		}
		return historyStepResult{touched: true, completed: true}, nil
	}

	hi := nextOrdinal + int64(batch) - 1
	if hi > length {
		hi = length
	}
	tag, err := tx.Exec(ctx,
		`INSERT INTO `+quoteIdent(schema)+`.session_message (session_id, ordinal, message_id, envelope)
		 SELECT $1, g.ord, COALESCE(r.history -> ((g.ord - 1)::int) -> 'payload' ->> 'ID', ''), r.history -> ((g.ord - 1)::int)
		 FROM `+quoteIdent(schema)+`.session_record r
		 CROSS JOIN generate_series($2::bigint, $3::bigint) AS g(ord)
		 WHERE r.session_id = $1
		 ON CONFLICT (session_id, ordinal) DO NOTHING`,
		sessionID, nextOrdinal, hi)
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: copy ordinals %d..%d: %w", sessionID, nextOrdinal, hi, err)
	}

	// Every ordinal of the range must now hold a row whose envelope is
	// structurally equal to its history element; a divergence is refused.
	var divergent int64
	err = tx.QueryRow(ctx,
		`SELECT g.ord
		 FROM `+quoteIdent(schema)+`.session_record r
		 CROSS JOIN generate_series($2::bigint, $3::bigint) AS g(ord)
		 LEFT JOIN `+quoteIdent(schema)+`.session_message m
		   ON m.session_id = r.session_id AND m.ordinal = g.ord
		 WHERE r.session_id = $1
		   AND (m.ordinal IS NULL OR m.envelope IS DISTINCT FROM r.history -> ((g.ord - 1)::int))
		 LIMIT 1`,
		sessionID, nextOrdinal, hi).Scan(&divergent)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	} else if err == nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: ordinal %d diverges from history", sessionID, divergent)
	}
	if err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: compare ordinals %d..%d: %w", sessionID, nextOrdinal, hi, err)
	}

	if hi == length {
		if err := verifySessionRows(ctx, tx, schema, sessionID, length); err != nil {
			return historyStepResult{}, err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE `+quoteIdent(schema)+`.session_message_backfill
			 SET phase = $2, next_ordinal = $3, rows_expected = $4, updated_at = clock_timestamp()
			 WHERE session_id = $1`,
			sessionID, historyPhaseDone, hi+1, length); err != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: persist progress: %w", sessionID, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, err)
		}
		return historyStepResult{touched: true, completed: true, rows: tag.RowsAffected()}, nil
	}

	if _, err := tx.Exec(ctx,
		`UPDATE `+quoteIdent(schema)+`.session_message_backfill
		 SET next_ordinal = $2, rows_expected = $3, updated_at = clock_timestamp()
		 WHERE session_id = $1`,
		sessionID, hi+1, length); err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: persist progress: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return historyStepResult{}, fmt.Errorf("backfill session %s: %w", sessionID, err)
	}
	return historyStepResult{touched: true, rows: tag.RowsAffected()}, nil
}

// verifySessionRows refuses a session_message row set whose count or
// ordinals do not form 1..length.
func verifySessionRows(ctx context.Context, tx pgx.Tx, schema, sessionID string, length int64) error {
	var count, distinct, min, max int64
	err := tx.QueryRow(ctx,
		`SELECT count(*), count(DISTINCT ordinal), coalesce(min(ordinal), 0), coalesce(max(ordinal), 0)
		 FROM `+quoteIdent(schema)+`.session_message
		 WHERE session_id = $1`,
		sessionID).Scan(&count, &distinct, &min, &max)
	if err != nil {
		return fmt.Errorf("backfill session %s: verify rows: %w", sessionID, err)
	}
	if count == 0 && length == 0 {
		return nil
	}
	if count != length || distinct != count || min != 1 || max != length {
		return fmt.Errorf("backfill session %s: session_message holds %d rows (distinct %d, range %d..%d), want %d contiguous ordinals", sessionID, count, distinct, min, max, length)
	}
	return nil
}

// HistoryMismatch names one session and why its copies disagree.
type HistoryMismatch struct {
	SessionID string
	Detail    string
}

// HistoryReconcileOptions select the sessions a ReconcileHistory run
// checks.
type HistoryReconcileOptions struct {
	Schema    string
	SessionID string
}

// HistoryReconcileReport carries every mismatch a reconcile found.
type HistoryReconcileReport struct {
	Sessions   int
	Rows       int64
	Mismatches []HistoryMismatch
}

// ReconcileHistory checks every session, or the one named, against its
// copied rows: a phase-2 progress row, length equal to version, a row
// count equal to version, contiguous ordinals, and structurally equal
// envelopes. It mutates nothing and reports every mismatch it finds.
func ReconcileHistory(ctx context.Context, pool *pgxpool.Pool, opts HistoryReconcileOptions) (HistoryReconcileReport, error) {
	schema := historySchema(opts.Schema)
	report, err := reconcileHistoryAll(ctx, pool, schema, opts.SessionID)
	if err != nil {
		return report, err
	}
	if len(report.Mismatches) > 0 {
		return report, fmt.Errorf("history reconcile: %d mismatches across %d sessions", len(report.Mismatches), report.Sessions)
	}
	return report, nil
}

// reconcileHistoryAll runs the reconcile checks without turning mismatches
// into an error, so the cutover can read the full report.
func reconcileHistoryAll(ctx context.Context, pool *pgxpool.Pool, schema, sessionID string) (HistoryReconcileReport, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return HistoryReconcileReport{}, fmt.Errorf("history reconcile: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY`); err != nil {
		return HistoryReconcileReport{}, fmt.Errorf("history reconcile: %w", err)
	}
	sessions, err := historySessionIDs(ctx, txConn{tx}, schema, sessionID)
	if err != nil {
		return HistoryReconcileReport{}, err
	}
	var report HistoryReconcileReport
	for _, id := range sessions {
		report.Sessions++
		var phase int16
		err := tx.QueryRow(ctx,
			`SELECT phase FROM `+quoteIdent(schema)+`.session_message_backfill WHERE session_id = $1`, id).
			Scan(&phase)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: "no backfill progress row"})
			continue
		case err != nil:
			return report, fmt.Errorf("history reconcile session %s: read progress: %w", id, err)
		case phase != historyPhaseDone:
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: fmt.Sprintf("backfill phase %d, want 2", phase)})
		}

		var version, length int64
		var payload []byte
		err = tx.QueryRow(ctx,
			`SELECT version, payload, jsonb_array_length(history)
			 FROM `+quoteIdent(schema)+`.session_record WHERE session_id = $1`, id).
			Scan(&version, &payload, &length)
		if err != nil {
			return report, fmt.Errorf("history reconcile session %s: read history: %w", id, err)
		}
		if length != version {
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: fmt.Sprintf("history length %d, version %d", length, version)})
		}
		meta, err := decodeSessionMeta(payload)
		if err != nil {
			return report, fmt.Errorf("history reconcile session %s: decode metadata: %w", id, err)
		}
		if meta.Messages != int(version) {
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: fmt.Sprintf("metadata messages %d, version %d", meta.Messages, version)})
		}

		var count, distinct, min, max int64
		err = tx.QueryRow(ctx,
			`SELECT count(*), count(DISTINCT ordinal), coalesce(min(ordinal), 0), coalesce(max(ordinal), 0)
			 FROM `+quoteIdent(schema)+`.session_message
			 WHERE session_id = $1`, id).
			Scan(&count, &distinct, &min, &max)
		if err != nil {
			return report, fmt.Errorf("history reconcile session %s: read rows: %w", id, err)
		}
		report.Rows += count
		if count != version {
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: fmt.Sprintf("session_message row count %d, version %d", count, version)})
		}
		if count > 0 && (distinct != count || min != 1 || max != count) {
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: fmt.Sprintf("non-contiguous ordinals: %d rows, distinct %d, range %d..%d", count, distinct, min, max)})
		}

		rows, err := tx.Query(ctx,
			`SELECT g.ord
			 FROM `+quoteIdent(schema)+`.session_record r
			 CROSS JOIN generate_series(1::bigint, $2::bigint) AS g(ord)
			 LEFT JOIN `+quoteIdent(schema)+`.session_message m
			   ON m.session_id = r.session_id AND m.ordinal = g.ord
			 WHERE r.session_id = $1
			   AND (m.ordinal IS NULL OR m.envelope IS DISTINCT FROM r.history -> ((g.ord - 1)::int))
			 ORDER BY g.ord`,
			id, version)
		if err != nil {
			return report, fmt.Errorf("history reconcile session %s: compare envelopes: %w", id, err)
		}
		for rows.Next() {
			var ordinal int64
			if err := rows.Scan(&ordinal); err != nil {
				rows.Close()
				return report, fmt.Errorf("history reconcile session %s: compare envelopes: %w", id, err)
			}
			report.Mismatches = append(report.Mismatches, HistoryMismatch{SessionID: id, Detail: fmt.Sprintf("ordinal %d differs from history", ordinal)})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return report, fmt.Errorf("history reconcile session %s: compare envelopes: %w", id, err)
		}
	}
	return report, nil
}

// HistoryCutoverOptions select a CutoverHistory run. ConfirmLegacyStopped
// is the operator's proof that no legacy writer touches history anymore.
type HistoryCutoverOptions struct {
	Schema string
	// ConfirmLegacyStopped must be true for the barrier to be written.
	ConfirmLegacyStopped bool
}

// CutoverHistory reconciles every session and writes the history barrier
// on a clean result. Without the operator's confirmation, on any mismatch
// or any session below the done phase it refuses and writes nothing. An
// existing barrier is returned unchanged, but the confirmation is still
// required to reach the answer.
func CutoverHistory(ctx context.Context, pool *pgxpool.Pool, opts HistoryCutoverOptions) (HistoryBarrier, error) {
	if !opts.ConfirmLegacyStopped {
		return HistoryBarrier{}, errors.New("history cutover: ConfirmLegacyStopped is false: the operator must confirm the legacy fleet stopped writing session history before the barrier is written")
	}
	schema := historySchema(opts.Schema)
	if b, ok, err := ReadHistoryBarrier(ctx, pool, schema); err != nil {
		return HistoryBarrier{}, err
	} else if ok {
		return b, nil
	}
	report, err := reconcileHistoryAll(ctx, pool, schema, "")
	if err != nil {
		return HistoryBarrier{}, fmt.Errorf("history cutover: reconcile: %w", err)
	}
	if len(report.Mismatches) > 0 {
		return HistoryBarrier{}, fmt.Errorf("history cutover: %d reconcile mismatches across %d sessions", len(report.Mismatches), report.Sessions)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return HistoryBarrier{}, fmt.Errorf("history cutover: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if _, err := tx.Exec(ctx,
		`INSERT INTO `+quoteIdent(schema)+`.session_message_barrier
			 (singleton, cutover_at, rows_verified, sessions_verified)
		 VALUES (true, clock_timestamp(), $1, $2)
		 ON CONFLICT (singleton) DO NOTHING`,
		report.Rows, int64(report.Sessions)); err != nil {
		return HistoryBarrier{}, fmt.Errorf("history cutover: write barrier: %w", err)
	}
	var b HistoryBarrier
	err = tx.QueryRow(ctx,
		`SELECT cutover_at, rows_verified, sessions_verified
		 FROM `+quoteIdent(schema)+`.session_message_barrier
		 WHERE singleton`).
		Scan(&b.CutoverAt, &b.RowsVerified, &b.SessionsVerified)
	if err != nil {
		return HistoryBarrier{}, fmt.Errorf("history cutover: read barrier: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return HistoryBarrier{}, fmt.Errorf("history cutover: %w", err)
	}
	return b, nil
}

// HistoryReconstructOptions select a ReconstructLegacyHistory run. Verify
// re-checks the rebuilt history against the version and the rows.
type HistoryReconstructOptions struct {
	Schema    string
	SessionID string
	Verify    bool
}

// HistoryReconstructReport carries what one reconstruct run rewrote.
type HistoryReconstructReport struct {
	Sessions int
	Rows     int64
}

// ReconstructLegacyHistory rebuilds session_record.history from the
// ordered session_message rows, one transaction per session with the row
// locked. This is the prerequisite of the column drop: a legacy reader on
// a downgraded schema must not miss row-only appends.
func ReconstructLegacyHistory(ctx context.Context, pool *pgxpool.Pool, opts HistoryReconstructOptions) (HistoryReconstructReport, error) {
	schema := historySchema(opts.Schema)
	sessions, err := historySessionIDs(ctx, poolConn{pool}, schema, opts.SessionID)
	if err != nil {
		return HistoryReconstructReport{}, err
	}
	var report HistoryReconstructReport
	for _, id := range sessions {
		rows, err := reconstructSession(ctx, pool, schema, id, opts.Verify)
		if err != nil {
			return report, err
		}
		if rows < 0 {
			// The session vanished under the lock; nothing counted.
			continue
		}
		report.Sessions++
		report.Rows += rows
	}
	return report, nil
}

// reconstructSession rebuilds one session's history array from its ordered
// rows and, in verify mode, re-reads the written column against the
// version and the rows before committing.
func reconstructSession(ctx context.Context, pool *pgxpool.Pool, schema, sessionID string, verify bool) (int64, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("reconstruct session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	var version int64
	err = tx.QueryRow(ctx,
		`SELECT version FROM `+quoteIdent(schema)+`.session_record WHERE session_id = $1 FOR UPDATE`,
		sessionID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		if cerr := tx.Commit(ctx); cerr != nil {
			return 0, fmt.Errorf("reconstruct session %s: %w", sessionID, cerr)
		}
		return -1, nil
	}
	if err != nil {
		return 0, fmt.Errorf("reconstruct session %s: lock session row: %w", sessionID, err)
	}

	rows, err := tx.Query(ctx,
		`SELECT ordinal, envelope
		 FROM `+quoteIdent(schema)+`.session_message
		 WHERE session_id = $1
		 ORDER BY ordinal`,
		sessionID)
	if err != nil {
		return 0, fmt.Errorf("reconstruct session %s: read rows: %w", sessionID, err)
	}
	envelopes := make([]stores.RecordEnvelope, 0)
	var expect int64 = 1
	for rows.Next() {
		var ordinal int64
		var raw []byte
		if err := rows.Scan(&ordinal, &raw); err != nil {
			rows.Close()
			return 0, fmt.Errorf("reconstruct session %s: read rows: %w", sessionID, err)
		}
		if ordinal != expect {
			rows.Close()
			return 0, fmt.Errorf("reconstruct session %s: ordinals are not contiguous at %d, want %d", sessionID, ordinal, expect)
		}
		var env stores.RecordEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			rows.Close()
			return 0, fmt.Errorf("reconstruct session %s: decode envelope at ordinal %d: %w", sessionID, ordinal, err)
		}
		envelopes = append(envelopes, env)
		expect++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("reconstruct session %s: read rows: %w", sessionID, err)
	}

	if int64(len(envelopes)) != version {
		return 0, fmt.Errorf("reconstruct session %s: history rows hold %d messages at version %d", sessionID, len(envelopes), version)
	}
	history, err := json.Marshal(envelopes)
	if err != nil {
		return 0, fmt.Errorf("reconstruct session %s: encode history: %w", sessionID, err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE `+quoteIdent(schema)+`.session_record
		 SET history = $2
		 WHERE session_id = $1`,
		sessionID, string(history)); err != nil {
		return 0, fmt.Errorf("reconstruct session %s: write history: %w", sessionID, err)
	}

	if verify {
		var version, length int64
		err := tx.QueryRow(ctx,
			`SELECT version, jsonb_array_length(history)
			 FROM `+quoteIdent(schema)+`.session_record
			 WHERE session_id = $1`,
			sessionID).Scan(&version, &length)
		if err != nil {
			return 0, fmt.Errorf("reconstruct session %s: verify: %w", sessionID, err)
		}
		if length != version || length != int64(len(envelopes)) {
			return 0, fmt.Errorf("reconstruct session %s: verify: history holds %d messages at version %d from %d rows", sessionID, length, version, len(envelopes))
		}
		var divergent int64
		err = tx.QueryRow(ctx,
			`SELECT g.ord
			 FROM `+quoteIdent(schema)+`.session_record r
			 CROSS JOIN generate_series(1::bigint, $2::bigint) AS g(ord)
			 LEFT JOIN `+quoteIdent(schema)+`.session_message m
			   ON m.session_id = r.session_id AND m.ordinal = g.ord
			 WHERE r.session_id = $1
			   AND (m.ordinal IS NULL OR m.envelope IS DISTINCT FROM r.history -> ((g.ord - 1)::int))
			 LIMIT 1`,
			sessionID, version).Scan(&divergent)
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		} else if err == nil {
			return 0, fmt.Errorf("reconstruct session %s: verify: ordinal %d differs from the rebuilt history", sessionID, divergent)
		}
		if err != nil {
			return 0, fmt.Errorf("reconstruct session %s: verify: compare envelopes: %w", sessionID, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("reconstruct session %s: %w", sessionID, err)
	}
	return int64(len(envelopes)), nil
}

// historySessionIDs lists the session ids of schema ordered by id, or the
// named one after proving it exists.
func historySessionIDs(ctx context.Context, q reader, schema, sessionID string) ([]string, error) {
	if sessionID != "" {
		var exists bool
		err := q.QueryRow(ctx,
			`SELECT true FROM `+quoteIdent(schema)+`.session_record WHERE session_id = $1`,
			sessionID).Scan(&exists)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("history session %s: %w", sessionID, stores.ErrSessionNotFound)
		}
		if err != nil {
			return nil, fmt.Errorf("history session %s: %w", sessionID, err)
		}
		return []string{sessionID}, nil
	}
	rows, err := q.Query(ctx, `SELECT session_id FROM `+quoteIdent(schema)+`.session_record ORDER BY session_id`)
	if err != nil {
		return nil, fmt.Errorf("history sessions: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("history sessions: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history sessions: %w", err)
	}
	return out, nil
}

func historySchema(schema string) string {
	if schema == "" {
		return DefaultSchema
	}
	return schema
}
