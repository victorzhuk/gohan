// Package notes provides the durable working-state notes primitive: a
// notes_write tool backed by a NotesStore and a session-slot provider that
// assembles the saved notes into every request. The notes never enter the
// history, so truncation, compaction and a full run reset cannot touch
// them; the next run in the session reads them back from the store.
package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// DefaultMaxNotes is the assembled-size cap for the session slot.
const DefaultMaxNotes = 2048

type config struct {
	maxNotes        int
	redactor        types.Redactor
	redactionPolicy types.RedactionPolicy
	redactionMaps   stores.RedactionMaps
	allowUntrusted  bool
}

type Option func(*config)

func WithRedaction(redactor types.Redactor, policy types.RedactionPolicy, maps stores.RedactionMaps) Option {
	return func(c *config) {
		c.redactor, c.redactionPolicy, c.redactionMaps = redactor, policy, maps
	}
}

// WithMaxNotes caps the notes injected into the session slot, in bytes.
func WithMaxNotes(n int) Option {
	return func(c *config) { c.maxNotes = n }
}

// Notes is the session notes pair: a notes_write tool and the SlotSession
// provider. Both go through the same NotesStore, so what the tool writes
// the next run reads. The value is built once and shared by every run;
// per-request state comes only from ctx and args.
type Notes struct {
	store           stores.NotesStore
	max             int
	tool            types.Tool
	redactor        types.Redactor
	redactionPolicy types.RedactionPolicy
	redactionMaps   stores.RedactionMaps
}

// New builds the notes pair over the store.
func New(store stores.NotesStore, opts ...Option) (*Notes, error) {
	cfg := config{maxNotes: DefaultMaxNotes}
	for _, o := range opts {
		o(&cfg)
	}
	write, err := gohan.NewTool("notes_write",
		"Record durable notes for the session: progress, constraints and decisions that must survive a context reset",
		func(ctx context.Context, args writeArgs) (types.ToolResult, error) {
			ri, ok := types.RunInfoFrom(ctx)
			if !ok {
				return types.ToolResult{}, fmt.Errorf("notes_write: no run identity")
			}
			d, err := newContextGuard.Decide(ctx, guards.GuardInput{
				Stage:  types.StageContext,
				Origin: types.Origin{Kind: types.OriginTool, Name: "notes_write"},
				Blocks: []types.Block{types.Text{Text: args.Notes}},
				Run:    ri,
			})
			if err != nil {
				return types.ToolResult{}, fmt.Errorf("notes_write: guard: %w", guards.BlockedFromError(types.StageContext, err))
			}
			if guards.Undecided(d) {
				d.Value.Action = guards.Block
				d.Value.Reason = "undecided guard verdict"
			}
			switch d.Value.Action {
			case guards.Block:
				countContextRejected(ctx)
				return deniedWrite("notes_write denied: " + d.Value.Reason), nil
			case guards.Rewrite:
				text, ok := firstText(d.Value.Blocks)
				if !ok {
					return types.ToolResult{}, fmt.Errorf("notes_write: guard rewrite returned no text block")
				}
				args.Notes = text
			}
			key := sessionKey(ri)
			_, version, err := store.Read(ctx, key)
			if err != nil {
				return types.ToolResult{}, fmt.Errorf("notes_write: read notes: %w", err)
			}
			if args.ExpectedVersion != 0 {
				version = args.ExpectedVersion
			}
			if cfg.redactor != nil {
				text, err := redactText(ctx, &cfg, ri, args.Notes)
				if err != nil {
					return types.ToolResult{}, fmt.Errorf("notes_write: redact: %w", err)
				}
				args.Notes = text
			}
			next, err := store.Write(ctx, key, version, args.Notes)
			if err != nil {
				return types.ToolResult{}, fmt.Errorf("notes_write: %w", err)
			}
			return types.ToolResult{
				Content: []types.Block{types.Text{Text: fmt.Sprintf("notes saved at version %d", next)}},
				Outcome: types.Succeeded,
			}, nil
		},
		gohan.WithEffect(types.ReadOnly),
	)
	if err != nil {
		return nil, fmt.Errorf("notes_write: %w", err)
	}
	return &Notes{store: store, max: cfg.maxNotes, tool: write, redactor: cfg.redactor, redactionPolicy: cfg.redactionPolicy, redactionMaps: cfg.redactionMaps}, nil
}

