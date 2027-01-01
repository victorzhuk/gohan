package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// updateLeasedRun applies fn to the decoded run under its live lease and
// persists the payload, locking session-then-run like Heartbeat.
func (s *Runs) updateLeasedRun(ctx context.Context, l stores.Lease, fn func(*stores.Run)) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	sessionID, err := s.sessionOf(ctx, txConn{tx}, l.RunID)
	if err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	tsExpr, tsArgs := s.db.clockExpr(2)
	r, now, err := scanRunRowStamp(tx.QueryRow(ctx,
		`SELECT `+runColumns+`, `+tsExpr+` FROM run_record WHERE run_id = $1 FOR UPDATE`,
		append([]any{l.RunID}, tsArgs...)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("update run %s: %w", l.RunID, runNotFound(l.RunID, "run"))
	}
	if err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	if err := s.held(r, l, now); err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	run, err := s.decode(ctx, r)
	if err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	fn(&run)
	r.payload, err = s.encode(ctx, run)
	if err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	r.runID = l.RunID
	if err := s.persist(ctx, tx, r); err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("update run %s: %w", l.RunID, err)
	}
	return nil
}

// RecordCost adds cost to the run's recorded spend under its live lease.
func (s *Runs) RecordCost(ctx context.Context, l stores.Lease, cost float64) error {
	if cost <= 0 {
		return fmt.Errorf("record cost: cost %v: %w", cost, types.ErrInputInvalid)
	}
	return s.updateLeasedRun(ctx, l, func(run *stores.Run) { run.Cost += cost })
}

// RecordSpend sets the run's cumulative cost and token totals absolutely.
func (s *Runs) RecordSpend(ctx context.Context, l stores.Lease, cost float64, tokens int64) error {
	return s.updateLeasedRun(ctx, l, func(run *stores.Run) {
		run.Cost = cost
		run.Tokens = tokens
	})
}

// RecordProgress replaces the run's persisted turn, spend and admitted calls.
func (s *Runs) RecordProgress(ctx context.Context, l stores.Lease, progress stores.RunProgress) error {
	return s.updateLeasedRun(ctx, l, func(run *stores.Run) {
		run.Turn = progress.Turn
		run.Cost = progress.Cost
		run.Tokens = progress.Tokens
		if progress.AdmittedCalls == nil {
			run.AdmittedCalls = nil
		} else {
			run.AdmittedCalls = append([]string{}, progress.AdmittedCalls...)
		}
	})
}

var (
	_ stores.RunCostRecorder     = (*Runs)(nil)
	_ stores.RunSpendRecorder    = (*Runs)(nil)
	_ stores.RunProgressRecorder = (*Runs)(nil)
)
