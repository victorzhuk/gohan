package stores

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// EntryState is the state of a journal entry. Reserved means the call
// started but its outcome is unknown; Completed means the result is
// recorded and replayable.
type EntryState int

const (
	Reserved EntryState = iota
	Completed
)

// Fingerprint pins a call's identity across retries: a pure function of the
// tool name and the canonical JSON of its arguments.
type Fingerprint string

// Entry is one journal record. Key is the CallID the entry is pinned to; a
// retried call inherits the key of an existing Reserved entry for the same
// fingerprint in the same session.
type Entry struct {
	State       EntryState
	Fingerprint Fingerprint
	Tool        string
	Key         string
	Args        json.RawMessage
	Result      types.ToolResult
	At          time.Time
	// Attempts counts the model attempts that started under this entry:
	// 1 for a plain call, 2 for a hedged pair. Zero for a tool entry.
	Attempts int
	// Endpoint names the winning endpoint of a model step. Empty for a
	// tool entry.
	Endpoint string
	// Finish records the finish reason the model step completed with.
	// Empty for a tool entry and for an entry written before the field
	// existed; replay applies the retry decisions only to an entry that
	// carries it.
	Finish types.FinishReason
}

// ErrJournalFingerprintMismatch reports that a call key was presented with
// a fingerprint differing from the stored entry's.
var ErrJournalFingerprintMismatch = errors.New("gohan: journal call key reused with a different fingerprint")

// ErrJournalCompleteMissed reports that Complete found no live
// reservation for the call key, so the result was not recorded.
var ErrJournalCompleteMissed = errors.New("gohan: journal completion found no live reservation")

// Journal records tool calls so a retried call replays the recorded result
// instead of re-executing. Results are needed for replay during a run's
// lifetime only; the audit record keeps ResultSHA and ResultBytes.
type Journal interface {
	Reserve(ctx context.Context, k types.CallKey, tool string, fp Fingerprint, args json.RawMessage) (Entry, bool, error)
	Complete(ctx context.Context, k types.CallKey, res types.ToolResult) error
	ByFingerprint(ctx context.Context, sessionID string, fp Fingerprint) ([]Entry, error)
	Unknown(ctx context.Context, sessionID string) ([]Entry, error)
}

// DefaultJournalTTL is how long an entry stays replayable after it was
// written.
const DefaultJournalTTL = 24 * time.Hour

// MemoryJournalOption configures NewMemoryJournal.
type MemoryJournalOption func(*MemoryJournal)

// WithMemoryJournalClock replaces the store clock. Expiry is judged
// against it, so tests drive time through it.
func WithMemoryJournalClock(now func() time.Time) MemoryJournalOption {
	return func(s *MemoryJournal) { s.now = now }
}

// WithJournalTTL overrides the replay window.
func WithJournalTTL(ttl time.Duration) MemoryJournalOption {
	return func(s *MemoryJournal) { s.ttl = ttl }
}

// WithMemoryJournalSchemas injects the schema registry entry reads decode
// through.
func WithMemoryJournalSchemas(reg *SchemaRegistry) MemoryJournalOption {
	return func(s *MemoryJournal) { s.schemas = reg }
}

func WithMemoryJournalRegion(region string) MemoryJournalOption {
	return func(s *MemoryJournal) { s.region = region }
}

func NewMemoryJournal(opts ...MemoryJournalOption) *MemoryJournal {
	s := &MemoryJournal{
		now:     time.Now,
		ttl:     DefaultJournalTTL,
		schemas: NewSchemaRegistry(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}
