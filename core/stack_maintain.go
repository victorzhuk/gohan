package gohan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
)

// Maintain runs one retention pass: the tier sweep, finished-run eviction
// and event expiry tenant by tenant under each tenant's policy and legal
// holds, then the backend maintenance the host wired. The host owns when
// it runs.
func (s *Stack) Maintain(ctx context.Context) (stores.MaintainReport, error) {
	report := stores.MaintainReport{}
	if err := s.retryPendingEvictions(ctx); err != nil {
		return report, err
	}
	sessions, ok := s.stores.SessionLog.(stores.SessionRetentionLister)
	if !ok {
		return report, s.maintainBackend(ctx)
	}
	nowFn := s.retentionNow
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	runLister, _ := s.stores.Runs.(stores.SessionRunLister)
	var aging stores.RetentionAging
	if runLister != nil && s.stores.Checkpoints != nil {
		aging = retentionAging{runs: runLister, checkpoints: s.stores.Checkpoints}
	}

	deps := stores.RetentionDeps{
		Now:      func() time.Time { return now },
		Sessions: sessions,
		Aging:    aging,
		Source:   s.retentionSource,
		Trail:    s.stores.Audit,
	}
	deps.Tenants = s.retentionTenants
	if deps.Tenants == nil && s.tenant.ID != "" {
		tenant := s.tenant.ID
		deps.Tenants = func(context.Context) ([]string, error) { return []string{tenant}, nil }
	}
	if deps.Tenants == nil {
		return report, errors.New("gohan: maintain: tenant discovery is not wired")
	}
	if purger, ok := s.stores.SessionLog.(stores.SessionRetentionPurger); ok {
		deps.Session = []stores.NamedPurge{{Store: "sessions", Purge: s.sessionPurge(purger, runLister)}}
	}
	if notes, ok := s.stores.Notes.(stores.NotesRetentionPurger); ok {
		deps.Working = []stores.TierPurge{{Store: "notes", Purge: func(ctx context.Context, tenant string, cutoff time.Time) (int, error) {
			// Refresh protection after the conversation sweep. Notes can
			// outlive their sessions, so absent sessions remain eligible.
			rows, err := sessions.RetentionSessions(ctx, tenant)
			if err != nil {
				return 0, err
			}
			var protected []string
			for _, m := range rows {
				if m.Hold != "" || m.Pinned || m.Archived {
					protected = append(protected, m.ID)
				}
			}
			return notes.PurgeNotes(ctx, tenant, cutoff, protected)
		}}}
	}
	if memory, ok := s.stores.Notes.(interface {
		PurgeMemory(context.Context, string, time.Time) (int, error)
	}); ok {
		deps.Working = append(deps.Working, stores.TierPurge{Store: "memory", Purge: memory.PurgeMemory})
	}
	if runLister != nil {
		if evictor, ok := s.stores.Runs.(stores.RunEvictor); ok {
			if eraser, ok := s.stores.EventLog.(stores.EventEraser); ok {
				if reader, ok := s.stores.SessionLog.(stores.SessionRetentionReader); ok {
					deps.Evict = s.sessionEvict(evictor, eraser, runLister, reader, aging, now)
				}
			}
		}
		if expirer, ok := s.stores.EventLog.(stores.RunEventExpirer); ok {
			deps.Events = s.sessionEvents(runLister, expirer)
		}
	}

	report, err := stores.Sweep(ctx, deps, s.retention)
	if err != nil {
		return report, err
	}
	return report, s.maintainBackend(ctx)
}

// retryPendingEvictions cleans the events of run ids a store reports as
// evicted-but-unconfirmed before the sweep evicts anything new, so cleanup
// survives a new stack over the same store. A store with the cleaner surface
// pins the ids across erase and clears them only on success. Stores without
// the discovery surface keep retrying through the stack's in-memory pending
// record.
func (s *Stack) retryPendingEvictions(ctx context.Context) error {
	lister, ok := s.stores.Runs.(stores.RunEvictionPendingLister)
	if !ok {
		return nil
	}
	eraser, ok := s.stores.EventLog.(stores.EventEraser)
	if !ok {
		return nil
	}
	cleaner, cleans := s.stores.Runs.(stores.RunEvictionCleaner)
	completer, completes := s.stores.Runs.(stores.RunEvictionCompleter)
	if !cleans && !completes {
		return nil
	}
	pending, err := lister.PendingEvictions(ctx)
	if err != nil {
		return fmt.Errorf("gohan: maintain pending evictions: %w", err)
	}
	if len(pending) == 0 {
		return nil
	}
	if cleans {
		if err := cleaner.CleanupEvictions(ctx, pending, eraser.EraseRuns); err != nil {
			return fmt.Errorf("gohan: maintain erase events: %w", err)
		}
		return nil
	}
	if _, err := eraser.EraseRuns(ctx, pending); err != nil {
		return fmt.Errorf("gohan: maintain erase events: %w", err)
	}
	if err := completer.CompleteRunEviction(ctx, pending); err != nil {
		return fmt.Errorf("gohan: maintain complete eviction: %w", err)
	}
	return nil
}

