package stores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// AuditPurge marks the per-tenant record the retention sweep appends with
// the policy in force and the per-store counts. It carries no content.
const AuditPurge AuditKind = "purge"

// ErrRetentionAuditShort is returned when a policy sets the Audit tier
// shorter than the Conversation tier; Build refuses such a policy.
var ErrRetentionAuditShort = errors.New("gohan: audit retention is shorter than conversation")

// RetentionPolicy is one stack's retention: the Conversation tier covers
// everything keyed by a session, the Working tier notes and subject memory,
// the Audit tier the decision trail. A zero Conversation tier is zero
// retention: the conversation records go at Finish.
type RetentionPolicy struct {
	Conversation time.Duration
	Working      time.Duration
	Audit        time.Duration
}

// Validate reports a policy the stack refuses to build. A zero Working or
// Audit tier keeps that tier forever.
func (p RetentionPolicy) Validate() error {
	if p.Audit < p.Conversation {
		return fmt.Errorf("%w: audit %s < conversation %s", ErrRetentionAuditShort, p.Audit, p.Conversation)
	}
	return nil
}

// DefaultRetentionPolicy is the stack default: conversations 90 days,
// working records 180 days, the decision trail two years. A RetentionSource
// can override it per tenant.
var DefaultRetentionPolicy = RetentionPolicy{
	Conversation: 90 * 24 * time.Hour,
	Working:      180 * 24 * time.Hour,
	Audit:        2 * 366 * 24 * time.Hour,
}

// RetentionSource overrides the stack policy per tenant. A false second
// result keeps the stack default.
type RetentionSource interface {
	Retention(ctx context.Context, tenant string) (RetentionPolicy, bool)
}

// MaintainReport sums one sweep: per-store purged record counts and the
// sessions a hold kept.
type MaintainReport struct {
	Purged map[string]int
	Held   int
}

// SessionRetentionLister lists a tenant's sessions with the metadata
// retention judges on. Consumer-owned: the session log adapter implements it.
type SessionRetentionLister interface {
	RetentionSessions(ctx context.Context, tenant string) ([]SessionMeta, error)
}

// SessionRetentionReader is the optional single-read surface on a SessionLog:
// RetentionSession returns one session's metadata for retention decisions
// and reports ErrSessionNotFound when the log lost it. Run eviction reads it
// for the mutation-time recheck; a log without the reader skips eviction
// whole, and session purges, event expiry and backend maintenance still run.
type SessionRetentionReader interface {
	RetentionSession(ctx context.Context, sessionID string) (SessionMeta, error)
}

// SessionRetentionPurger is the optional maintenance surface on a SessionLog:
// it removes one session and its dependents through the ordinary cascade with
// no caller principal and writes no erasure record. A held session is kept and
// reports nothing removed.
type SessionRetentionPurger interface {
	PurgeSession(ctx context.Context, tenant, sessionID string) (int, error)
}

// SessionRunLister is the optional read surface on Runs: it lists a session's
// runs. Retention uses it to age a session and to pick expiry candidates.
type SessionRunLister interface {
	SessionRuns(ctx context.Context, sessionID string) ([]Run, error)
}

// RunEvictor is the optional eviction surface on Runs. EvictRuns removes the
// named runs, their operation-index aliases and still-pending notices, calls
// stillEligible for each run before its removal, and reports the ids it
// removed. A removed id is reported again by a later call for the same
// sessions until RunEvictionCompleter clears it.
type RunEvictor interface {
	EvictRuns(
		ctx context.Context,
		runIDs []string,
		stillEligible func(ctx context.Context, run Run) (bool, error),
	) ([]string, error)
}

// RunEvictionCompleter is the optional confirmation surface on Runs: it
// clears the eviction record of the named ids once their event cleanup
// succeeded.
type RunEvictionCompleter interface {
	CompleteRunEviction(ctx context.Context, runIDs []string) error
}

// RunEvictionPendingLister is the optional discovery surface on Runs: it
// reports the evicted run ids whose event cleanup is still unconfirmed, so a
// later retention pass, including one on another stack, retries them. A store
// without the surface leaves the stack to remember pending ids itself.
type RunEvictionPendingLister interface {
	PendingEvictions(ctx context.Context) ([]string, error)
}

