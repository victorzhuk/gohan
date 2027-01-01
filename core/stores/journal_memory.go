package stores

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type journalRecord struct {
	entry    Entry
	raw      []byte
	key      types.CallKey
	expireAt time.Time
}

// MemoryJournal is the in-memory Journal reference implementation. The
// store clock is authoritative for expiry: a caller with a skewed clock
// cannot extend or cut short a replay window.
type MemoryJournal struct {
	mu      sync.Mutex
	byKey   map[types.CallKey]*journalRecord
	now     func() time.Time
	ttl     time.Duration
	schemas *SchemaRegistry
	region  string
}

func (s *MemoryJournal) Region() string { return s.region }

// SeedRecord installs envelope as the stored bytes of identity, so the next
// public read consumes them as persisted bytes. Seeding bypasses expiry:
// fixtures replay historical bytes, not client writes.
func (s *MemoryJournal) SeedRecord(_ context.Context, identity string, envelope RecordEnvelope) error {
	raw, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("seed %s: %w", identity, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.entrySlot(identity)
	if err != nil {
		return err
	}
	rec.raw = raw
	return nil
}

// StoredRecord returns the stored bytes of identity unchanged.
func (s *MemoryJournal) StoredRecord(_ context.Context, identity string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.entrySlot(identity)
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), rec.raw...), nil
}

// entrySlot resolves a "journal/<session>/<call>" identity. Session and
// call ids must not carry a slash.
func (s *MemoryJournal) entrySlot(identity string) (*journalRecord, error) {
	rest, ok := strings.CutPrefix(identity, "journal/")
	if !ok {
		return nil, fmt.Errorf("record identity %s: not a journal identity", identity)
	}
	sessionID, callID, _ := strings.Cut(rest, "/")
	rec, ok := s.byKey[types.CallKey{SessionID: sessionID, CallID: callID}]
	if !ok {
		return nil, fmt.Errorf("record identity %s: not found", identity)
	}
	return rec, nil
}

// decodeEntry reads the record's envelope through the registry. The stored
// bytes are never rewritten.
func (s *MemoryJournal) decodeEntry(ctx context.Context, rec *journalRecord) (Entry, error) {
	var env RecordEnvelope
	if err := json.Unmarshal(rec.raw, &env); err != nil {
		return Entry{}, fmt.Errorf("decode Entry envelope: %w", err)
	}
	return DecodeRecord[Entry](ctx, s.schemas, env)
}

// Reserve atomically claims the call key. For a new key it returns
// created=true with a Reserved entry; otherwise it returns the existing
// entry unchanged and created=false, so a concurrent second caller learns
// the outcome is already pinned. A key hit whose fingerprint differs from
// the stored entry's returns ErrJournalFingerprintMismatch. An expired
// entry is dropped and a fresh one created.
func (s *MemoryJournal) Reserve(ctx context.Context, k types.CallKey, tool string, fp Fingerprint, args json.RawMessage) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	// Expired entries are unreachable through every read; sweeping them on
	// the write path bounds the map for long-lived sessions.
	for key, rec := range s.byKey {
		if !now.Before(rec.expireAt) {
			delete(s.byKey, key)
		}
	}
	if rec, ok := s.byKey[k]; ok && now.Before(rec.expireAt) {
		entry, err := s.decodeEntry(ctx, rec)
		if err != nil {
			return Entry{}, false, err
		}
		if entry.Fingerprint != fp {
			return Entry{}, false, ErrJournalFingerprintMismatch
		}
		return entry, false, nil
	}
	entry := Entry{
		State:       Reserved,
		Fingerprint: fp,
		Tool:        tool,
		Key:         k.CallID,
		Args:        append(json.RawMessage(nil), args...),
		At:          now,
	}
	raw, err := encodeEnvelope("Entry", entry)
	if err != nil {
		return Entry{}, false, err
	}
	rec := &journalRecord{
		entry:    entry,
		raw:      raw,
		key:      k,
		expireAt: now.Add(s.ttl),
	}
	if s.byKey == nil {
		s.byKey = make(map[types.CallKey]*journalRecord)
	}
	s.byKey[k] = rec
	out := rec.entry
	out.Args = append(json.RawMessage(nil), rec.entry.Args...)
	return out, true, nil
}