// maintainBackend runs the backend maintenance the host wired after the
// sweep, so partition upkeep only reaps what no tenant policy or hold
// protects.
func (s *Stack) maintainBackend(ctx context.Context) error {
	if s.backendMaintain == nil {
		return nil
	}
	if err := s.backendMaintain(ctx); err != nil {
		return fmt.Errorf("gohan: maintain backend: %w", err)
	}
	return nil
}

// sessionPurge purges through the session log's own cascade, but never
// while the session still has runs: eviction that was skipped whole for a
// missing event surface, or refused a run whose hold, lease or activity
// changed at mutation, leaves the session's records in place.
func (s *Stack) sessionPurge(purger stores.SessionRetentionPurger, runLister stores.SessionRunLister) stores.SessionPurge {
	return func(ctx context.Context, tenant, sessionID string) (int, error) {
		if runLister != nil {
			runs, err := runLister.SessionRuns(ctx, sessionID)
			if err != nil {
				return 0, fmt.Errorf("gohan: maintain purge runs session %s: %w", sessionID, err)
			}
			if len(runs) > 0 {
				return 0, nil
			}
		}
		return purger.PurgeSession(ctx, tenant, sessionID)
	}
}

// sessionEvict evicts the aging session's runs and cleans their events: the
// candidates are the session's live runs, a cleanup failure keeps the
// removed ids recoverable for the next pass, and a confirmed cleanup
// releases them.
func (s *Stack) sessionEvict(
	evictor stores.RunEvictor,
	eraser stores.EventEraser,
	runLister stores.SessionRunLister,
	reader stores.SessionRetentionReader,
	aging stores.RetentionAging,
	now time.Time,
) func(ctx context.Context, m stores.SessionMeta, cutoff time.Time) (int, error) {
	_, discovers := evictor.(stores.RunEvictionPendingLister)
	_, completes := evictor.(stores.RunEvictionCompleter)
	durable := discovers && completes
	return func(ctx context.Context, m stores.SessionMeta, cutoff time.Time) (int, error) {
		// The ids a previous pass left unconfirmed are retried directly:
		// their runs are already gone, so eviction cannot report them again.
		// A store with durable discovery already retried them before the
		// sweep; only the in-memory fallback is per session.
		if !durable {
			if pending := s.pendingEvictions(m.ID); len(pending) > 0 {
				if err := s.confirmEviction(ctx, eraser, evictor, m.ID, pending); err != nil {
					return 0, err
				}
			}
		}
		live, err := runLister.SessionRuns(ctx, m.ID)
		if err != nil {
			return 0, fmt.Errorf("gohan: maintain list runs session %s: %w", m.ID, err)
		}
		ids := make([]string, 0, len(live))
		for _, r := range live {
			ids = append(ids, r.RunID)
		}
		removed, err := evictor.EvictRuns(ctx, ids, s.evictionEligible(reader, aging, cutoff, now))
		if err != nil {
			return 0, fmt.Errorf("gohan: maintain evict runs session %s: %w", m.ID, err)
		}
		if len(removed) == 0 {
			return 0, nil
		}
		if !durable {
			s.retainEvictions(m.ID, removed)
		}
		if err := s.confirmEviction(ctx, eraser, evictor, m.ID, removed); err != nil {
			return 0, err
		}
		return len(removed), nil
	}
}

// confirmEviction cleans the named runs' events and releases the stack's
// recovery record: a failed erasure keeps the ids recoverable for the next
// pass, and a confirmed cleanup drops them. A store with the cleaner surface
// pins the ids across erase against a replacement run reusing one.
func (s *Stack) confirmEviction(
	ctx context.Context,
	eraser stores.EventEraser,
	evictor stores.RunEvictor,
	sessionID string,
	ids []string,
) error {
	if cleaner, ok := evictor.(stores.RunEvictionCleaner); ok {
		if err := cleaner.CleanupEvictions(ctx, ids, eraser.EraseRuns); err != nil {
			return fmt.Errorf("gohan: maintain erase events session %s: %w", sessionID, err)
		}
		s.releaseEvictions(sessionID, ids)
		return nil
	}
	if _, err := eraser.EraseRuns(ctx, ids); err != nil {
		return fmt.Errorf("gohan: maintain erase events session %s: %w", sessionID, err)
	}
	if completer, ok := evictor.(stores.RunEvictionCompleter); ok {
		if err := completer.CompleteRunEviction(ctx, ids); err != nil {
			return fmt.Errorf("gohan: maintain complete eviction session %s: %w", sessionID, err)
		}
	}
	s.releaseEvictions(sessionID, ids)
	return nil
}

