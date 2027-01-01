package stores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

var (
	ErrSessionNotFound  = errors.New("gohan: session not found")
	ErrMessageNotFound  = errors.New("gohan: fork point message not found")
	ErrSessionLinked    = errors.New("gohan: session already linked to a parent")
	ErrHoldScopeMissing = errors.New("gohan: setting a hold needs the session:hold scope")
)

const (
	scopeSessionRead    = "session:read"
	scopeSessionWrite   = "session:write"
	scopeSessionHold    = "session:hold"
	scopeSessionControl = types.ScopeSessionControl
)

const (
	defaultSessionPage  = 25
	maxSessionPage      = 200
	defaultArchivedHold = 180 * 24 * time.Hour
)

// PrincipalSource reports the transport-verified principal in ctx. The
// harness wiring injects the seam's extractor; the store never reads
// identity context itself.
type PrincipalSource func(ctx context.Context) (types.Principal, bool)

type sessionRecord struct {
	meta        SessionMeta
	hist        History
	rawMessages [][]byte
	kidsOf      map[SessionKind][]string
	linked      bool
	parentID    string
	state       sharedStateRow
	workspace   *workspaceMetaRow
	blobsRaw    []byte
}

// workspaceMetaRow is the session's durable workspace pointer: the ref,
// the compare-and-set generation and the owner that published it.
type workspaceMetaRow struct {
	ref        types.WorkspaceRef
	generation int64
	owner      types.WorkspaceOwner
}

// sharedStateRow is the session's persisted shared state: the JSON value
// and the state's own monotonic version, independent of history versions.
type sharedStateRow struct {
	value   json.RawMessage
	raw     []byte
	version int64
}

// erasureEntry is one pending session erasure: the history blob refs the
// session held and the generation that stamped the entry, so a stale
// completion cannot clear a recreated session's newer erasure.
type erasureEntry struct {
	refs       []string
	generation ErasureGeneration
}

// MemorySessionLog is the in-memory SessionLog and SessionIndex reference
// implementation.
type MemorySessionLog struct {
	mu           sync.Mutex
	now          func() time.Time
	principals   PrincipalSource
	dependents   []SessionDependent
	leases       SessionLeaseHolder
	ownerGuard   SessionWorkspaceOwnerGuard
	audit        AuditLog
	archivedFor  time.Duration
	sessions     map[string]*sessionRecord
	cleanups     map[string][]WorkspaceCleanupRecord
	cleanupLocks map[string]map[cleanupKey]bool
	blobIDs      map[string]map[string]blobIDRow
	publications map[string]map[string]compactionPublicationRow
	erased       map[types.SessionOwner]map[string]erasureEntry
	msgSeq       int64
	idSeq        int64
	schemas      *SchemaRegistry
	raw          *MemoryRawRecords
	region       string
}

type MemorySessionOption func(*MemorySessionLog)

// SessionWorkspaceOwnerGuard validates a workspace write owner while its
// own lock is held, so the proof and the write are one atomic step against
// the run records. The callback runs inside that lock: it MUST NOT take
// either store mutex, call another store, or reach a provider or caller
// callback. Consumer-owned: the runs store adapter satisfies it.
type SessionWorkspaceOwnerGuard interface {
	WithWorkspaceOwner(ctx context.Context, sessionID string, owner types.WorkspaceOwner, write func() error) error
}

// WithMemorySessionClock replaces the store clock. The index derives
// LastActivity from it, so tests drive time through it.
func WithMemorySessionClock(now func() time.Time) MemorySessionOption {
	return func(s *MemorySessionLog) { s.now = now }
}

func WithMemorySessionRegion(region string) MemorySessionOption {
	return func(s *MemorySessionLog) { s.region = region }
}

func (s *MemorySessionLog) Region() string { return s.region }

// WithSessionPrincipals injects the principal extractor used for the
// ownership checks.
func WithSessionPrincipals(src PrincipalSource) MemorySessionOption {
	return func(s *MemorySessionLog) { s.principals = src }
}

// WithSessionDependents registers stores that follow the cascade and fork
// operations.
func WithSessionDependents(d ...SessionDependent) MemorySessionOption {
	return func(s *MemorySessionLog) {
		s.dependents = append(s.dependents, d...)
		for _, dep := range d {
			if w, ok := dep.(interface {
				watchHeldSessions(func(string, string) []string)
			}); ok {
				w.watchHeldSessions(s.heldSessions)
			}
		}
	}
}

// heldSessions reports the subject's legally held session ids, so a
// subject-wide output erase keeps their claims and bytes.
func (s *MemorySessionLog) heldSessions(tenant, subject string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, rec := range s.sessions {
		if rec.meta.Hold != "" && rec.meta.Owner.Tenant == tenant && rec.meta.Owner.Subject == subject {
			ids = append(ids, id)
		}
	}
	return ids
}

// WithSessionLeases injects the lease holder consulted before a delete, a
// fork, an erasure and a cleanup claim. A holder that also implements
// SessionLeaseProbe takes precedence: a probe failure aborts the operation.
// Bool-only holders keep the silent predicate.
func WithSessionLeases(l SessionLeaseHolder) MemorySessionOption {
	return func(s *MemorySessionLog) { s.leases = l }
}

// WithSessionWorkspaceOwnerGuard wires the owner guard every workspace
// metadata write validates through. Wire the same MemoryRuns instance the
// stack uses, so the proof reads the live lease under one lock.
func WithSessionWorkspaceOwnerGuard(guard SessionWorkspaceOwnerGuard) MemorySessionOption {
	return func(s *MemorySessionLog) { s.ownerGuard = guard }
}

// WithArchivedRetention overrides the archived purge threshold.
func WithArchivedRetention(d time.Duration) MemorySessionOption {
	return func(s *MemorySessionLog) { s.archivedFor = d }
}

func WithMemorySessionSchemas(reg *SchemaRegistry) MemorySessionOption {
	return func(s *MemorySessionLog) { s.schemas = reg }
}

func (s *MemorySessionLog) RawRecords() RawRecords {
	return s.raw
}