// sessionKey addresses the session notes record for one run. The harness
// builds it from the run's identity, so a caller cannot name another
// tenant, subject or session.
func sessionKey(ri types.RunInfo) stores.NotesKey {
	return stores.NotesKey{
		Scope:   stores.ScopeSession,
		Tenant:  ri.Principal.Tenant,
		Subject: ri.Principal.Subject,
		Session: ri.SessionID,
	}
}

type writeArgs struct {
	Notes           string `json:"notes" desc:"the notes text that replaces the stored session notes"`
	ExpectedVersion int64  `json:"expected_version,omitempty" desc:"last version seen; omit to overwrite the current notes"`
}

// Spec returns the notes_write tool spec.
func (n *Notes) Spec() types.ToolSpec { return n.tool.Spec() }

// Call writes the notes through the store.
func (n *Notes) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	return n.tool.Call(ctx, args)
}

// Slot is the session slot: the notes travel outside the history.
func (n *Notes) Slot() types.ContextSlot { return types.SlotSession }

// Provide assembles the stored notes into the request. An empty store
// contributes no blocks.
func (n *Notes) Provide(ctx context.Context, ri types.RunInfo) ([]types.Block, error) {
	notes, _, err := n.store.Read(ctx, sessionKey(ri))
	if err != nil {
		return nil, fmt.Errorf("provide notes: %w", err)
	}
	if notes == "" {
		return nil, nil
	}
	notes = truncateNotes(notes, n.max)
	return []types.Block{types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginTool, Name: "notes"}},
		Text:      notes,
	}}, nil
}

func countContextRejected(ctx context.Context) {
	if tel := types.TelemetryFrom(ctx); tel != nil {
		tel.Count(ctx, "gohan.guard.context_rejected", 1, types.String("provider", "notes"))
	}
}

func firstText(blocks []types.Block) (string, bool) {
	for _, b := range blocks {
		if t, ok := b.(types.Text); ok {
			return t.Text, true
		}
	}
	return "", false
}

// redactText redacts one text block and records the pseudonyms in the
// session's map.
func redactText(ctx context.Context, cfg *config, ri types.RunInfo, text string) (string, error) {
	blocks, m, err := cfg.redactor.Redact(ctx, []types.Block{types.Text{Text: text}}, cfg.redactionPolicy)
	if err != nil {
		return "", fmt.Errorf("redact: %w", err)
	}
	if len(blocks) == 0 {
		return "", fmt.Errorf("redactor returned no blocks")
	}
	redacted, ok := blocks[0].(types.Text)
	if !ok {
		return "", fmt.Errorf("redactor returned %T, want Text", blocks[0])
	}
	if cfg.redactionMaps == nil {
		return "", fmt.Errorf("redaction map store missing")
	}
	m.Tenant, m.Session = ri.Principal.Tenant, ri.SessionID
	if old, err := cfg.redactionMaps.Get(ctx, m.Tenant, m.Session); err == nil {
		for token, entity := range old.Entries {
			if m.Entries == nil {
				m.Entries = make(map[string]types.Entity)
			}
			m.Entries[token] = entity
		}
	} else if !errors.Is(err, stores.ErrRedactionMapNotFound) {
		return "", fmt.Errorf("load redaction map: %w", err)
	}
	if err := cfg.redactionMaps.Put(ctx, m.Tenant, m.Session, m); err != nil {
		return "", fmt.Errorf("store redaction map: %w", err)
	}
	return redacted.Text, nil
}

// truncateNotes caps notes at max bytes without splitting a UTF-8 rune or
// a secret marker.
func truncateNotes(notes string, max int) string {
	if max <= 0 {
		max = DefaultMaxNotes
	}
	if len(notes) <= max {
		return notes
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(notes[cut]) {
		cut--
	}
	const marker = "<gohan:secret:"
	if i := strings.LastIndex(notes[:cut], "<"); i >= 0 && strings.HasPrefix(notes[i:], marker) {
		end := strings.IndexByte(notes[i:], '>')
		if end < 0 || i+end >= cut {
			cut = i
		}
	}
	return notes[:cut]
}
