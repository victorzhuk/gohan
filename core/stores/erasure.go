package stores

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/victorzhuk/gohan/core/types"
)

// ErasedSessions reports what a session-log erasure removed and what a
// legal hold kept. Deleted holds the ids this call removed plus the ids an
// earlier call removed and no completion cleared, so an interrupted
// erasure resumes; BlobRefs lists the history blob refs of every Deleted
// id, sorted and unique.
type ErasedSessions struct {
	Deleted  []string
	Held     []string
	BlobRefs []string
}

// SessionEraser is the subject-erasure surface on a SessionLog. It removes
// every session owned by the subject except the ones under a hold, which it
// reports untouched.
type SessionEraser interface {
	EraseSessions(ctx context.Context, tenant, subject string) (ErasedSessions, error)
}

// ErasureCompleter clears the erased-session record of the session ids one
// driver call completed. Call it only after every id-keyed store released
// those sessions; ids left out keep their record, so an overlapping batch
// cannot clear another batch's unfinished erasure.
type ErasureCompleter interface {
	CompleteErasure(ctx context.Context, tenant, subject string, sessionIDs []string) error
}

// ErasureGeneration identifies one erasure attempt's pending session
// record, so a completion for an earlier attempt cannot clear a newer
// attempt's record for a recreated session.
type ErasureGeneration string

// GenerationSessionEraser is the optional generation-fenced session
// erasure surface. It returns the generation stamped on every pending
// entry the call reports, including entries an earlier attempt left.
type GenerationSessionEraser interface {
	EraseSessionsWithGeneration(ctx context.Context, tenant, subject string) (ErasedSessions, ErasureGeneration, error)
}

// GenerationErasureCompleter clears only the completed session entries
// stamped with generation. An entry from another generation stays pending.
type GenerationErasureCompleter interface {
	CompleteErasureIf(ctx context.Context, tenant, subject string, generation ErasureGeneration, sessionIDs []string) error
}

// RunErasureCompleter clears the run-erasure record of the run ids one
// driver call released to the event log. Call it with exactly the ids that
// call's EraseSessions returned: a run recorded for the same session by a
// later erasure stays pending.
type RunErasureCompleter interface {
	CompleteRunErasure(ctx context.Context, runIDs []string) error
}

// RunEraser removes a session's runs from the run store and reports their
// ids, so the event log and checkpoints can follow without re-scanning. A
// store that records removed run ids reports them again from a later call
// for the same sessions until RunErasureCompleter clears them.
type RunEraser interface {
	EraseSessions(ctx context.Context, sessionIDs []string) ([]string, error)
}

// EventEraser removes every event of the named runs.
type EventEraser interface {
	EraseRuns(ctx context.Context, runIDs []string) (int, error)
}

// CheckpointEraser removes every checkpoint left for the named sessions and
// returns what it removed, so blob refs can be reported without a scan.
type CheckpointEraser interface {
	EraseSessions(ctx context.Context, sessionIDs []string) ([]Checkpoint, error)
}

// RedactionMapEraser removes one session's map.
type RedactionMapEraser interface {
	Delete(ctx context.Context, tenant, session string) error
}

// RedactionMapBatchEraser drops the named sessions' maps in one call and
// reports how many entries they carried.
type RedactionMapBatchEraser interface {
	EraseSessions(ctx context.Context, tenant string, sessions []string) (int, error)
}

// OutputEraser drops a subject's claims on the blob store and reports how
// many refs it removed.
type OutputEraser interface {
	EraseSubject(ctx context.Context, tenant, subject string) (int, error)
}

// MemoryEraser removes a subject's memory entries: the subject-scope
// records and the session-scope records of the erased sessions.
type MemoryEraser interface {
	EraseSubject(ctx context.Context, tenant, subject string, sessions []string) ([]string, error)
}

// HistoryBlobRefs lists the blob refs a session history carries, so a
// session-log erasure can report them without loading the history again.
func HistoryBlobRefs(msgs []types.Message) []string {
	var refs []string
	var walkBlocks func(blocks []types.Block)
	walkBlocks = func(blocks []types.Block) {
		for _, b := range blocks {
			switch v := b.(type) {
			case types.Image:
				refs = append(refs, v.Blob.Ref)
			case types.Audio:
				refs = append(refs, v.Blob.Ref)
			case types.File:
				refs = append(refs, v.Blob.Ref)
			case types.ToolResult:
				refs = append(refs, v.Ref)
				walkBlocks(v.Content)
			case types.Document:
				walkBlocks(v.Content)
			}
		}
	}
	for _, m := range msgs {
		walkBlocks(m.Blocks)
	}
	return refs
}