// SeedRecord installs envelope as the stored bytes of identity, so the next
// public read consumes them as persisted bytes. Seeding bypasses ownership
// checks: fixtures replay historical bytes, not client writes.
func (s *MemorySessionLog) SeedRecord(_ context.Context, identity string, envelope RecordEnvelope) error {
	raw, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("seed %s: %w", identity, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasSuffix(identity, "/state") {
		rec, err := s.stateSlot(identity)
		if err != nil {
			return err
		}
		rec.state.raw = raw
		return nil
	}
	if strings.HasSuffix(identity, "/blobs") {
		rec, sid, err := s.blobSlot(identity)
		if err != nil {
			return err
		}
		rec.blobsRaw = raw
		delete(s.blobIDs, sid)
		return nil
	}
	rec, index, err := s.messageSlot(identity)
	if err != nil {
		return err
	}
	rec.rawMessages[index] = raw
	return nil
}

// StoredRecord returns the stored bytes of identity unchanged.
func (s *MemorySessionLog) StoredRecord(_ context.Context, identity string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasSuffix(identity, "/state") {
		rec, err := s.stateSlot(identity)
		if err != nil {
			return nil, err
		}
		return append([]byte(nil), rec.state.raw...), nil
	}
	if strings.HasSuffix(identity, "/blobs") {
		rec, _, err := s.blobSlot(identity)
		if err != nil {
			return nil, err
		}
		return append([]byte(nil), rec.blobsRaw...), nil
	}
	rec, index, err := s.messageSlot(identity)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), rec.rawMessages[index]...), nil
}

// stateSlot resolves a "session/<id>/state" identity to the record holding
// the shared state's stored bytes. Session ids must not carry a slash.
func (s *MemorySessionLog) stateSlot(identity string) (*sessionRecord, error) {
	rest, ok := strings.CutPrefix(identity, "session/")
	if !ok {
		return nil, fmt.Errorf("record identity %s: not a session identity", identity)
	}
	sid, kind, _ := strings.Cut(rest, "/")
	if kind != "state" {
		return nil, fmt.Errorf("record identity %s: unknown kind %q", identity, kind)
	}
	rec, ok := s.sessions[sid]
	if !ok {
		return nil, fmt.Errorf("record identity %s: not found", identity)
	}
	return rec, nil
}

// messageSlot resolves a "session/<id>/message/<i>" identity to the record
// holding that message's stored bytes. Session ids must not carry a slash.
func (s *MemorySessionLog) messageSlot(identity string) (*sessionRecord, int, error) {
	rest, ok := strings.CutPrefix(identity, "session/")
	if !ok {
		return nil, 0, fmt.Errorf("record identity %s: not a session identity", identity)
	}
	sid, rest, _ := strings.Cut(rest, "/")
	kind, index, _ := strings.Cut(rest, "/")
	if kind != "message" {
		return nil, 0, fmt.Errorf("record identity %s: unknown kind %q", identity, kind)
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 {
		return nil, 0, fmt.Errorf("record identity %s: bad index %q", identity, index)
	}
	rec, ok := s.sessions[sid]
	if !ok || i >= len(rec.rawMessages) {
		return nil, 0, fmt.Errorf("record identity %s: not found", identity)
	}
	return rec, i, nil
}

// blobSlot resolves a "session/<id>/blobs" identity to the record holding
// the session blob ledger's stored bytes. Session ids must not carry a slash.
func (s *MemorySessionLog) blobSlot(identity string) (*sessionRecord, string, error) {
	rest, ok := strings.CutPrefix(identity, "session/")
	if !ok {
		return nil, "", fmt.Errorf("record identity %s: not a session identity", identity)
	}
	sid, kind, _ := strings.Cut(rest, "/")
	if kind != "blobs" {
		return nil, "", fmt.Errorf("record identity %s: unknown kind %q", identity, kind)
	}
	rec, ok := s.sessions[sid]
	if !ok {
		return nil, "", fmt.Errorf("record identity %s: not found", identity)
	}
	return rec, sid, nil
}

// blobIDRow is one ledger entry: the provider that issued the id for a ref
// and the id itself.
type blobIDRow struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

// cleanupKey is the logical identity of one cleanup record inside the
// session store: the record's run, lease generation and live resource.
type cleanupKey struct {
	runID      string
	generation uint64
	ref        types.WorkspaceRef
}

func NewMemorySessionLog(opts ...MemorySessionOption) *MemorySessionLog {
	s := &MemorySessionLog{
		now:          time.Now,
		archivedFor:  defaultArchivedHold,
		sessions:     make(map[string]*sessionRecord),
		cleanups:     make(map[string][]WorkspaceCleanupRecord),
		cleanupLocks: make(map[string]map[cleanupKey]bool),
		blobIDs:      make(map[string]map[string]blobIDRow),
		publications: make(map[string]map[string]compactionPublicationRow),
		erased:       make(map[types.SessionOwner]map[string]erasureEntry),
		schemas:      NewSchemaRegistry(),
		raw:          NewMemoryRawRecords(),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *MemorySessionLog) principal(ctx context.Context) (types.Principal, error) {
	if s.principals == nil {
		return types.Principal{}, types.ErrNoPrincipal
	}
	p, ok := s.principals(ctx)
	if !ok {
		return types.Principal{}, types.ErrNoPrincipal
	}
	return p, nil
}

func hasScope(p types.Principal, scope string) bool {
	return slices.Contains(p.Scopes, scope)
}

// checkAccess enforces the ownership rule: the principal's tenant must match
// and it needs either the subject or the given scope.
func (s *MemorySessionLog) checkAccess(p types.Principal, owner types.SessionOwner, scope string) error {
	if p.Tenant != owner.Tenant {
		return fmt.Errorf("tenant %s: %w", p.Tenant, types.ErrSessionForbidden)
	}
	if p.Subject != owner.Subject && !hasScope(p, scope) {
		return fmt.Errorf("subject %s: %w", p.Subject, types.ErrSessionForbidden)
	}
	return nil
}

func (s *MemorySessionLog) get(ctx context.Context, sessionID, scope string) (*sessionRecord, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, err
	}
	rec, ok := s.sessions[sessionID]
	if !ok {
		return nil, fmt.Errorf("session %s: %w", sessionID, ErrSessionNotFound)
	}
	if err := s.checkAccess(p, rec.meta.Owner, scope); err != nil {
		return nil, fmt.Errorf("session %s: %w", sessionID, err)
	}
	return rec, nil
}

func (s *MemorySessionLog) Load(ctx context.Context, sessionID string) (History, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionRead)
	if err != nil {
		return History{}, err
	}
	h := rec.hist
	h.Messages = make([]types.Message, len(rec.rawMessages))
	for i, raw := range rec.rawMessages {
		var env RecordEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return History{}, fmt.Errorf("load message: %w", err)
		}
		msg, err := DecodeRecord[types.Message](ctx, s.schemas, env)
		if err != nil {
			return History{}, err
		}
		h.Messages[i] = msg
	}
	return h, nil
}

