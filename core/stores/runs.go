package stores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// ErrRunNotFound reports a run id or operation id no run in the store
// carries.
var ErrRunNotFound = errors.New("gohan: run not found")

// OperationExistsError reports a duplicate OperationID and carries the
// existing run's id so the caller can read its recorded result through
// ByOperation. It satisfies errors.Is against types.ErrOperationExists.
type OperationExistsError struct {
	RunID string
}

func (e OperationExistsError) Error() string {
	return "gohan: operation id already recorded"
}

func (e OperationExistsError) Is(target error) bool {
	return target == types.ErrOperationExists
}

// ErrRunIDExists reports a Start whose RunID is already recorded on a
// different session or still awaits eviction cleanup. Run ids are
// caller-minted; reusing one across sessions would corrupt the by-operation
// and by-session aliases, and reusing one whose events are pending cleanup
// would let the cleanup erase the replacement's events.
var ErrRunIDExists = errors.New("gohan: run id already recorded")

// ErrGenerationExhausted reports the lease generation counter at its last
// value. No run is addressable here, so this is not a run-state refusal.
var ErrGenerationExhausted = errors.New("gohan: lease generation space exhausted")

// RunState is the lifecycle state of a run.
type RunState int

const (
	Running RunState = iota
	Suspended
	Resuming
	Finished
	Failed
)

// Run is one stored run row. Seq is the session-log version the run's last
// turn came from; Pending carries tool calls awaiting results across a
// turn boundary. NoticeEndpoint is the run's notice destination, kept for
// its whole lifetime so a resumed run records notices to the same place;
// notices carry it in-process only, never in the body.
type Run struct {
	SessionID      string
	RunID          string
	RootRunID      string
	ParentRunID    string
	Depth          int
	Flow           string
	Backend        string
	OperationID    string
	Mode           types.RunMode
	State          RunState
	Uncertain      []types.CallKey
	Turn           int
	Seq            int64
	Pending        []types.ToolUse
	AdmittedCalls  []string
	Cost           float64
	Tokens         int64 // spent token total, cumulative across suspensions
	ResultRef      string
	StartedAt      time.Time
	Heartbeat      time.Time
	NoticeEndpoint string
}

const (
	LeaseTTL       = 30 * time.Second
	HeartbeatEvery = 10 * time.Second
	ReaperEvery    = 60 * time.Second
)

// Lease is the store-minted proof that a pod drives a run. Expires is
// store time and informational: callers pass durations, never instants.
type Lease struct {
	RunID      string
	Generation uint64
	Expires    time.Time
}

// Runs persists run rows and their leases. Heartbeat, Reclaim, the signal
// mailbox (Signal, Drain) and the notice outbox (Notices, AckNotice) are
// sibling concerns layered on the same store.
type Runs interface {
	// Start records a new run and mints its lease. RunID is caller-minted
	// and stays unique per session: a Start whose RunID is already
	// recorded on a different session, or still awaits eviction cleanup,
	// is refused with ErrRunIDExists.
	Start(ctx context.Context, r Run, ttl time.Duration) (Lease, error)
	Heartbeat(ctx context.Context, l Lease) (Lease, error)
	Suspend(ctx context.Context, l Lease, t types.ResumeToken) error
	Resuming(ctx context.Context, runID string, ttl time.Duration) (Lease, error)
	Finish(ctx context.Context, l Lease, state RunState, uncertain []types.CallKey, resultRef string) error
	ByOperation(ctx context.Context, tenant, operationID string) (Run, error)
	Stale(ctx context.Context, staleAfter time.Duration, limit int) ([]Run, error)
	Reclaim(ctx context.Context, r Run, ttl time.Duration) (Lease, error)
	Signal(ctx context.Context, runID string, s Signal) error
	Drain(ctx context.Context, l Lease) ([]Signal, error)
	Notices(ctx context.Context, limit int) ([]types.RunNotice, error)
	AckNotice(ctx context.Context, id string) error
}

// SignalKind distinguishes a cancellation from a steering message.
type SignalKind int