// CheckpointBlobRefs lists the blob refs a set of checkpoints carries, so a
// subject erasure can report them without loading the run state again.
func CheckpointBlobRefs(cps []Checkpoint) []string {
	var refs []string
	for _, cp := range cps {
		refs = append(refs, jsonBlobRefs(cp.Data)...)
	}
	slices.Sort(refs)
	return slices.Compact(refs)
}

func jsonBlobRefs(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil
	}
	var refs []string
	var walk func(node any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if ref, ok := n["Ref"].(string); ok && ref != "" {
				refs = append(refs, ref)
			}
			for _, child := range n {
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(v)
	return refs
}

// EraseSessions implements RunEraser on the memory runs store: it drops the
// sessions' run rows and the operation index entries pointing at them.
// Every removed run id is recorded with the session whose erasure removed
// it, and a later call naming that session reports the id again until
// CompleteRunErasure clears it.
func (s *MemoryRuns) EraseSessions(_ context.Context, sessionIDs []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	named := make(map[string]bool, len(sessionIDs))
	for _, sessionID := range sessionIDs {
		named[sessionID] = true
	}
	var runIDs []string
	for runID, sessionID := range s.erasedRuns {
		if named[sessionID] {
			runIDs = append(runIDs, runID)
		}
	}
	removed := make(map[string]struct{})
	for _, sessionID := range sessionIDs {
		for runID := range s.bySess[sessionID] {
			if _, ok := s.runs[runID]; ok {
				delete(s.runs, runID)
				removed[runID] = struct{}{}
				runIDs = append(runIDs, runID)
			}
			s.erasedRuns[runID] = sessionID
		}
		delete(s.bySess, sessionID)
		delete(s.onSess, sessionID)
	}
	// One pass over the operation index for the whole removed set: no run
	// row stores the tenant its operation key was minted under, and a run
	// refreshed under another operation id holds several aliases, so an
	// exact-key delete cannot be proven complete.
	for op, runID := range s.byOp {
		if _, ok := removed[runID]; ok {
			delete(s.byOp, op)
		}
	}
	sort.Strings(runIDs)
	return slices.Compact(runIDs), nil
}

// CompleteRunErasure implements RunErasureCompleter: it drops the record
// entries of the run ids one driver call released to the event log. Ids
// left out keep their entry, so an overlapping batch cannot clear another
// batch's unfinished erasure.
func (s *MemoryRuns) CompleteRunErasure(_ context.Context, runIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, runID := range runIDs {
		delete(s.erasedRuns, runID)
	}
	return nil
}

var _ RunErasureCompleter = (*MemoryRuns)(nil)

// EraseRuns implements EventEraser on the memory event log: it drops the
// runs' rings and sequence counters and, with them, the compaction
// publication fingerprints, so a publication re-recorded after erasure is
// accepted as new.
func (s *MemoryEventLog) EraseRuns(_ context.Context, runIDs []string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, runID := range runIDs {
		if ring, ok := s.rings[runID]; ok {
			n += ring.count
			ring.head, ring.count = 0, 0
			ring.slots = nil
			delete(s.rings, runID)
		}
		delete(s.next, runID)
		delete(s.compactionPubs, runID)
	}
	return n, nil
}

// EraseSessions implements CheckpointEraser on the memory checkpoint store.
func (s *MemoryCheckpoints) EraseSessions(_ context.Context, sessionIDs []string) ([]Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make(map[string]bool, len(sessionIDs))
	for _, id := range sessionIDs {
		ids[id] = true
	}
	var erased []Checkpoint
	for tok, rec := range s.toks {
		if !ids[rec.cp.SessionID] {
			continue
		}
		erased = append(erased, cloneCheckpoint(rec.cp))
		delete(s.toks, tok)
	}
	for runID, tok := range s.byRun {
		if _, ok := s.toks[tok]; !ok {
			delete(s.byRun, runID)
		}
	}
	sort.Slice(erased, func(i, j int) bool { return erased[i].RunID < erased[j].RunID })
	return erased, nil
}

func (s *MemoryNotes) deleteOwnedNotes(key NotesKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byKey, key)
	delete(s.memory, key)
}

// DeleteSessionDependents drops the session-scope notes and memory of one
// session, so registering the notes store as a session dependent carries
// them through the delete cascade. The subject-scope records need the
// subject erasure surface instead.
func (s *MemoryNotes) DeleteSessionDependents(_ context.Context, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.byKey {
		if key.Scope == ScopeSession && key.Session == sessionID {
			delete(s.byKey, key)
		}
	}
	for key := range s.memory {
		if key.Scope == ScopeSession && key.Session == sessionID {
			delete(s.memory, key)
		}
	}
	return nil
}