func (s *MemorySessionLog) Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	rec, ok := s.sessions[sessionID]
	if !ok {
		if expectedVersion != 0 {
			return 0, fmt.Errorf("append session %s: %w", sessionID, types.ErrVersionConflict)
		}
		p, err := s.principal(ctx)
		if err != nil {
			return 0, fmt.Errorf("append session %s: %w", sessionID, err)
		}
		meta := SessionMeta{
			ID:           sessionID,
			Owner:        types.SessionOwner{Tenant: p.Tenant, Subject: p.Subject},
			Kind:         SessionPrimary,
			CreatedAt:    now,
			LastActivity: now,
		}
		if meta.Flow == "" {
			if info, ok := types.RunInfoFrom(ctx); ok && info.Flow != "" {
				meta.Flow = info.Flow
			}
		}
		rec = &sessionRecord{meta: meta}
		s.sessions[sessionID] = rec
	} else if _, err := s.get(ctx, sessionID, scopeSessionWrite); err != nil {
		return 0, err
	}

	if expectedVersion != rec.hist.Version {
		return 0, fmt.Errorf("append session %s at version %d: %w", sessionID, expectedVersion, types.ErrVersionConflict)
	}
	raws := make([][]byte, len(msgs))
	for i := range msgs {
		s.msgSeq++
		msgs[i].ID = fmt.Sprintf("m%016x", s.msgSeq)
		payload, err := json.Marshal(msgs[i])
		if err != nil {
			return 0, fmt.Errorf("append message: %w", err)
		}
		raws[i], err = json.Marshal(RecordEnvelope{
			Shape:         "Message",
			SchemaVersion: int(CurrentSchemaVersion),
			Payload:       payload,
		})
		if err != nil {
			return 0, fmt.Errorf("append message: %w", err)
		}
	}
	rec.hist.Messages = append(rec.hist.Messages, msgs...)
	rec.rawMessages = append(rec.rawMessages, raws...)
	rec.hist.Version += int64(len(msgs))
	rec.hist.Owner = rec.meta.Owner
	rec.meta.Messages = len(rec.hist.Messages)
	rec.meta.LastActivity = now
	return rec.hist.Version, nil
}

// compactionPublicationRow is one accepted publication identity: the append
// version it committed at and the immutable producer payload it committed.
type compactionPublicationRow struct {
	version int64
	payload CompactionPublication
}

// AppendCompaction accepts a compaction publication as exactly one durable
// message with a predetermined identity. Validation and authorization run
// before the identity lookup, so a refused request never exposes a stored
// publication. An identical retry returns the originally committed append
// version even when expectedVersion is stale; a conflicting payload is
// refused without mutation; an absent identity with a stale expectedVersion
// is refused with types.ErrVersionConflict.
func (s *MemorySessionLog) AppendCompaction(ctx context.Context, sessionID string, expectedVersion int64, message types.Message) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.sessions[sessionID]
	if !ok {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, ErrSessionNotFound)
	}
	payload, err := decodeCompactionPublication(message, sessionID)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	p, err := s.principal(ctx)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	if err := s.checkAccess(p, rec.meta.Owner, scopeSessionWrite); err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	if row, ok := s.publications[sessionID][payload.PublicationID]; ok {
		if row.payload != payload {
			return 0, fmt.Errorf("compaction publication %s: %w", payload.PublicationID, ErrCompactionConflict)
		}
		return row.version, nil
	}
	if expectedVersion != rec.hist.Version {
		return 0, fmt.Errorf("compaction session %s at version %d: %w", sessionID, expectedVersion, types.ErrVersionConflict)
	}
	stored := message
	stored.ID = payload.PublicationID
	stored.Meta = cloneMessageMeta(message.Meta)
	stored.Meta[MetadataPayloadKey] = payload
	payloadBytes, err := json.Marshal(stored)
	if err != nil {
		return 0, fmt.Errorf("compaction message: %w", err)
	}
	envelope, err := json.Marshal(RecordEnvelope{
		Shape:         "Message",
		SchemaVersion: int(CurrentSchemaVersion),
		Payload:       payloadBytes,
	})
	if err != nil {
		return 0, fmt.Errorf("compaction message: %w", err)
	}
	now := s.now()
	newVersion := rec.hist.Version + 1
	rec.hist.Messages = append(rec.hist.Messages, stored)
	rec.rawMessages = append(rec.rawMessages, envelope)
	rec.hist.Version = newVersion
	rec.hist.Owner = rec.meta.Owner
	rec.meta.Messages = len(rec.hist.Messages)
	rec.meta.LastActivity = now
	if s.publications[sessionID] == nil {
		s.publications[sessionID] = make(map[string]compactionPublicationRow)
	}
	s.publications[sessionID][payload.PublicationID] = compactionPublicationRow{
		version: newVersion,
		payload: payload,
	}
	return newVersion, nil
}

// decodeCompactionPublication validates the durable payload, the message
// identity and the summary checksum of an incoming publication and returns
// the payload with its PublicationID assigned. It runs no store lookup.
func decodeCompactionPublication(message types.Message, sessionID string) (CompactionPublication, error) {
	raw, ok := message.Meta[MetadataPayloadKey]
	if !ok {
		return CompactionPublication{}, fmt.Errorf("metadata %s: %w", MetadataPayloadKey, ErrCompactionPayload)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return CompactionPublication{}, fmt.Errorf("metadata %s: %w", MetadataPayloadKey, ErrCompactionPayload)
	}
	var payload CompactionPublication
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return CompactionPublication{}, fmt.Errorf("metadata %s: %w", MetadataPayloadKey, ErrCompactionPayload)
	}
	if payload.SessionID != sessionID {
		return CompactionPublication{}, fmt.Errorf("payload session %s: %w", payload.SessionID, ErrCompactionPayload)
	}
	if payload.RunID == "" || payload.FromVersion < 0 || payload.ToVersion != payload.FromVersion+1 {
		return CompactionPublication{}, fmt.Errorf("payload versions %d..%d: %w", payload.FromVersion, payload.ToVersion, ErrCompactionPayload)
	}
	identity := CompactionPublicationID(sessionID, payload.RunID, payload.FromVersion)
	if payload.PublicationID != "" && payload.PublicationID != identity {
		return CompactionPublication{}, fmt.Errorf("payload publication %s: %w", payload.PublicationID, ErrCompactionPayload)
	}
	if message.ID != "" && message.ID != identity {
		return CompactionPublication{}, fmt.Errorf("message id %s: %w", message.ID, ErrCompactionPayload)
	}
	summary, err := compactionMessageSummary(message)
	if err != nil {
		return CompactionPublication{}, err
	}
	checksum, err := CompactionSummarySHA(summary)
	if err != nil {
		return CompactionPublication{}, fmt.Errorf("summary checksum: %w", ErrCompactionPayload)
	}
	if payload.SummarySHA != checksum {
		return CompactionPublication{}, fmt.Errorf("summary sha %s: %w", payload.SummarySHA, ErrCompactionPayload)
	}
	payload.PublicationID = identity
	return payload, nil
}