const (
	SignalCancel SignalKind = iota
	SignalSteer
)

// Signal is one mailbox entry for a run. At is store time.
type Signal struct {
	Kind    SignalKind
	Message types.Message
	At      time.Time
}

// MaxPendingSignals bounds a run's mailbox; a full mailbox rejects with
// types.ErrMailboxFull.
const MaxPendingSignals = 10

// PreemptedLister is an optional interface on Runs. When the store
// implements it, Recover resumes preempted runs first; otherwise they wait
// for a client decision or expire with their checkpoint.
type PreemptedLister interface {
	Preempted(ctx context.Context, limit int) ([]Run, error)
}

type runRecord struct {
	run     Run
	raw     []byte
	lease   Lease
	ttl     time.Duration
	token   types.ResumeToken
	reason  types.SuspendReason
	live    bool
	signals []Signal
}

// MemoryRuns is the in-memory Runs reference implementation. The store
// clock is authoritative for StartedAt, Heartbeat and lease expiry: a
// caller with a skewed clock cannot shorten or extend anyone's lease.
type MemoryRuns struct {
	mu             sync.Mutex
	runs           map[string]*runRecord
	byOp           map[string]string
	onSess         map[string]string
	bySess         map[string]map[string]struct{}
	erasedRuns     map[string]string
	evictedRuns    map[string]string
	evictionClaims map[string]struct{}
	now            func() time.Time
	info           RunInfoSource
	generation     uint64
	schemas        *SchemaRegistry
	region         string

	// events, when wired, is the erasure surface the session cascade uses
	// to drop a session's run events with no erasure record.
	events EventEraser

	notices   []*noticeEntry
	noticeSeq uint64
}

type MemoryRunOption func(*MemoryRuns)

// WithMemoryRunClock replaces the store clock. Leases, staleness and the
// heartbeat compare against it, so tests drive time through it.
func WithMemoryRunClock(now func() time.Time) MemoryRunOption {
	return func(s *MemoryRuns) { s.now = now }
}

// WithMemoryRunInfo injects the run info extractor used to scope an
// operation id to its tenant.
func WithMemoryRunInfo(src RunInfoSource) MemoryRunOption {
	return func(s *MemoryRuns) { s.info = src }
}

// WithMemoryRunSchemas injects the schema registry run reads decode
// through.
func WithMemoryRunSchemas(reg *SchemaRegistry) MemoryRunOption {
	return func(s *MemoryRuns) { s.schemas = reg }
}

func WithMemoryRunRegion(region string) MemoryRunOption {
	return func(s *MemoryRuns) { s.region = region }
}

// WithMemoryRunEvents wires the event log erasure surface the session
// cascade uses: removing a session erases its runs' events with no erasure
// record. Unwired, the cascade drops rows, aliases and notices only.
func WithMemoryRunEvents(events EventEraser) MemoryRunOption {
	return func(s *MemoryRuns) { s.events = events }
}

func (s *MemoryRuns) Region() string { return s.region }