// RunEvictionCleaner is the optional cleanup surface on Runs. CleanupEvictions
// pins the named pending eviction ids against Start reuse and overlapping
// cleanups, calls erase without holding the store lock, releases the pins on
// every exit, and clears the records only when erase succeeds. A store without
// the surface falls back to erasing events and completing the eviction
// through RunEvictionCompleter.
type RunEvictionCleaner interface {
	CleanupEvictions(ctx context.Context, runIDs []string, erase func(context.Context, []string) (int, error)) error
}

// RunEventExpirer is the optional surface on EventLog: it drops the events of
// the named runs recorded before olderThan and keeps each run's sequence entry
// and compaction fingerprints.
type RunEventExpirer interface {
	ExpireRuns(ctx context.Context, runIDs []string, olderThan time.Time) (int, error)
}

// RetentionAging answers whether a session must be kept despite its age: a
// Running run never ages and a Suspended one is kept until its checkpoint's
// ExpiresAt passes. Consumer-owned: the runs and checkpoint adapters
// implement it.
type RetentionAging interface {
	Kept(ctx context.Context, sessionID string, now time.Time) (bool, error)
}

// SessionPurge deletes one store's conversation-tier records for a session
// and reports how many records it removed.
type SessionPurge func(ctx context.Context, tenant, sessionID string) (int, error)

// NamedPurge pairs a session purge with the store key that names its count
// in the purge audit record.
type NamedPurge struct {
	Store string
	Purge SessionPurge
}

// TierPurge deletes one store's tenant-scoped records older than cut and
// reports how many it removed. The Working tier uses it for notes and
// subject memory.
type TierPurge struct {
	Store string
	Purge func(ctx context.Context, tenant string, olderThan time.Time) (int, error)
}

// RetentionDeps injects everything the sweep needs. Stack.Maintain builds one
// per pass from the stack's built stores; tests drive the sweep with fakes
// and the injected clock.
type RetentionDeps struct {
	Now func() time.Time
	// Tenants lists the tenants to sweep.
	Tenants  func(ctx context.Context) ([]string, error)
	Sessions SessionRetentionLister
	Aging    RetentionAging
	Source   RetentionSource
	// Session holds one entry per conversation-tier store.
	Session []NamedPurge
	// Evict, when wired, removes the aging session's finished runs before
	// the session purges run and reports how many it removed.
	Evict func(ctx context.Context, m SessionMeta, cutoff time.Time) (int, error)
	// Events, when wired, drops the events of an unheld session's runs
	// that are older than the tenant's Conversation cutoff and reports
	// how many.
	Events func(ctx context.Context, m SessionMeta, olderThan time.Time) (int, error)
	// Working holds the Working-tier stores, typically notes and subject
	// memory.
	Working []TierPurge
	Trail   AuditLog
}

func retentionPolicy(ctx context.Context, deps RetentionDeps, def RetentionPolicy, tenant string) (RetentionPolicy, error) {
	policy := def
	if deps.Source != nil {
		if p, ok := deps.Source.Retention(ctx, tenant); ok {
			policy = p
		}
	}
	if err := policy.Validate(); err != nil {
		return RetentionPolicy{}, fmt.Errorf("gohan: retention %s: %w", tenant, err)
	}
	return policy, nil
}

// Sweep runs every store's purge tenant by tenant under the tenant's
// policy: conversation-tier stores purge session by session from
// SessionMeta.LastActivity, Working and Audit tiers purge by their own
// clock, held sessions are skipped and counted in Held. One purge audit
// record per tenant carries the policy and the per-store counts.
func Sweep(ctx context.Context, deps RetentionDeps, def RetentionPolicy) (MaintainReport, error) {
	if err := def.Validate(); err != nil {
		return MaintainReport{}, err
	}
	if deps.Now == nil {
		return MaintainReport{}, errors.New("gohan: retention sweep needs a clock")
	}
	now := deps.Now()
	report := MaintainReport{Purged: map[string]int{}}
	tenants, err := deps.Tenants(ctx)
	if err != nil {
		return report, fmt.Errorf("gohan: retention tenants: %w", err)
	}
	for _, tenant := range tenants {
		if err := ctx.Err(); err != nil {
			return report, fmt.Errorf("gohan: retention sweep: %w", err)
		}
		policy, err := retentionPolicy(ctx, deps, def, tenant)
		if err != nil {
			return report, err
		}
		if err := sweepTenant(ctx, deps, now, policy, tenant, &report); err != nil {
			return report, err
		}
	}
	return report, nil
}