// compactionMessageSummary returns the summary of the message's single
// compaction block.
func compactionMessageSummary(message types.Message) ([]types.Block, error) {
	var summary []types.Block
	found := false
	for _, b := range message.Blocks {
		cb, ok := b.(types.Compaction)
		if !ok {
			continue
		}
		if found {
			return nil, fmt.Errorf("message blocks: multiple compaction blocks: %w", ErrCompactionPayload)
		}
		summary = cb.Summary
		found = true
	}
	if !found {
		return nil, fmt.Errorf("message blocks: no compaction block: %w", ErrCompactionPayload)
	}
	return summary, nil
}

// cloneMessageMeta copies a message's Meta map one level deep, so a caller
// mutation after the append cannot reach stored metadata.
func cloneMessageMeta(meta map[string]any) map[string]any {
	if meta == nil {
		return nil
	}
	clone := make(map[string]any, len(meta))
	for k, v := range meta {
		clone[k] = v
	}
	return clone
}

// Link records a child or shadow session of a parent for the delete cascade.
// Forks are never linked: they survive a parent delete.
func (s *MemorySessionLog) Link(ctx context.Context, parentID, childID string, kind SessionKind) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	parent, ok := s.sessions[parentID]
	if !ok {
		return fmt.Errorf("session %s: %w", parentID, ErrSessionNotFound)
	}
	child, ok := s.sessions[childID]
	if !ok {
		return fmt.Errorf("session %s: %w", childID, ErrSessionNotFound)
	}
	if child.linked {
		return fmt.Errorf("session %s: %w", childID, ErrSessionLinked)
	}
	if kind != SessionChild && kind != SessionShadow {
		return fmt.Errorf("session %s: kind %d cannot be linked", childID, kind)
	}
	seen := make(map[string]bool)
	for cur := parent; cur != nil; cur = s.sessions[cur.parentID] {
		if cur.meta.ID == childID {
			return fmt.Errorf("session %s: link cycle", childID)
		}
		if seen[cur.meta.ID] {
			break
		}
		seen[cur.meta.ID] = true
	}
	child.meta.Kind = kind
	child.linked = true
	child.parentID = parentID
	if parent.kidsOf == nil {
		parent.kidsOf = make(map[SessionKind][]string)
	}
	parent.kidsOf[kind] = append(parent.kidsOf[kind], childID)
	return nil
}

// leaseHeld reports whether the wired lease holder keeps a live lease on
// sessionID. A holder that also implements SessionLeaseProbe takes
// precedence: a probe failure aborts the calling operation.
func (s *MemorySessionLog) leaseHeld(ctx context.Context, sessionID string) (bool, error) {
	if s.leases == nil {
		return false, nil
	}
	if probe, ok := s.leases.(SessionLeaseProbe); ok {
		return probe.SessionLease(ctx, sessionID)
	}
	return s.leases.SessionLeaseActive(ctx, sessionID), nil
}

// removeLocked takes sessionID and every linked child with it. erasing
// names the sessions a subject erasure removes itself: they get the
// erasure cascade entry, the cascaded children the ordinary delete entry.
// A non-nil record hook fires for each session exactly when it leaves the
// store, so an erasure can write its durable record no later than the
// removal it describes; Delete and Purge pass nil.
func (s *MemorySessionLog) removeLocked(ctx context.Context, sessionID string, erasing map[string]bool, record func(string), keepWorking bool) error {
	rec, ok := s.sessions[sessionID]
	if !ok {
		return nil
	}
	for _, kind := range []SessionKind{SessionChild, SessionShadow} {
		kids := slices.Clone(rec.kidsOf[kind])
		for _, kid := range kids {
			if err := s.removeLocked(ctx, kid, erasing, record, keepWorking); err != nil {
				return err
			}
		}
	}
	for _, d := range s.dependents {
		if _, notes := d.(NotesRetentionPurger); keepWorking && notes {
			continue
		}
		if notes, ok := d.(interface{ deleteOwnedNotes(NotesKey) }); ok {
			// A purged session ID may now belong to another owner.
			notes.deleteOwnedNotes(NotesKey{Scope: ScopeSession, Tenant: rec.meta.Owner.Tenant, Subject: rec.meta.Owner.Subject, Session: sessionID})
			continue
		}
		if erasing[sessionID] {
			if e, ok := d.(SessionErasureDependent); ok {
				if err := e.EraseSessionDependents(ctx, sessionID); err != nil {
					return fmt.Errorf("erase dependents %s: %w", sessionID, err)
				}
				continue
			}
		}
		if err := d.DeleteSessionDependents(ctx, sessionID); err != nil {
			return fmt.Errorf("delete dependents %s: %w", sessionID, err)
		}
	}
	if record != nil {
		record(sessionID)
	}
	if parent := s.sessions[rec.parentID]; parent != nil {
		for kind, ids := range parent.kidsOf {
			if i := slices.Index(ids, sessionID); i >= 0 {
				parent.kidsOf[kind] = slices.Delete(ids, i, i+1)
			}
		}
	}
	delete(s.sessions, sessionID)
	delete(s.blobIDs, sessionID)
	delete(s.publications, sessionID)
	return nil
}

// subtreeLocked lists the session and every linked child and shadow
// descendant through kidsOf, target first, in removal order. The caller
// holds the session mutex.
func (s *MemorySessionLog) subtreeLocked(sessionID string) []string {
	ids := []string{sessionID}
	rec, ok := s.sessions[sessionID]
	if !ok {
		return ids
	}
	var walk func(parent *sessionRecord)
	walk = func(parent *sessionRecord) {
		for _, kind := range []SessionKind{SessionChild, SessionShadow} {
			for _, kid := range parent.kidsOf[kind] {
				ids = append(ids, kid)
				child := s.sessions[kid]
				if child == nil {
					continue
				}
				walk(child)
			}
		}
	}
	walk(rec)
	return ids
}

// checkSubtreeLocked refuses sessionID's removal subtree while any member
// is legally held or drives a live run: holds first, then leases, in
// subtree order. A lease probe failure reports itself as the error.
func (s *MemorySessionLog) checkSubtreeLocked(ctx context.Context, sessionID string) error {
	members := s.subtreeLocked(sessionID)
	for _, member := range members {
		rec := s.sessions[member]
		if rec != nil && rec.meta.Hold != "" {
			return fmt.Errorf("session %s: %w", member, types.ErrSessionHeld)
		}
	}
	for _, member := range members {
		if s.sessions[member] == nil {
			continue
		}
		held, err := s.leaseHeld(ctx, member)
		if err != nil {
			return fmt.Errorf("session %s: %w", member, err)
		}
		if held {
			return fmt.Errorf("session %s: %w", member, types.ErrRunActive)
		}
	}
	return nil
}