func NewMemoryRuns(opts ...MemoryRunOption) *MemoryRuns {
	s := &MemoryRuns{
		runs:           map[string]*runRecord{},
		byOp:           map[string]string{},
		onSess:         map[string]string{},
		bySess:         map[string]map[string]struct{}{},
		erasedRuns:     map[string]string{},
		evictedRuns:    map[string]string{},
		evictionClaims: map[string]struct{}{},
		now:            time.Now,
		schemas:        NewSchemaRegistry(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *MemoryRuns) tenant(ctx context.Context) string {
	if s.info == nil {
		return ""
	}
	ri, _ := s.info(ctx)
	return ri.Principal.Tenant
}

func cloneRun(r Run) Run {
	r.Uncertain = append([]types.CallKey(nil), r.Uncertain...)
	r.Pending = append([]types.ToolUse(nil), r.Pending...)
	r.AdmittedCalls = cloneRunIDs(r.AdmittedCalls)
	return r
}

// cloneRunIDs copies admitted call ids while keeping nil (no progress
// record) apart from a recorded but empty list.
func cloneRunIDs(ids []string) []string {
	if ids == nil {
		return nil
	}
	out := make([]string, len(ids))
	copy(out, ids)
	return out
}

// encodeRunLocked persists rec.run's envelope bytes after a mutation. The
// envelope is the record as stored; the typed row stays the working copy.
func (s *MemoryRuns) encodeRunLocked(rec *runRecord) error {
	raw, err := encodeEnvelope("Run", rec.run)
	if err != nil {
		return err
	}
	rec.raw = raw
	return nil
}

// decodeRun reads the record's envelope through the registry. The stored
// bytes are never rewritten.
func (s *MemoryRuns) decodeRun(ctx context.Context, rec *runRecord) (Run, error) {
	var env RecordEnvelope
	if err := json.Unmarshal(rec.raw, &env); err != nil {
		return Run{}, fmt.Errorf("decode Run envelope: %w", err)
	}
	run, err := DecodeRecord[Run](ctx, s.schemas, env)
	if err != nil {
		return Run{}, err
	}
	return cloneRun(run), nil
}

// SeedRecord installs envelope as the stored bytes of identity, so the next
// public read consumes them as persisted bytes. Seeding bypasses lease
// checks: fixtures replay historical bytes, not client writes.
func (s *MemoryRuns) SeedRecord(_ context.Context, identity string, envelope RecordEnvelope) error {
	raw, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("seed %s: %w", identity, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.runSlot(identity)
	if err != nil {
		return err
	}
	rec.raw = raw
	return nil
}

// StoredRecord returns the stored bytes of identity unchanged.
func (s *MemoryRuns) StoredRecord(_ context.Context, identity string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.runSlot(identity)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), rec.raw...), nil
}

// runSlot resolves a "run/<id>" identity. Run ids must not carry a slash.
func (s *MemoryRuns) runSlot(identity string) (*runRecord, error) {
	runID, ok := strings.CutPrefix(identity, "run/")
	if !ok || runID == "" || strings.Contains(runID, "/") {
		return nil, fmt.Errorf("record identity %s: not a run identity", identity)
	}
	rec, ok := s.runs[runID]
	if !ok {
		return nil, fmt.Errorf("record identity %s: not found", identity)
	}
	return rec, nil
}

func (rec *runRecord) expiredAt(now time.Time) bool {
	return !rec.lease.Expires.IsZero() && !now.Before(rec.lease.Expires)
}

func (s *MemoryRuns) nextGenerationLocked() (uint64, error) {
	if s.generation == ^uint64(0) {
		return 0, ErrGenerationExhausted
	}
	s.generation++
	return s.generation, nil
}

// Start records a new run and mints its lease. It fails with
// types.ErrRunActive while the session holds an unexpired lease, with
// OperationExistsError when the operation id is already recorded for the
// tenant, and with ErrRunIDExists when the caller reuses a recorded run id
// on a different session or one whose eviction or cleanup is still pending.
func (s *MemoryRuns) Start(ctx context.Context, r Run, ttl time.Duration) (Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tenant := s.tenant(ctx)
	now := s.now()
	// A duplicate operation id wins over the active-session refusal: the
	// caller reattaches to the recorded run instead of being refused.
	opKey := tenant + "\x00" + r.OperationID
	if r.OperationID != "" {
		if runID, ok := s.byOp[opKey]; ok {
			return Lease{}, OperationExistsError{RunID: runID}
		}
	}
	if prev, exists := s.runs[r.RunID]; exists && prev.run.SessionID != r.SessionID {
		// The same id restarting on its own session is a lease refresh; on
		// another session it steals the by-operation and by-session aliases.
		return Lease{}, fmt.Errorf("%w: run %s", ErrRunIDExists, r.RunID)
	}
	// A pending eviction or an in-flight cleanup still names this id: a
	// replacement would lose its events when the cleanup erases the id.
	if _, pending := s.evictedRuns[r.RunID]; pending {
		return Lease{}, fmt.Errorf("%w: run %s awaits eviction cleanup", ErrRunIDExists, r.RunID)
	}
	if _, claimed := s.evictionClaims[r.RunID]; claimed {
		return Lease{}, fmt.Errorf("%w: run %s awaits eviction cleanup", ErrRunIDExists, r.RunID)
	}
	if owner, live := s.liveSessionOwnerLocked(r.SessionID, now); live {
		return Lease{}, fmt.Errorf("%w: run %s", types.ErrRunActive, owner)
	}
	generation, err := s.nextGenerationLocked()
	if err != nil {
		return Lease{}, err
	}
	now = s.now()
	r.State = Running
	r.StartedAt = now
	r.Heartbeat = now
	rec := &runRecord{
		run:   cloneRun(r),
		ttl:   ttl,
		lease: Lease{RunID: r.RunID, Generation: generation, Expires: now.Add(ttl)},
		live:  true,
	}

	s.runs[r.RunID] = rec
	s.onSess[r.SessionID] = r.RunID
	if s.bySess[r.SessionID] == nil {
		s.bySess[r.SessionID] = map[string]struct{}{}
	}
	s.bySess[r.SessionID][r.RunID] = struct{}{}
	if r.OperationID != "" {
		s.byOp[opKey] = r.RunID
	}
	if err := s.encodeRunLocked(rec); err != nil {
		return Lease{}, err
	}
	return rec.lease, nil
}

// active reports whether the run is either leased or in a state a later
// operation still drives.
func (rec *runRecord) active(now time.Time) bool {
	switch rec.run.State {
	case Running, Resuming:
		return !rec.expiredAt(now)
	case Suspended:
		return false
	default:
		return false
	}
}

// liveSessionOwnerLocked reports the run id a live lease holds sessionID
// with on the store clock. One predicate gates Start, Resuming, Reclaim
// and ResumingCheckpoint so every acquisition refuses the same owner.
func (s *MemoryRuns) liveSessionOwnerLocked(sessionID string, now time.Time) (string, bool) {
	runID, ok := s.onSess[sessionID]
	if !ok {
		return "", false
	}
	rec := s.runs[runID]
	if rec == nil || !rec.active(now) {
		return "", false
	}
	return runID, true
}

// ByOperation returns the run recorded for the tenant and operation id.
// The mapping survives Finish so a caller can read a recorded ResultRef.
func (s *MemoryRuns) ByOperation(ctx context.Context, tenant, operationID string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runID, ok := s.byOp[tenant+"\x00"+operationID]
	if !ok {
		return Run{}, fmt.Errorf("%w: operation %s", ErrRunNotFound, operationID)
	}
	return s.decodeRun(ctx, s.runs[runID])
}

// RunActive reports whether the run row is active: state Running or
// Resuming with a heartbeat the lease TTL still covers at now. The
// store-clock check lives in each store; callers without one judge
// liveness through this rule.
func RunActive(r Run, now time.Time) bool {
	switch r.State {
	case Running, Resuming:
		return r.Heartbeat.Add(LeaseTTL).After(now)
	default:
		return false
	}
}

// RunForSession returns the run the session currently drives: state
// Running or Resuming with a live lease on the store clock. A suspended,
// terminal or lease-expired run reports ErrRunNotFound, so a caller
// cannot name a run no pod is driving.
func (s *MemoryRuns) RunForSession(ctx context.Context, sessionID string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runID, ok := s.onSess[sessionID]
	if !ok {
		return Run{}, fmt.Errorf("%w: session %s", ErrRunNotFound, sessionID)
	}
	rec := s.runs[runID]
	now := s.now()
	if rec == nil || (rec.run.State != Running && rec.run.State != Resuming) || rec.expiredAt(now) {
		return Run{}, fmt.Errorf("%w: session %s", ErrRunNotFound, sessionID)
	}
	return s.decodeRun(ctx, rec)
}

// ByID returns the run with the given id in any state, including finished
// and failed ones. Cross-pod inspection reads through it; like
// PreemptedLister it is an optional surface on Runs, discovered by type
// assertion.
func (s *MemoryRuns) ByID(ctx context.Context, runID string) (Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.runs[runID]
	if !ok {
		return Run{}, fmt.Errorf("%w: run %s", ErrRunNotFound, runID)
	}
	return s.decodeRun(ctx, rec)
}

// Resuming takes a fresh lease on a suspended run and marks it Resuming, so
// a crash after this point leaves a stale Resuming run Stale lists. A live
// competitor in the session refuses the resume without touching either run.
func (s *MemoryRuns) Resuming(ctx context.Context, runID string, ttl time.Duration) (Lease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.runs[runID]
	if !ok {
		return Lease{}, fmt.Errorf("%w: run %s", ErrRunNotFound, runID)
	}
	if rec.run.State != Suspended {
		return Lease{}, fmt.Errorf("%w: run %s is %v", types.ErrRunNotActive, runID, rec.run.State)
	}
	now := s.now()
	if owner, live := s.liveSessionOwnerLocked(rec.run.SessionID, now); live {
		return Lease{}, fmt.Errorf("%w: run %s", types.ErrRunActive, owner)
	}
	if err := s.resumeLeaseLocked(rec, runID, now, ttl); err != nil {
		return Lease{}, err
	}
	return rec.lease, nil

}

// Stale lists up to limit runs whose heartbeat is older than staleAfter by
// the store's clock, in heartbeat order, covering Running and Resuming so
// both are reclaimable.
func (s *MemoryRuns) Stale(ctx context.Context, staleAfter time.Duration, limit int) ([]Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit < 0 {
		limit = 0
	}
	cutoff := s.now().Add(-staleAfter)
	var stale []Run
	for _, rec := range s.runs {
		if rec.run.State != Running && rec.run.State != Resuming {
			continue
		}
		if rec.run.Heartbeat.After(cutoff) {
			continue
		}
		run, err := s.decodeRun(ctx, rec)
		if err != nil {
			return nil, err
		}
		stale = append(stale, run)
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].Heartbeat.Before(stale[j].Heartbeat) })
	if len(stale) > limit {
		stale = stale[:limit]
	}
	return stale, nil
}

