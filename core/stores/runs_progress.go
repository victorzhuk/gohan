package stores

import (
	"context"
	"slices"
)

// RunProgress is the durable accounting a live run persists at its
// recoverable boundaries: the turn it reached, the spend it charged and
// the call ids it admitted. Values are absolute, never deltas, and
// AdmittedCalls replaces the stored list wholesale.
type RunProgress struct {
	Turn          int
	Cost          float64
	Tokens        int64
	AdmittedCalls []string
}

// RunProgressRecorder is the optional Runs extension that records live
// progress under the run's lease. A store without it keeps the earlier
// suspend-time spend fallback.
type RunProgressRecorder interface {
	RecordProgress(ctx context.Context, l Lease, progress RunProgress) error
}

// RecordProgress replaces the run's persisted progress under its lease.
func (s *MemoryRuns) RecordProgress(ctx context.Context, l Lease, progress RunProgress) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.heldLocked(l)
	if err != nil {
		return err
	}
	rec.run.Turn = progress.Turn
	rec.run.Cost = progress.Cost
	rec.run.Tokens = progress.Tokens
	rec.run.AdmittedCalls = slices.Clone(progress.AdmittedCalls)
	return s.encodeRunLocked(rec)
}

var _ RunProgressRecorder = (*MemoryRuns)(nil)