func (s *MemorySessionLog) Delete(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return err
	}
	if rec.meta.Hold != "" {
		return fmt.Errorf("delete session %s: %w", sessionID, types.ErrSessionHeld)
	}
	held, err := s.leaseHeld(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if held {
		return fmt.Errorf("delete session %s: %w", sessionID, types.ErrRunActive)
	}
	if err := s.checkSubtreeLocked(ctx, sessionID); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if err := s.removeLocked(ctx, sessionID, nil, nil, false); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	return nil
}

func (s *MemorySessionLog) Purge(ctx context.Context, olderThan time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	archivedCut := s.now().Add(-s.archivedFor)
	var purged []string
	for id, rec := range s.sessions {
		if rec.meta.Pinned {
			continue
		}
		// A legal hold blocks the purge: zero retention does not apply
		// either, so the hold check comes before every age rule.
		if rec.meta.Hold != "" {
			continue
		}
		// A hold or a live run lease anywhere in the removal subtree keeps
		// the whole candidate; a failed lease probe aborts the purge.
		if err := s.checkSubtreeLocked(ctx, id); err != nil {
			if errors.Is(err, types.ErrSessionHeld) || errors.Is(err, types.ErrRunActive) {
				continue
			}
			return 0, fmt.Errorf("purge session %s: %w", id, err)
		}
		if rec.meta.Archived {
			if rec.meta.LastActivity.Before(archivedCut) {
				purged = append(purged, id)
			}
			continue
		}
		if rec.meta.LastActivity.Before(olderThan) {
			purged = append(purged, id)
		}
	}
	for _, id := range purged {
		if err := s.removeLocked(ctx, id, nil, nil, false); err != nil {
			return 0, fmt.Errorf("purge session %s: %w", id, err)
		}
	}
	return len(purged), nil
}

// RetentionSessions implements SessionRetentionLister: the tenant's session
// metas in id order, read with no caller principal. Retention judges on
// these rows alone.
func (s *MemorySessionLog) RetentionSessions(_ context.Context, tenant string) ([]SessionMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var metas []SessionMeta
	for _, rec := range s.sessions {
		if rec.meta.Owner.Tenant != tenant {
			continue
		}
		metas = append(metas, rec.meta)
	}
	slices.SortFunc(metas, func(a, b SessionMeta) int { return strings.Compare(a.ID, b.ID) })
	return metas, nil
}

// RetentionSession implements SessionRetentionReader: the
// session's meta for retention decisions, ErrSessionNotFound when the log
// lost it.
func (s *MemorySessionLog) RetentionSession(_ context.Context, sessionID string) (SessionMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[sessionID]
	if !ok {
		return SessionMeta{}, fmt.Errorf("session %s: %w", sessionID, ErrSessionNotFound)
	}
	return rec.meta, nil
}

// PurgeSession implements SessionRetentionPurger: retention removes one
// session and its linked descendants while preserving Working-tier notes.
// It reports zero when the log lost the session, another tenant owns it, or a legal hold or
// a live run lease sits on it or any linked descendant.
func (s *MemorySessionLog) PurgeSession(ctx context.Context, tenant, sessionID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.sessions[sessionID]
	if !ok || rec.meta.Owner.Tenant != tenant {
		return 0, nil
	}
	if err := s.checkSubtreeLocked(ctx, sessionID); err != nil {
		if errors.Is(err, types.ErrSessionHeld) || errors.Is(err, types.ErrRunActive) {
			return 0, nil
		}
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	if err := s.removeLocked(ctx, sessionID, nil, nil, true); err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	return 1, nil
}

var (
	_ SessionRetentionLister = (*MemorySessionLog)(nil)
	_ SessionRetentionPurger = (*MemorySessionLog)(nil)
)

// forkTitleSuffix marks a fork's inherited title as edited, so the two stay
// distinguishable in a listing and the fork is never titled again.
const forkTitleSuffix = " (edited)"

// forkTitle returns the title a fork inherits: the parent's title marked
// edited, or empty when the parent had none.
func forkTitle(title string) string {
	if title == "" {
		return ""
	}
	return title + forkTitleSuffix
}

// Fork copies the parent's prefix through upTo into a new session of kind
// SessionFork: same owner, message IDs and origins preserved, no dependents
// inherited beyond what CopySessionDependents carries.
func (s *MemorySessionLog) Fork(ctx context.Context, from, upTo string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, from, scopeSessionWrite)
	if err != nil {
		return "", err
	}
	held, err := s.leaseHeld(ctx, from)
	if err != nil {
		return "", fmt.Errorf("fork session %s: %w", from, err)
	}
	if held {
		return "", fmt.Errorf("fork session %s: %w", from, types.ErrRunActive)
	}
	cut := -1
	for i, m := range rec.hist.Messages {
		if m.ID == upTo {
			cut = i
			break
		}
	}
	if cut < 0 {
		return "", fmt.Errorf("fork session %s: message %s: %w", from, upTo, ErrMessageNotFound)
	}
	s.idSeq++
	childID := fmt.Sprintf("s%016x", s.idSeq)
	now := s.now()
	point := &ForkPoint{SessionID: from, UpTo: upTo}
	child := &sessionRecord{
		meta: SessionMeta{
			ID:           childID,
			Owner:        rec.meta.Owner,
			Title:        forkTitle(rec.meta.Title),
			TitleLocked:  rec.meta.TitleLocked,
			Flow:         rec.meta.Flow,
			Kind:         SessionFork,
			ForkedFrom:   point,
			Messages:     cut + 1,
			CreatedAt:    now,
			LastActivity: now,
			Control:      rec.meta.Control,
		},
	}
	if child.meta.Flow == "" {
		if info, ok := types.RunInfoFrom(ctx); ok && info.Flow != "" {
			child.meta.Flow = info.Flow
		}
	}
	child.hist = History{
		Owner:      rec.meta.Owner,
		Messages:   slices.Clone(rec.hist.Messages[:cut+1]),
		Version:    int64(cut + 1),
		ForkedFrom: point,
	}
	child.rawMessages = make([][]byte, cut+1)
	for i := range child.rawMessages {
		child.rawMessages[i] = slices.Clone(rec.rawMessages[i])
	}
	// A fork renumbers shared state from 1 so later writes in either
	// session never conflict with the other.
	if rec.state.version > 0 {
		child.state = sharedStateRow{value: slices.Clone(rec.state.value), raw: slices.Clone(rec.state.raw), version: 1}
	}
	child.blobsRaw = slices.Clone(rec.blobsRaw)
	s.sessions[childID] = child
	for _, d := range s.dependents {
		if err := d.CopySessionDependents(ctx, from, childID); err != nil {
			delete(s.sessions, childID)
			return "", fmt.Errorf("fork session %s: copy dependents: %w", from, err)
		}
	}
	if rows := s.blobIDs[from]; rows != nil {
		copied := make(map[string]blobIDRow, len(rows))
		for ref, row := range rows {
			copied[ref] = row
		}
		s.blobIDs[childID] = copied
	}
	return childID, nil
}