func sweepTenant(ctx context.Context, deps RetentionDeps, now time.Time, policy RetentionPolicy, tenant string, report *MaintainReport) error {
	counts := map[string]int{}
	held := 0
	sessions, err := deps.Sessions.RetentionSessions(ctx, tenant)
	if err != nil {
		return fmt.Errorf("gohan: retention sessions %s: %w", tenant, err)
	}
	for _, m := range sessions {
		if m.Hold != "" {
			held++
			continue
		}
		if m.Pinned || m.Archived {
			continue
		}
		if deps.Aging != nil {
			kept, err := deps.Aging.Kept(ctx, m.ID, now)
			if err != nil {
				return fmt.Errorf("gohan: retention aging %s: %w", m.ID, err)
			}
			if kept {
				continue
			}
		}
		cutoff := now.Add(-policy.Conversation)
		if now.Sub(m.LastActivity) < policy.Conversation {
			if deps.Events != nil {
				n, err := deps.Events(ctx, m, cutoff)
				if err != nil {
					return fmt.Errorf("gohan: retention expire session %s: %w", m.ID, err)
				}
				if n > 0 {
					counts["events"] += n
				}
			}
			continue
		}
		if deps.Evict != nil {
			n, err := deps.Evict(ctx, m, cutoff)
			if err != nil {
				return fmt.Errorf("gohan: retention evict session %s: %w", m.ID, err)
			}
			if n > 0 {
				counts["runs"] += n
			}
		}
		for _, d := range deps.Session {
			n, err := d.Purge(ctx, tenant, m.ID)
			if err != nil {
				return fmt.Errorf("gohan: retention purge %s session %s: %w", d.Store, m.ID, err)
			}
			if n > 0 {
				counts[d.Store] += n
			}
		}
	}
	if policy.Working > 0 {
		if err := purgeTier(ctx, deps.Working, tenant, now.Add(-policy.Working), counts); err != nil {
			return err
		}
	}
	if policy.Audit > 0 && deps.Trail != nil {
		n, err := deps.Trail.Purge(ctx, tenant, now.Add(-policy.Audit))
		if err != nil {
			return fmt.Errorf("gohan: retention audit %s: %w", tenant, err)
		}
		if n > 0 {
			counts["audit"] += n
		}
	}
	for store, n := range counts {
		if n > 0 {
			report.Purged[store] += n
		}
	}
	report.Held += held
	if deps.Trail == nil {
		return nil
	}
	detail, err := json.Marshal(map[string]any{
		"policy": policy,
		"purged": counts,
		"held":   held,
	})
	if err != nil {
		return fmt.Errorf("gohan: retention detail %s: %w", tenant, err)
	}
	if err := deps.Trail.Append(ctx, AuditRecord{
		Kind:     AuditPurge,
		Tenant:   tenant,
		Decision: string(detail),
	}); err != nil {
		return fmt.Errorf("gohan: retention record %s: %w", tenant, err)
	}
	return nil
}

func purgeTier(ctx context.Context, purges []TierPurge, tenant string, olderThan time.Time, counts map[string]int) error {
	for _, d := range purges {
		n, err := d.Purge(ctx, tenant, olderThan)
		if err != nil {
			return fmt.Errorf("gohan: retention purge %s: %w", d.Store, err)
		}
		if n > 0 {
			counts[d.Store] += n
		}
	}
	return nil
}

// PurgeEphemeral deletes a finished session's conversation tier when its
// tenant policy has zero Conversation retention. The harness calls it at
// Finish; the audit trail is untouched.
func PurgeEphemeral(ctx context.Context, deps RetentionDeps, def RetentionPolicy, tenant, sessionID string) error {
	policy, err := retentionPolicy(ctx, deps, def, tenant)
	if err != nil {
		return err
	}
	if policy.Conversation > 0 {
		return nil
	}
	for _, d := range deps.Session {
		if _, err := d.Purge(ctx, tenant, sessionID); err != nil {
			return fmt.Errorf("gohan: ephemeral purge %s session %s: %w", d.Store, sessionID, err)
		}
	}
	return nil
}