// CopySessionDependents copies nothing: session notes are not inherited by
// a fork.
func (s *MemoryNotes) CopySessionDependents(_ context.Context, _, _ string) error {
	return nil
}

// EraseSessions implements SessionEraser on the memory session log. Its
// pending entries carry an empty generation, so the legacy CompleteErasure
// clears them.
func (s *MemorySessionLog) EraseSessions(ctx context.Context, tenant, subject string) (ErasedSessions, error) {
	return s.eraseSessions(ctx, tenant, subject, "")
}

// EraseSessionsWithGeneration implements GenerationSessionEraser on the
// memory session log. Every pending entry the call reports carries the
// fresh generation it returns, so a completion for an earlier attempt
// cannot clear a recreated session's newer erasure record.
func (s *MemorySessionLog) EraseSessionsWithGeneration(ctx context.Context, tenant, subject string) (ErasedSessions, ErasureGeneration, error) {
	generation, err := newErasureGeneration()
	if err != nil {
		return ErasedSessions{}, "", err
	}
	out, err := s.eraseSessions(ctx, tenant, subject, generation)
	if err != nil {
		return ErasedSessions{}, "", err
	}
	return out, generation, nil
}

func newErasureGeneration() (ErasureGeneration, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("erase generation: %w", err)
	}
	return ErasureGeneration(hex.EncodeToString(b[:])), nil
}

// eraseSessions is the shared erasure body. A live lease refuses the erase
// with types.ErrRunActive; a failed probe aborts with the probe error.
// Every named session the erasure removes writes itself into the erasure
// record with its history blob refs, and the record replays as Deleted
// until the matching completion clears the completed ids, so an
// interrupted erasure resumes instead of stranding the id-keyed records.
// A linked child the cascade removes under a named session stays outside
// the record: the cascade's ordinary delete entries carry it.
func (s *MemorySessionLog) eraseSessions(ctx context.Context, tenant, subject string, generation ErasureGeneration) (ErasedSessions, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner := types.SessionOwner{Tenant: tenant, Subject: subject}
	out := ErasedSessions{}
	seen := make(map[string]struct{}, len(s.erased[owner]))
	for id, entry := range s.erased[owner] {
		out.Deleted = append(out.Deleted, id)
		seen[id] = struct{}{}
		out.BlobRefs = append(out.BlobRefs, entry.refs...)
	}
	var live []string
	for id, rec := range s.sessions {
		if rec.meta.Owner != owner {
			continue
		}
		if rec.meta.Hold != "" {
			out.Held = append(out.Held, id)
			continue
		}
		if err := s.checkSubtreeLocked(ctx, id); err != nil {
			return ErasedSessions{}, fmt.Errorf("erase session %s: %w", id, err)
		}
		live = append(live, id)
	}
	sort.Strings(live)
	sort.Strings(out.Deleted)
	sort.Strings(out.Held)
	// Only the sessions the erasure names run the erasure cascade entry;
	// a child removed under a parent keeps the ordinary delete entry.
	erasing := make(map[string]bool, len(live))
	for _, id := range live {
		erasing[id] = true
	}
	// Decode the named histories before the first removal, so a decode
	// failure leaves the sessions and their dependents untouched; a
	// cascaded child is outside the named set and is not decoded.
	refsOf := make(map[string][]string, len(live))
	for _, id := range live {
		refs, err := s.erasureRefs(ctx, s.sessions[id])
		if err != nil {
			return ErasedSessions{}, fmt.Errorf("erase session %s: %w", id, err)
		}
		refsOf[id] = refs
	}
	if s.erased[owner] == nil && len(live) > 0 {
		s.erased[owner] = make(map[string]erasureEntry, len(live))
	}
	// Entries an earlier attempt left ride in this call's batch, so stamp
	// them with this call's generation too: its completion owns them,
	// while a stale completion for the earlier generation cannot clear the
	// record. A recreated session is recorded again during the removal
	// walk with the same generation.
	for id := range seen {
		entry := s.erased[owner][id]
		entry.generation = generation
		s.erased[owner][id] = entry
	}
	// The record entry lands inside the removal walk, immediately before
	// the session leaves the store, so a failure part-way replays exactly
	// the named sessions removed. The hook also fires for a cascaded
	// child; only the named set enters the record.
	record := func(id string) {
		if !erasing[id] {
			return
		}
		refs := refsOf[id]
		if prev, ok := s.erased[owner][id]; ok {
			refs = append(slices.Clone(prev.refs), refs...)
			sort.Strings(refs)
			refs = slices.Compact(refs)
		}
		s.erased[owner][id] = erasureEntry{refs: refs, generation: generation}
		if _, done := seen[id]; !done {
			seen[id] = struct{}{}
			out.Deleted = append(out.Deleted, id)
		}
		out.BlobRefs = append(out.BlobRefs, refsOf[id]...)
	}
	for _, id := range live {
		if err := s.removeLocked(ctx, id, erasing, record, false); err != nil {
			return ErasedSessions{}, fmt.Errorf("erase session %s: %w", id, err)
		}
		if err := s.appendErasure(ctx, id, tenant, subject, "erased"); err != nil {
			return ErasedSessions{}, err
		}
	}
	sort.Strings(out.Deleted)
	for _, id := range out.Held {
		if err := s.appendErasure(ctx, id, tenant, subject, "held"); err != nil {
			return ErasedSessions{}, err
		}
	}
	sort.Strings(out.BlobRefs)
	out.BlobRefs = slices.Compact(out.BlobRefs)
	return out, nil
}