func (s *MemorySessionLog) Sessions(ctx context.Context, owner types.SessionOwner, q SessionQuery) ([]SessionMeta, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.principal(ctx)
	if err != nil {
		return nil, "", err
	}
	if p.Tenant != owner.Tenant {
		return nil, "", fmt.Errorf("tenant %s: %w", p.Tenant, types.ErrSessionForbidden)
	}
	// A caller without session:read is scoped to its own subject whatever the
	// query asked for.
	subject := owner.Subject
	if p.Subject != subject && !hasScope(p, scopeSessionRead) {
		subject = p.Subject
	}
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = []SessionKind{SessionPrimary, SessionFork}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultSessionPage
	}
	if limit > maxSessionPage {
		limit = maxSessionPage
	}

	var afterID string
	var afterTS time.Time
	if q.After != "" {
		nanoStr, id, ok := strings.Cut(q.After, ":")
		afterNano, err := strconv.ParseInt(nanoStr, 10, 64)
		if !ok || err != nil || id == "" {
			return nil, "", fmt.Errorf("session page: bad cursor: %w", types.ErrInputInvalid)
		}
		afterID = id
		afterTS = time.Unix(0, afterNano)
	}

	var matches []*sessionRecord
	for _, rec := range s.sessions {
		m := &rec.meta
		if m.Owner.Tenant != owner.Tenant || m.Owner.Subject != subject {
			continue
		}
		if q.Archived != nil {
			if m.Archived != *q.Archived {
				continue
			}
		} else if m.Archived {
			continue
		}
		if q.Control != nil && m.Control != *q.Control {
			continue
		}
		if !slices.Contains(kinds, m.Kind) {
			continue
		}
		if afterID != "" && (m.LastActivity.After(afterTS) || (m.LastActivity.Equal(afterTS) && m.ID <= afterID)) {
			continue
		}
		matches = append(matches, rec)
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := &matches[i].meta, &matches[j].meta
		if !a.LastActivity.Equal(b.LastActivity) {
			return a.LastActivity.After(b.LastActivity)
		}
		return a.ID < b.ID
	})
	hasMore := len(matches) > limit
	if hasMore {
		matches = matches[:limit]
	}
	out := make([]SessionMeta, len(matches))
	var cursor string
	for i, rec := range matches {
		out[i] = rec.meta
	}
	if hasMore && len(matches) > 0 {
		last := &matches[len(matches)-1].meta
		cursor = fmt.Sprintf("%d:%s", last.LastActivity.UnixNano(), last.ID)
	}
	return out, cursor, nil
}

// ConditionalSessionControlWriter is the optional compare-and-set control
// write on a session log. A log without it serializes the handoff read and
// write under the stack's session gate; a store with it keeps the
// transition atomic across processes.
type ConditionalSessionControlWriter interface {
	SetControlIf(ctx context.Context, sessionID string, from, to SessionControl) (bool, error)
}

// Control reports the session's control state. The conversation reads it
// at the Send gate; no ownership check applies beyond the session lookup,
// because the state only decides whether the agent or a human is in charge.
func (s *MemorySessionLog) Control(ctx context.Context, sessionID string) (SessionControl, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionRead)
	if err != nil {
		// A session that has no first append yet runs under agent
		// control; Send creates it right after this gate.
		if errors.Is(err, ErrSessionNotFound) {
			return ControlAgent, nil
		}
		return ControlAgent, err
	}
	return rec.meta.Control, nil
}

// SetControl moves the session between agent and human control. The
// admitted scope follows the target value: ControlHandoffRequested is the
// outcome of a run the principal was already admitted to, so it admits the
// owner or session:write; every other value admits only the owner or
// session:control.
func (s *MemorySessionLog) SetControl(ctx context.Context, sessionID string, control SessionControl) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	scope := scopeSessionControl
	if control == ControlHandoffRequested {
		scope = scopeSessionWrite
	}
	rec, err := s.get(ctx, sessionID, scope)
	if err != nil {
		return err
	}
	rec.meta.Control = control
	return nil
}

// SetControlIf moves the control state from one value to another in one
// atomic step: it reports false and writes nothing when the stored value is
// not from. The admitted scope follows the target value, matching
// SetControl: a handoff request admits the owner or session:write, every
// other target admits the owner or session:control.
func (s *MemorySessionLog) SetControlIf(ctx context.Context, sessionID string, from, to SessionControl) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	scope := scopeSessionControl
	if to == ControlHandoffRequested {
		scope = scopeSessionWrite
	}
	rec, err := s.get(ctx, sessionID, scope)
	if err != nil {
		return false, err
	}
	if rec.meta.Control != from {
		return false, nil
	}
	rec.meta.Control = to
	return true, nil
}

// Owner reports the session owner to a principal authorized to access its metadata.
func (s *MemorySessionLog) Owner(ctx context.Context, sessionID string) (types.SessionOwner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.principal(ctx)
	if err != nil {
		return types.SessionOwner{}, err
	}
	rec, ok := s.sessions[sessionID]
	if !ok {
		return types.SessionOwner{}, fmt.Errorf("session %s: %w", sessionID, ErrSessionNotFound)
	}
	for _, scope := range []string{scopeSessionRead, scopeSessionWrite, scopeSessionControl} {
		if s.checkAccess(p, rec.meta.Owner, scope) == nil {
			return rec.meta.Owner, nil
		}
	}
	return types.SessionOwner{}, fmt.Errorf("session %s: %w", sessionID, types.ErrSessionForbidden)
}

func (s *MemorySessionLog) UpdateSession(ctx context.Context, sessionID string, p SessionPatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return err
	}
	candidate := rec.meta
	if p.Hold != nil {
		pr, err := s.principal(ctx)
		if err != nil {
			return err
		}
		if !hasScope(pr, scopeSessionHold) {
			return fmt.Errorf("update session %s: %w", sessionID, ErrHoldScopeMissing)
		}
		prev := candidate.Hold
		candidate.Hold = *p.Hold
		if err := s.auditHold(ctx, candidate, prev); err != nil {
			return err
		}
	}
	if p.Title != nil {
		candidate.Title = *p.Title
		candidate.TitleLocked = true
	}
	if p.Archived != nil {
		candidate.Archived = *p.Archived
	}
	if p.Pinned != nil {
		candidate.Pinned = *p.Pinned
	}
	if p.Handoff != nil {
		candidate.Handoff = *p.Handoff
	}
	rec.meta = candidate
	return nil
}

