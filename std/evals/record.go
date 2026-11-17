package evals

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// ErrImportRedactorRequired refuses a production-session import without a
// redactor: recorded sessions carry real subjects.
var ErrImportRedactorRequired = errors.New("gohan/evals: importing a production session requires a redactor")

// ImportOption adjusts Import.
type ImportOption func(*importSettings)

type importSettings struct {
	redactor        types.Redactor
	policy          types.RedactionPolicy
	includeOperator bool
	fromFeedback    bool
	feedback        stores.FeedbackStore
	sessionID       string
	name            string
}

// WithImportRedactor binds the redactor the import runs every block
// through before the case leaves the process.
func WithImportRedactor(r types.Redactor, p types.RedactionPolicy) ImportOption {
	return func(s *importSettings) { s.redactor, s.policy = r, p }
}

// FromFeedback names the feedback store, session and feedback entry the
// import reads the correction from.
func FromFeedback(store stores.FeedbackStore, sessionID, name string) ImportOption {
	return func(s *importSettings) {
		s.fromFeedback, s.feedback, s.sessionID, s.name = true, store, sessionID, name
	}
}

// IncludeOperator keeps operator turns in the imported case.
func IncludeOperator() ImportOption {
	return func(s *importSettings) { s.includeOperator = true }
}

// Import turns one recorded production session into the replayable cases
// a shadow run consumes: input and expected output hold the redacted
// text, and each case's tags carry the original tool sequence in call
// order.
func Import(ctx context.Context, h stores.History, opts ...ImportOption) ([]Case, error) {
	var s importSettings
	for _, opt := range opts {
		opt(&s)
	}
	if s.redactor == nil {
		return nil, ErrImportRedactorRequired
	}
	if s.fromFeedback && s.feedback == nil {
		return nil, errors.New("gohan/evals: feedback import requires a feedback store")
	}
	end := len(h.Messages)
	if !s.includeOperator {
		// The default cut stops at the first operator-origin block: operator
		// edits are human corrections, not model output to replay.
		for i, msg := range h.Messages {
			if hasOperatorBlock(msg.Blocks) {
				end = i
				break
			}
		}
	}
	considered := h.Messages[:end]
	var tools []string
	for _, msg := range considered {
		for _, b := range msg.Blocks {
			if use, ok := b.(types.ToolUse); ok {
				tools = append(tools, use.Name)
			}
		}
	}
	messages := make([]types.Message, len(considered))
	for i, msg := range considered {
		redacted, _, err := s.redactor.Redact(ctx, msg.Blocks, s.policy)
		if err != nil {
			return nil, fmt.Errorf("gohan/evals: redact imported session: %w", err)
		}
		messages[i] = types.Message{ID: msg.ID, Role: msg.Role, Blocks: redacted, Meta: msg.Meta}
	}
	var in, expected string
	for _, msg := range messages {
		if msg.Role == types.RoleUser && in == "" {
			in = textOf(msg.Blocks)
		}
		if msg.Role == types.RoleAssistant {
			expected = textOf(msg.Blocks)
		}
	}
	tags := tools
	if s.fromFeedback {
		entries, err := s.feedback.Feedback(ctx, s.sessionID)
		if err != nil {
			return nil, fmt.Errorf("gohan/evals: read feedback for session %s: %w", s.sessionID, err)
		}
		idx := slices.IndexFunc(entries, func(f stores.Feedback) bool { return f.Name == s.name })
		if idx < 0 {
			return nil, fmt.Errorf("gohan/evals: feedback entry %q not found in session %s", s.name, s.sessionID)
		}
		redacted, _, err := s.redactor.Redact(ctx, entries[idx].Correction, s.policy)
		if err != nil {
			return nil, fmt.Errorf("gohan/evals: redact feedback correction: %w", err)
		}
		expected = textOf(redacted)
		tags = append(tags, "feedback:"+s.name)
	}
	if s.includeOperator {
		tags = append(tags, "operator")
	}
	return []Case{{
		Input:    in,
		Expected: expected,
		Tags:     tags,
	}}, nil
}

func hasOperatorBlock(blocks []types.Block) bool {
	for _, b := range blocks {
		if b.BlockOrigin().Kind == types.OriginOperator {
			return true
		}
	}
	return false
}

func textOf(blocks []types.Block) string {
	var sb strings.Builder
	for _, b := range blocks {
		if t, ok := b.(types.Text); ok {
			sb.WriteString(t.Text)
		}
	}
	return sb.String()
}

// Metrics returns the metric registrations online evaluation carries.
func Metrics() []telemetry.Metric {
	return []telemetry.Metric{
		{Name: telemetry.MetricEvalScore, Labels: []string{"flow", "variant", "judge"}},
		{Name: telemetry.MetricEvalUnstable, Labels: []string{"flow", "judge"}},
	}
}