// erasureRefs decodes the record's raw message envelopes the way Load
// does, so a corrupted record refuses the erasure instead of yielding a
// partial blob-ref list.
func (s *MemorySessionLog) erasureRefs(ctx context.Context, rec *sessionRecord) ([]string, error) {
	msgs := make([]types.Message, len(rec.rawMessages))
	for i, raw := range rec.rawMessages {
		var env RecordEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("load message: %w", err)
		}
		msg, err := DecodeRecord[types.Message](ctx, s.schemas, env)
		if err != nil {
			return nil, err
		}
		msgs[i] = msg
	}
	return HistoryBlobRefs(msgs), nil
}

// CompleteErasure clears the erasure record entries for the completed
// session ids. Ids left out keep their entry, so one batch finishing its
// own sessions cannot clear the record another batch still owes.
func (s *MemorySessionLog) CompleteErasure(ctx context.Context, tenant, subject string, sessionIDs []string) error {
	return s.CompleteErasureIf(ctx, tenant, subject, "", sessionIDs)
}

// CompleteErasureIf clears the completed session entries stamped with
// generation. An entry another generation stamped stays pending.
func (s *MemorySessionLog) CompleteErasureIf(_ context.Context, tenant, subject string, generation ErasureGeneration, sessionIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner := types.SessionOwner{Tenant: tenant, Subject: subject}
	entries := s.erased[owner]
	for _, id := range sessionIDs {
		if entry, ok := entries[id]; ok && entry.generation == generation {
			delete(entries, id)
		}
	}
	if len(entries) == 0 {
		delete(s.erased, owner)
	}
	return nil
}

var (
	_ ErasureCompleter           = (*MemorySessionLog)(nil)
	_ GenerationSessionEraser    = (*MemorySessionLog)(nil)
	_ GenerationErasureCompleter = (*MemorySessionLog)(nil)
)

// Delete removes one tenant/session map; a missing map is already erased.
func (s *MemoryRedactionMaps) Delete(_ context.Context, tenant, session string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.maps, redactionMapKey{tenant: tenant, session: session})
	return nil
}

// EraseNotes includes notes whose sessions have already aged out.
func (s *MemoryNotes) EraseNotes(ctx context.Context, tenant, subject string, held []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for key := range s.byKey {
		if key.Tenant == tenant && key.Subject == subject && (key.Scope != ScopeSession || !slices.Contains(held, key.Session)) {
			delete(s.byKey, key)
		}
	}
	return nil
}

// EraseSubject implements MemoryEraser on the memory notes store: it drops
// the subject-scope entries and the erased sessions' session-scope entries
// and reports their ids.
func (s *MemoryNotes) EraseSubject(_ context.Context, tenant, subject string, sessions []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bySession := make(map[string]bool, len(sessions))
	for _, id := range sessions {
		bySession[id] = true
	}
	var ids []string
	for key, recs := range s.memory {
		if key.Tenant != tenant {
			continue
		}
		subjectHit := key.Scope == ScopeSubject && key.Subject == subject
		sessionHit := key.Scope == ScopeSession && key.Subject == subject && bySession[key.Session]
		if !subjectHit && !sessionHit {
			continue
		}
		for _, rec := range recs {
			ids = append(ids, rec.entry.ID)
		}
		delete(s.memory, key)
	}
	sort.Strings(ids)
	return ids, nil
}