// SetGeneratedTitle writes a generated title and locks it, but only while
// the stored title is still empty and unlocked: a rename that committed
// during generation wins. The bool reports whether the write landed.
func (s *MemorySessionLog) SetGeneratedTitle(ctx context.Context, sessionID, title string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return false, err
	}
	if rec.meta.Title != "" || rec.meta.TitleLocked {
		return false, nil
	}
	rec.meta.Title = title
	rec.meta.TitleLocked = true
	return true, nil
}

var _ SessionTitleSetter = (*MemorySessionLog)(nil)
var _ ConditionalSessionControlWriter = (*MemorySessionLog)(nil)

var _ SessionMetaReader = (*MemorySessionLog)(nil)

var _ SessionRetentionLister = (*MemorySessionLog)(nil)

var _ SessionRetentionReader = (*MemorySessionLog)(nil)

// Meta reads one row of the session index for an authorized principal.
func (s *MemorySessionLog) Meta(ctx context.Context, sessionID string) (SessionMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionRead)
	if err != nil {
		return SessionMeta{}, err
	}
	return rec.meta, nil
}

// SharedStateMeta reads the session's shared state value and version.
func (s *MemorySessionLog) SharedStateMeta(ctx context.Context, sessionID string) (json.RawMessage, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionRead)
	if err != nil {
		return nil, 0, err
	}
	if rec.state.raw == nil {
		return nil, rec.state.version, nil
	}
	var env RecordEnvelope
	if err := json.Unmarshal(rec.state.raw, &env); err != nil {
		return nil, 0, fmt.Errorf("decode State envelope: %w", err)
	}
	value, err := DecodeRecord[json.RawMessage](ctx, s.schemas, env)
	if err != nil {
		return nil, 0, err
	}
	return value, rec.state.version, nil
}

// BlobProviderID reads the ledger row a ref carries in this session.
func (s *MemorySessionLog) BlobProviderID(ctx context.Context, sessionID, ref string) (string, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionRead)
	if err != nil {
		return "", "", false
	}
	rows, ok := s.blobIDs[sessionID]
	if !ok {
		if rec.blobsRaw == nil {
			return "", "", false
		}
		rows, err = decodeBlobIDs(rec.blobsRaw)
		if err != nil {
			return "", "", false
		}
		s.blobIDs[sessionID] = rows
	}
	row, ok := rows[ref]
	return row.Provider, row.ID, ok
}

// SetBlobProviderID writes the ledger row for a ref, naming the provider
// that issued the id. The whole ledger is serialized into the session's
// blobs record so it survives a rebuild from stored bytes.
func (s *MemorySessionLog) SetBlobProviderID(ctx context.Context, sessionID, ref, provider, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return err
	}
	rows := s.blobIDs[sessionID]
	if rows == nil {
		if rec.blobsRaw != nil {
			rows, err = decodeBlobIDs(rec.blobsRaw)
			if err != nil {
				return err
			}
		} else {
			rows = make(map[string]blobIDRow)
		}
		s.blobIDs[sessionID] = rows
	}
	rows[ref] = blobIDRow{Provider: provider, ID: id}
	raw, err := encodeEnvelope("BlobLedger", rows)
	if err != nil {
		return err
	}
	rec.blobsRaw = raw
	return nil
}

// decodeBlobIDs reads the ref → row map back from the persisted envelope.
func decodeBlobIDs(raw []byte) (map[string]blobIDRow, error) {
	var env RecordEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode BlobLedger envelope: %w", err)
	}
	var rows map[string]blobIDRow
	if err := json.Unmarshal(env.Payload, &rows); err != nil {
		return nil, fmt.Errorf("decode BlobLedger payload: %w", err)
	}
	return rows, nil
}

// SetSharedStateMeta writes the shared state under an expected-version
// check and returns the advanced version.
func (s *MemorySessionLog) SetSharedStateMeta(ctx context.Context, sessionID string, expectedVersion int64, value json.RawMessage) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return 0, err
	}
	if rec.state.version != expectedVersion {
		return 0, fmt.Errorf("shared state session %s at version %d: %w", sessionID, expectedVersion, types.ErrVersionConflict)
	}
	raw, err := encodeEnvelope("State", value)
	if err != nil {
		return 0, err
	}
	rec.state.value = slices.Clone(value)
	rec.state.raw = raw
	rec.state.version = expectedVersion + 1
	return rec.state.version, nil
}

// WorkspaceMeta reads the session's durable workspace pointer and reports
// whether one is stored.
func (s *MemorySessionLog) WorkspaceMeta(ctx context.Context, sessionID string) (WorkspaceMeta, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionRead)
	if err != nil {
		return WorkspaceMeta{}, false, err
	}
	if rec.workspace == nil {
		return WorkspaceMeta{}, false, nil
	}
	return WorkspaceMeta{Ref: rec.workspace.ref, Generation: rec.workspace.generation, Owner: rec.workspace.owner}, true, nil
}

// SetWorkspaceMeta writes the durable workspace pointer under the
// generation compare-and-set and the owner proof in one atomic step: the
// session mutex is held across the authority check, the token comparison
// and the owner guard, which takes the runs mutex inside it.
func (s *MemorySessionLog) SetWorkspaceMeta(ctx context.Context, sessionID string, expectedGeneration int64, m WorkspaceMeta) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return 0, err
	}
	if rec.workspace == nil {
		if expectedGeneration != 0 {
			return 0, fmt.Errorf("workspace session %s at generation %d: %w", sessionID, expectedGeneration, types.ErrVersionConflict)
		}
	} else if rec.workspace.generation != expectedGeneration {
		return 0, fmt.Errorf("workspace session %s at generation %d: %w", sessionID, expectedGeneration, types.ErrVersionConflict)
	} else if m.Generation == rec.workspace.generation && m.Ref != rec.workspace.ref {
		return 0, fmt.Errorf("workspace session %s ref %s at generation %d: %w", sessionID, m.Ref, expectedGeneration, types.ErrVersionConflict)
	}
	if s.ownerGuard == nil {
		return 0, fmt.Errorf("workspace session %s: no owner guard wired: %w", sessionID, types.ErrRunNotActive)
	}
	var advanced int64
	err = s.ownerGuard.WithWorkspaceOwner(ctx, sessionID, m.Owner, func() error {
		rec.workspace = &workspaceMetaRow{ref: m.Ref, generation: expectedGeneration + 1, owner: m.Owner}
		advanced = expectedGeneration + 1
		return nil
	})
	if err != nil {
		return 0, err
	}
	return advanced, nil
}