// settled reports whether an entry already records an authoritative
// outcome: a Completed entry whose result is not Unknown. A live
// reservation and a Completed entry that still carries an Unknown outcome
// can still record their result.
func settled(e Entry) bool {
	return e.State == Completed && e.Result.Outcome != types.Unknown
}

// Complete records the result and moves the entry to Completed. The result
// is copied: nothing the caller passed stays aliased. Completing an expired
// or never-reserved entry returns ErrJournalCompleteMissed: silently
// dropping the result would let a run report clean without a replayable
// outcome. A settled entry records its outcome once and refuses a second
// completion; an entry that still carries an Unknown outcome is provisional,
// so verification may settle it with the authoritative result.
func (s *MemoryJournal) Complete(ctx context.Context, k types.CallKey, res types.ToolResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.byKey[k]
	if !ok || !s.now().Before(rec.expireAt) || settled(rec.entry) {
		return ErrJournalCompleteMissed
	}
	rec.entry.State = Completed
	rec.entry.Result = copyToolResult(res)
	rec.entry.At = s.now()
	raw, err := encodeEnvelope("Entry", rec.entry)
	if err != nil {
		return err
	}
	rec.raw = raw
	return nil
}

// ModelCompletion carries the extended fields a model step records on its
// journal entry: the attempts that started, the winner's endpoint and the
// model finish reason.
type ModelCompletion struct {
	Attempts int
	Endpoint string
	// Finish lets replay apply the truncation and repair decisions to a
	// stale entry; an empty Finish is a legacy entry replay treats
	// without them.
	Finish types.FinishReason
}

// ModelCompleter is implemented by journals that carry the model step's
// extended entry fields. The base Journal interface stays unchanged, so a
// store without the extension keeps compiling; the driver degrades to a
// plain Complete when the assertion fails.
type ModelCompleter interface {
	CompleteModel(ctx context.Context, k types.CallKey, res types.ToolResult, mc ModelCompletion) error
}

// CompleteModel records the result and the model step's extended fields.
func (s *MemoryJournal) CompleteModel(ctx context.Context, k types.CallKey, res types.ToolResult, mc ModelCompletion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byKey[k]
	if !ok || !s.now().Before(rec.expireAt) || settled(rec.entry) {
		return ErrJournalCompleteMissed
	}
	rec.entry.State = Completed
	rec.entry.Result = copyToolResult(res)
	rec.entry.Attempts = mc.Attempts
	rec.entry.Endpoint = mc.Endpoint
	rec.entry.Finish = mc.Finish
	rec.entry.At = s.now()
	raw, err := encodeEnvelope("Entry", rec.entry)
	if err != nil {
		return err
	}
	rec.raw = raw
	return nil
}

// ByFingerprint lists the session's non-expired entries for a fingerprint.
func (s *MemoryJournal) ByFingerprint(ctx context.Context, sessionID string, fp Fingerprint) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	var out []Entry
	for _, rec := range s.byKey {
		if rec.key.SessionID != sessionID || rec.entry.Fingerprint != fp {
			continue
		}
		if !now.Before(rec.expireAt) {
			continue
		}
		e, err := s.decodeEntry(ctx, rec)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// Unknown lists non-expired entries whose outcome is still unsettled: a
// Reserved entry whose execution errored never carries a result, and a
// Completed entry may carry an Unknown result from an interrupted call.
// Both stay visible to reconciliation; a settled outcome leaves the list.
func (s *MemoryJournal) Unknown(ctx context.Context, sessionID string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var out []Entry
	for _, rec := range s.byKey {
		if rec.key.SessionID != sessionID || !now.Before(rec.expireAt) {
			continue
		}
		reserved := rec.entry.State == Reserved
		uncertain := rec.entry.State == Completed && rec.entry.Result.Outcome == types.Unknown
		if !reserved && !uncertain {
			continue
		}
		e, err := s.decodeEntry(ctx, rec)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func copyToolResult(res types.ToolResult) types.ToolResult {
	out := res
	if res.Content != nil {
		out.Content = make([]types.Block, len(res.Content))
		copy(out.Content, res.Content)
	}
	if res.Error != nil {
		e := *res.Error
		out.Error = &e
	}
	return out
}