// evictionEligible is the mutation-time recheck eviction runs per candidate:
// a terminal run, or a suspended one whose pending checkpoint expired, in a
// session that still ages and is neither held, pinned, archived nor kept by
// a live run or checkpoint. A session the log lost is fair game.
func (s *Stack) evictionEligible(
	reader stores.SessionRetentionReader,
	aging stores.RetentionAging,
	cutoff time.Time,
	now time.Time,
) func(ctx context.Context, run stores.Run) (bool, error) {
	return func(ctx context.Context, run stores.Run) (bool, error) {
		switch run.State {
		case stores.Finished, stores.Failed:
		case stores.Suspended:
			if s.stores.Checkpoints == nil {
				return false, nil
			}
			cp, _, err := s.stores.Checkpoints.PendingInput(ctx, run.RunID)
			switch {
			case err == nil:
				if cp.ExpiresAt.IsZero() || cp.ExpiresAt.After(now) {
					return false, nil
				}
			case errors.Is(err, stores.ErrCheckpointNotFound):
				// No checkpoint waits: the suspension expired with it.
			default:
				return false, fmt.Errorf("gohan: maintain evict checkpoint %s: %w", run.RunID, err)
			}
		default:
			return false, nil
		}
		meta, err := reader.RetentionSession(ctx, run.SessionID)
		if errors.Is(err, stores.ErrSessionNotFound) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("gohan: maintain evict check session %s: %w", run.SessionID, err)
		}
		if meta.Hold != "" || meta.Pinned || meta.Archived || meta.LastActivity.After(cutoff) {
			return false, nil
		}
		if aging != nil {
			kept, err := aging.Kept(ctx, run.SessionID, now)
			if err != nil {
				return false, fmt.Errorf("gohan: maintain evict keep session %s: %w", run.SessionID, err)
			}
			if kept {
				return false, nil
			}
		}
		return true, nil
	}
}

// sessionEvents drops the unheld session's events older than the tenant's
// Conversation cutoff, run by run.
func (s *Stack) sessionEvents(runLister stores.SessionRunLister, expirer stores.RunEventExpirer) func(ctx context.Context, m stores.SessionMeta, olderThan time.Time) (int, error) {
	return func(ctx context.Context, m stores.SessionMeta, olderThan time.Time) (int, error) {
		runs, err := runLister.SessionRuns(ctx, m.ID)
		if err != nil {
			return 0, fmt.Errorf("gohan: maintain list runs session %s: %w", m.ID, err)
		}
		ids := make([]string, 0, len(runs))
		for _, r := range runs {
			ids = append(ids, r.RunID)
		}
		if len(ids) == 0 {
			return 0, nil
		}
		n, err := expirer.ExpireRuns(ctx, ids, olderThan)
		if err != nil {
			return 0, fmt.Errorf("gohan: maintain expire events session %s: %w", m.ID, err)
		}
		return n, nil
	}
}

// retentionAging answers the sweep's keep check from the stack's runs and
// checkpoints: a leased Running or Resuming run keeps its session, and a
// suspended one keeps it until its pending checkpoint's expiry passes.
type retentionAging struct {
	runs        stores.SessionRunLister
	checkpoints stores.Checkpoints
}

func (a retentionAging) Kept(ctx context.Context, sessionID string, now time.Time) (bool, error) {
	runs, err := a.runs.SessionRuns(ctx, sessionID)
	if err != nil {
		return false, fmt.Errorf("gohan: maintain aging session %s: %w", sessionID, err)
	}
	for _, r := range runs {
		switch r.State {
		case stores.Running, stores.Resuming:
			if stores.RunActive(r, now) {
				return true, nil
			}
		case stores.Suspended:
			cp, _, err := a.checkpoints.PendingInput(ctx, r.RunID)
			switch {
			case err == nil:
				if cp.ExpiresAt.IsZero() || cp.ExpiresAt.After(now) {
					return true, nil
				}
			case errors.Is(err, stores.ErrCheckpointNotFound):
				// No checkpoint waits: the suspension expired with it.
			default:
				return false, fmt.Errorf("gohan: maintain aging checkpoint %s: %w", r.RunID, err)
			}
		}
	}
	return false, nil
}

// pendingEvictions lists the evicted run ids whose event cleanup an earlier
// pass never confirmed, so the next pass retries their cleanup directly.
func (s *Stack) pendingEvictions(sessionID string) []string {
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()
	set := s.retentionPending[sessionID]
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// retainEvictions keeps the ids recoverable until their cleanup confirms.
func (s *Stack) retainEvictions(sessionID string, ids []string) {
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()
	set := s.retentionPending[sessionID]
	if set == nil {
		set = make(map[string]struct{}, len(ids))
		s.retentionPending[sessionID] = set
	}
	for _, id := range ids {
		set[id] = struct{}{}
	}
}

// releaseEvictions drops the ids whose event cleanup confirmed.
func (s *Stack) releaseEvictions(sessionID string, ids []string) {
	s.retentionMu.Lock()
	defer s.retentionMu.Unlock()
	set := s.retentionPending[sessionID]
	for _, id := range ids {
		delete(set, id)
	}
	if len(set) == 0 {
		delete(s.retentionPending, sessionID)
	}
}