// ImportWorkspaceMeta installs a legacy generation-zero workspace ref as
// generation one under a validated owner lease. It refuses an unauthorized
// caller, a stale owner, a nonzero input generation, an empty ref and
// existing metadata; every refusal leaves the store unchanged.
func (s *MemorySessionLog) ImportWorkspaceMeta(ctx context.Context, sessionID string, owner types.WorkspaceOwner, legacy types.WorkspaceSnapshot) (types.WorkspaceSnapshot, error) {
	if legacy.Generation != 0 {
		return types.WorkspaceSnapshot{}, fmt.Errorf("import session %s: generation %d: %w", sessionID, legacy.Generation, types.ErrInputInvalid)
	}
	if legacy.Ref == "" {
		return types.WorkspaceSnapshot{}, fmt.Errorf("import session %s: empty ref: %w", sessionID, types.ErrInputInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.get(ctx, sessionID, scopeSessionWrite)
	if err != nil {
		return types.WorkspaceSnapshot{}, err
	}
	if rec.workspace != nil {
		return types.WorkspaceSnapshot{}, fmt.Errorf("import session %s: metadata already stored: %w", sessionID, types.ErrVersionConflict)
	}
	if s.ownerGuard == nil {
		return types.WorkspaceSnapshot{}, fmt.Errorf("import session %s: no owner guard wired: %w", sessionID, types.ErrRunNotActive)
	}
	err = s.ownerGuard.WithWorkspaceOwner(ctx, sessionID, owner, func() error {
		rec.workspace = &workspaceMetaRow{ref: legacy.Ref, generation: 1, owner: owner}
		return nil
	})
	if err != nil {
		return types.WorkspaceSnapshot{}, err
	}
	return types.WorkspaceSnapshot{Ref: legacy.Ref, Generation: 1}, nil
}

// RecordWorkspaceCleanup persists the ownership record for one acquired
// live resource under a validated owner proof. The write runs under the
// session mutex and the guard's runs mutex, so a concurrent claim or
// acquisition serializes against it.
func (s *MemorySessionLog) RecordWorkspaceCleanup(ctx context.Context, sessionID string, owner types.WorkspaceOwner, ref types.WorkspaceRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.get(ctx, sessionID, scopeSessionWrite); err != nil {
		return err
	}
	if s.ownerGuard == nil {
		return fmt.Errorf("cleanup session %s: no owner guard wired: %w", sessionID, types.ErrRunNotActive)
	}
	return s.ownerGuard.WithWorkspaceOwner(ctx, sessionID, owner, func() error {
		s.cleanups[sessionID] = append(s.cleanups[sessionID], WorkspaceCleanupRecord{SessionID: sessionID, Owner: owner, ResourceRef: ref})
		return nil
	})
}

// ValidateWorkspaceAcquire atomically validates the owner proof and refuses
// while a cleanup claim blocks the session's acquisition. A claim accepted
// before the open refuses the acquisition even under a fresh lease.
func (s *MemorySessionLog) ValidateWorkspaceAcquire(ctx context.Context, sessionID string, owner types.WorkspaceOwner) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cleanupLocks[sessionID]) > 0 {
		return fmt.Errorf("acquire session %s: a cleanup claim excludes acquisition: %w", sessionID, types.ErrRunNotActive)
	}
	if s.ownerGuard == nil {
		return fmt.Errorf("acquire session %s: no owner guard wired: %w", sessionID, types.ErrRunNotActive)
	}
	return s.ownerGuard.WithWorkspaceOwner(ctx, sessionID, owner, func() error { return nil })
}

// CleanupCandidates reads at most limit durable cleanup records, oldest
// session first for a stable sweep order.
func (s *MemorySessionLog) CleanupCandidates(ctx context.Context, limit int) ([]WorkspaceCleanupRecord, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("cleanup candidates: limit %d: %w", limit, types.ErrInputInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.cleanups))
	for id, recs := range s.cleanups {
		if len(recs) == 0 {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []WorkspaceCleanupRecord
	for _, id := range ids {
		for _, rec := range s.cleanups[id] {
			if len(out) == limit {
				return out, nil
			}
			out = append(out, rec)
		}
	}
	return out, nil
}

// ClaimWorkspaceCleanup atomically claims the exact record: a live session
// lease or an existing claim on the same record reports claimed == false
// and changes nothing. A failed lease probe aborts the claim with its
// error. The session mutex is held across the lease check and the claim
// assignment.
func (s *MemorySessionLog) ClaimWorkspaceCleanup(ctx context.Context, rec WorkspaceCleanupRecord) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasCleanupLocked(rec) {
		return false, nil
	}
	held, err := s.leaseHeld(ctx, rec.SessionID)
	if err != nil {
		return false, fmt.Errorf("cleanup claim session %s: %w", rec.SessionID, err)
	}
	if held {
		return false, nil
	}
	locks := s.cleanupLocks[rec.SessionID]
	if locks == nil {
		locks = make(map[cleanupKey]bool)
		s.cleanupLocks[rec.SessionID] = locks
	}
	key := cleanupKey{runID: rec.Owner.RunID, generation: rec.Owner.LeaseGeneration, ref: rec.ResourceRef}
	if locks[key] {
		return false, nil
	}
	locks[key] = true
	return true, nil
}

// CompleteWorkspaceCleanup removes the exact record and its claim after a
// successful close. The durable snapshot metadata is retained.
func (s *MemorySessionLog) CompleteWorkspaceCleanup(ctx context.Context, rec WorkspaceCleanupRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasCleanupLocked(rec) {
		return nil
	}
	recs := s.cleanups[rec.SessionID]
	for i, got := range recs {
		if got != rec {
			continue
		}
		s.cleanups[rec.SessionID] = slices.Delete(recs, i, i+1)
		break
	}
	if len(s.cleanups[rec.SessionID]) == 0 {
		delete(s.cleanups, rec.SessionID)
	}
	key := cleanupKey{runID: rec.Owner.RunID, generation: rec.Owner.LeaseGeneration, ref: rec.ResourceRef}
	delete(s.cleanupLocks[rec.SessionID], key)
	if len(s.cleanupLocks[rec.SessionID]) == 0 {
		delete(s.cleanupLocks, rec.SessionID)
	}
	return nil
}

// AbortWorkspaceCleanup releases the claim after a failed close and keeps
// the exact record for the next sweep.
func (s *MemorySessionLog) AbortWorkspaceCleanup(ctx context.Context, rec WorkspaceCleanupRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := cleanupKey{runID: rec.Owner.RunID, generation: rec.Owner.LeaseGeneration, ref: rec.ResourceRef}
	delete(s.cleanupLocks[rec.SessionID], key)
	if len(s.cleanupLocks[rec.SessionID]) == 0 {
		delete(s.cleanupLocks, rec.SessionID)
	}
	return nil
}

// hasCleanupLocked reports whether the exact record is stored. The session
// mutex must be held.
func (s *MemorySessionLog) hasCleanupLocked(rec WorkspaceCleanupRecord) bool {
	for _, got := range s.cleanups[rec.SessionID] {
		if got == rec {
			return true
		}
	}
	return false
}