// SessionLease implements SessionLeaseProbe: the same live-lease predicate
// SessionLeaseActive answers, with an explicit error slot so the session
// store can tell "no live lease" from "the probe failed".
func (s *MemoryRuns) SessionLease(ctx context.Context, sessionID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runID, ok := s.onSess[sessionID]
	if !ok {
		return false, nil
	}
	rec := s.runs[runID]
	return rec.active(s.now()), nil
}

// SessionLeaseActive answers whether the session currently holds a live run
// lease. The session store consults it before a fork or a delete.
func (s *MemoryRuns) SessionLeaseActive(ctx context.Context, sessionID string) bool {
	held, _ := s.SessionLease(ctx, sessionID)
	return held
}

func (s *MemoryRuns) heldLocked(l Lease) (*runRecord, error) {
	rec, ok := s.runs[l.RunID]
	if !ok {
		return nil, fmt.Errorf("%w: run %s", ErrRunNotFound, l.RunID)
	}
	if rec.lease.RunID != l.RunID || rec.lease.Generation != l.Generation ||
		l.Generation == 0 || !rec.live || rec.expiredAt(s.now()) {
		return nil, fmt.Errorf("%w: run %s", types.ErrRunNotActive, l.RunID)
	}
	return rec, nil
}

// SessionRuns implements SessionRunLister: the stored rows of one session in
// any state, clones, sorted by run id. Retention ages sessions and picks
// expiry candidates through it.
func (s *MemoryRuns) SessionRuns(ctx context.Context, sessionID string) ([]Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runIDs := make([]string, 0, len(s.bySess[sessionID]))
	for runID := range s.bySess[sessionID] {
		runIDs = append(runIDs, runID)
	}
	sort.Strings(runIDs)
	runs := make([]Run, 0, len(runIDs))
	for _, runID := range runIDs {
		run, err := s.decodeRun(ctx, s.runs[runID])
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// EvictRuns implements RunEvictor: it removes the named runs whose state and
// lease generation still match the snapshot taken before stillEligible ran
// and whose session holds no live lease at recheck time, together with their
// operation-index aliases, session aliases and notice outbox entries. The
// predicate runs with no store lock held: the session log takes this store's
// lock while answering, so the lock order stays session log then runs. Every
// removed id is recorded with its session and reported again by a later call
// until CompleteRunEviction clears it, so a failed event cleanup leaves the
// id recoverable instead of stranded.
func (s *MemoryRuns) EvictRuns(
	ctx context.Context,
	runIDs []string,
	stillEligible func(ctx context.Context, run Run) (bool, error),
) ([]string, error) {
	type evictSnapshot struct {
		run        Run
		generation uint64
	}
	s.mu.Lock()
	named := make([]string, 0, len(runIDs))
	snapshots := make(map[string]evictSnapshot, len(runIDs))
	var pending []string
	seen := make(map[string]struct{}, len(runIDs))
	for _, runID := range runIDs {
		if _, dup := seen[runID]; dup {
			continue
		}
		seen[runID] = struct{}{}
		named = append(named, runID)
		rec, ok := s.runs[runID]
		if !ok {
			if _, awaiting := s.evictedRuns[runID]; awaiting {
				// The row is gone and its event cleanup is still
				// unconfirmed: report the id again, ahead of the new
				// removals.
				pending = append(pending, runID)
			}
			continue
		}
		snapshots[runID] = evictSnapshot{run: cloneRun(rec.run), generation: rec.lease.Generation}
	}
	s.mu.Unlock()

	var eligibleIDs []string
	for _, runID := range named {
		snap, ok := snapshots[runID]
		if !ok {
			continue
		}
		eligible, err := stillEligible(ctx, snap.run)
		if err != nil {
			return nil, err
		}
		if eligible {
			eligibleIDs = append(eligibleIDs, runID)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	removed := make(map[string]string, len(eligibleIDs))
	for _, runID := range eligibleIDs {
		snap := snapshots[runID]
		rec, ok := s.runs[runID]
		if !ok || rec.run.State != snap.run.State || rec.lease.Generation != snap.generation {
			continue
		}
		if _, live := s.liveSessionOwnerLocked(rec.run.SessionID, s.now()); live {
			continue
		}
		removed[runID] = rec.run.SessionID
	}
	if len(removed) > 0 {
		s.dropRunsLocked(removed)
		for runID, sessionID := range removed {
			s.evictedRuns[runID] = sessionID
		}
	}
	out := append([]string(nil), pending...)
	for runID := range removed {
		out = append(out, runID)
	}
	sort.Strings(out)
	return slices.Compact(out), nil
}

// PendingEvictions implements RunEvictionPendingLister: it reports the evicted
// run ids whose event cleanup is still unconfirmed, sorted by run id, so a
// retention pass on any stack retries them.
func (s *MemoryRuns) PendingEvictions(_ context.Context) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.evictedRuns))
	for runID := range s.evictedRuns {
		ids = append(ids, runID)
	}
	sort.Strings(ids)
	return ids, nil
}

// CompleteRunEviction implements RunEvictionCompleter: it drops the record
// entries of the run ids whose event cleanup succeeded. Ids left out keep
// their entry, so an overlapping batch cannot clear another batch's
// unfinished eviction, and an id an in-flight cleanup claimed stays pending.
func (s *MemoryRuns) CompleteRunEviction(_ context.Context, runIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, runID := range runIDs {
		if _, claimed := s.evictionClaims[runID]; claimed {
			continue
		}
		delete(s.evictedRuns, runID)
	}
	return nil
}

// CleanupEvictions implements RunEvictionCleaner: it pins the named pending
// eviction ids against Start reuse and overlapping cleanups, calls erase with
// the pinned ids without holding the store lock, releases the pins on every
// exit, and clears the records only when erase succeeds.
func (s *MemoryRuns) CleanupEvictions(
	ctx context.Context,
	runIDs []string,
	erase func(context.Context, []string) (int, error),
) error {
	s.mu.Lock()
	seen := make(map[string]struct{}, len(runIDs))
	claimed := make([]string, 0, len(runIDs))
	for _, runID := range runIDs {
		if _, dup := seen[runID]; dup {
			continue
		}
		seen[runID] = struct{}{}
		if _, pending := s.evictedRuns[runID]; !pending {
			continue
		}
		if _, busy := s.evictionClaims[runID]; busy {
			continue
		}
		s.evictionClaims[runID] = struct{}{}
		claimed = append(claimed, runID)
	}
	s.mu.Unlock()
	if len(claimed) == 0 {
		return nil
	}
	defer func() {
		s.mu.Lock()
		for _, runID := range claimed {
			delete(s.evictionClaims, runID)
		}
		s.mu.Unlock()
	}()
	if _, err := erase(ctx, claimed); err != nil {
		return err
	}
	s.mu.Lock()
	for _, runID := range claimed {
		delete(s.evictedRuns, runID)
	}
	s.mu.Unlock()
	return nil
}

// dropRunsLocked removes run rows with their aliases and notices under the
// store lock: the row, every by-operation entry pointing at it, its
// by-session entry (the session key once empty), the on-session pointer when
// it names the run, and the run's notice outbox entries, claimed ones
// included. The session cascade reuses it, so a session purge releases
// exactly what eviction releases.
func (s *MemoryRuns) dropRunsLocked(removed map[string]string) {
	for runID, sessionID := range removed {
		delete(s.runs, runID)
		if set := s.bySess[sessionID]; set != nil {
			delete(set, runID)
			if len(set) == 0 {
				delete(s.bySess, sessionID)
			}
		}
		if s.onSess[sessionID] == runID {
			delete(s.onSess, sessionID)
		}
	}
	kept := s.notices[:0]
	for _, e := range s.notices {
		if _, gone := removed[e.notice.RunID]; gone {
			continue
		}
		kept = append(kept, e)
	}
	s.notices = kept
	for op, runID := range s.byOp {
		if _, ok := removed[runID]; ok {
			delete(s.byOp, op)
		}
	}
}

// DeleteSessionDependents implements SessionDependent: the session cascade
// removes the session's run rows, aliases, notices and events. The events
// go through the wired eraser, no erasure record written, and the ids of
// runs an earlier eviction already dropped join the cleanup: their rows are
// gone but their events can still wait behind a failed cleanup pass. A
// confirmed cleanup releases their eviction records; a failed one keeps
// them recoverable.
func (s *MemoryRuns) DeleteSessionDependents(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := make([]string, 0, len(s.bySess[sessionID]))
	for runID := range s.bySess[sessionID] {
		stored = append(stored, runID)
	}
	var pending []string
	for runID, session := range s.evictedRuns {
		if session == sessionID {
			pending = append(pending, runID)
		}
	}
	if s.events != nil {
		ids := append(slices.Clone(stored), pending...)
		if _, err := s.events.EraseRuns(ctx, ids); err != nil {
			return err
		}
	}
	if len(stored) > 0 {
		removed := make(map[string]string, len(stored))
		for _, runID := range stored {
			removed[runID] = sessionID
		}
		s.dropRunsLocked(removed)
	}
	for _, runID := range pending {
		delete(s.evictedRuns, runID)
	}
	return nil
}

// CopySessionDependents copies nothing: a fork carries no run.
func (s *MemoryRuns) CopySessionDependents(_ context.Context, _, _ string) error {
	return nil
}

var (
	_ SessionRunLister         = (*MemoryRuns)(nil)
	_ RunEvictor               = (*MemoryRuns)(nil)
	_ RunEvictionCompleter     = (*MemoryRuns)(nil)
	_ RunEvictionPendingLister = (*MemoryRuns)(nil)
	_ RunEvictionCleaner       = (*MemoryRuns)(nil)
	_ SessionDependent         = (*MemoryRuns)(nil)
)
