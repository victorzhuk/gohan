package gohan

import (
	"context"
	"fmt"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// MetricFeedback counts and records recorded feedback signals.
const MetricFeedback = "gohan.feedback"

var errFeedbackStoreMissing = fmt.Errorf("gohan: feedback store is not wired")

// errFeedbackTargetMismatch refuses a signal whose target names a session
// other than the one the call authorizes.
var errFeedbackTargetMismatch = fmt.Errorf("gohan: feedback target session differs from the session argument")

// auditFeedback classifies the feedback audit record.
const auditFeedback stores.AuditKind = "feedback"

// Feedback records one feedback signal for a session. An actual principal
// must own the session or carry session:write in the owner's tenant;
// admission reads only the session owner metadata and, for a run target,
// the run row. An empty target session takes the sessionID argument; a
// target naming another session, or a run of another session, is refused
// before anything is written. The store write stays owner-checked, the
// audit trail gains a feedback record when a decision audit is configured,
// a run with an event log gains the FeedbackRecorded event, and
// gohan.feedback emits with the name and flow labels. A numeric value
// records a histogram; any other value counts.
func (s *Stack) Feedback(ctx context.Context, sessionID string, f stores.Feedback) error {
	fb := s.stores.Feedback
	if fb == nil {
		return errFeedbackStoreMissing
	}
	p, ok := types.PrincipalFrom(ctx)
	if !ok {
		return types.ErrNoPrincipal
	}
	if f.Target.SessionID == "" {
		f.Target.SessionID = sessionID
	}
	if f.Target.SessionID != sessionID {
		return errFeedbackTargetMismatch
	}
	target := f.Target.SessionID
	if err := authorizeSession(ctx, sessionOwnerReader(s.stores.SessionLog), p, target, types.ScopeSessionWrite); err != nil {
		return fmt.Errorf("feedback for session %s: %w", target, err)
	}
	if f.Target.RunID != "" {
		byID, ok := s.stores.Runs.(runByIDReader)
		if !ok {
			return fmt.Errorf("feedback for run %s: run lookup is not wired: %w", f.Target.RunID, types.ErrSessionForbidden)
		}
		run, err := byID.ByID(ctx, f.Target.RunID)
		if err != nil {
			return fmt.Errorf("feedback for run %s: %w", f.Target.RunID, err)
		}
		if run.SessionID != target {
			return fmt.Errorf("feedback for run %s: run is outside the authorized session: %w", f.Target.RunID, types.ErrSessionForbidden)
		}
	}
	version, err := fb.PutFeedback(ctx, f)
	if err != nil {
		return err
	}
	f.Version = version
	if a, ok := decisionAuditFrom(ctx); ok {
		if err := a.Append(ctx, stores.AuditRecord{
			Kind:      auditFeedback,
			SessionID: target,
			RunID:     f.Target.RunID,
			Tenant:    p.Tenant,
			Decision:  f.Name,
		}); err != nil {
			return err
		}
	}
	if s.stores.EventLog != nil {
		if err := stores.RecordFeedback(ctx, s.stores.EventLog, f); err != nil {
			return err
		}
	}
	s.emitFeedback(ctx, f)
	return nil
}

func (s *Stack) emitFeedback(ctx context.Context, f stores.Feedback) {
	if s.telemetry == nil {
		return
	}
	ri, _ := types.RunInfoFrom(ctx)
	attrs := []types.Attr{
		types.String("name", f.Name),
	}
	if ri.Flow != "" {
		attrs = append(attrs, types.String(types.KeyFlow, ri.Flow))
	}
	switch v := f.Value.(type) {
	case int:
		s.telemetry.Record(ctx, MetricFeedback, float64(v), attrs...)
	case int64:
		s.telemetry.Record(ctx, MetricFeedback, float64(v), attrs...)
	case float64:
		s.telemetry.Record(ctx, MetricFeedback, v, attrs...)
	case float32:
		s.telemetry.Record(ctx, MetricFeedback, float64(v), attrs...)
	default:
		s.telemetry.Count(ctx, MetricFeedback, 1, attrs...)
	}
}
