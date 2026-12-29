package gohan

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// redactionBundle carries the redaction wiring one lifecycle binds: the
// redactor, its policy and the map store the redacted entities persist
// through. WithLifecycleRedaction folds its four arguments so the
// correlated triple travels as one value and the session id stays the
// separate identity field.
type redactionBundle struct {
	redactor types.Redactor
	policy   types.RedactionPolicy
	maps     stores.RedactionMaps
}

// WithLifecycleRedaction binds the redactor a suspension and its history
// appends redact through, its policy, the map store the entity maps persist
// in, and the session id the maps key on.
func WithLifecycleRedaction(redactor types.Redactor, policy types.RedactionPolicy, maps stores.RedactionMaps, sessionID string) LifecycleOption {
	return func(lc *Lifecycle) {
		lc.redaction = redactionBundle{redactor: redactor, policy: policy, maps: maps}
		lc.sessionID = sessionID
	}
}

func (b redactionBundle) enabled() bool {
	return b.redactor != nil && len(b.policy.Detectors) > 0
}

// appendMessages redacts one batch of messages through the bundle and
// appends the redacted copy to log. Without a configured redactor and
// detector policy the append stays exactly as it was.
func (b redactionBundle) appendMessages(ctx context.Context, log stores.SessionLog, sessionID string, expected int64, msgs ...types.Message) (int64, error) {
	if !b.enabled() {
		return log.Append(ctx, sessionID, expected, msgs...)
	}
	redacted, err := redactMessages(ctx, sessionID, msgs, b)
	if err != nil {
		return 0, err
	}
	return log.Append(ctx, sessionID, expected, redacted...)
}

// appender adapts appendMessages to the lifecycle history port.
func (b redactionBundle) appender(log stores.SessionLog, sessionID string) HistoryAppender {
	return AppendFunc(func(ctx context.Context, expected int64, msgs ...types.Message) (int64, error) {
		return b.appendMessages(ctx, log, sessionID, expected, msgs...)
	})
}

// redactMessages redacts one batch of history messages through the bundle.
func redactMessages(ctx context.Context, sessionID string, msgs []types.Message, b redactionBundle) ([]types.Message, error) {
	if !b.enabled() || len(msgs) == 0 {
		return msgs, nil
	}
	var blocks []types.Block
	for _, msg := range msgs {
		blocks = append(blocks, msg.Blocks...)
	}
	redacted, err := b.redactBlocks(ctx, sessionID, blocks)
	if err != nil {
		return nil, err
	}
	out := append([]types.Message(nil), msgs...)
	offset := 0
	for i := range out {
		n := len(out[i].Blocks)
		out[i].Blocks = redacted[offset : offset+n]
		offset += n
	}
	return out, nil
}

// redactBlocks applies the configured redactor to every text-bearing field
// in blocks, including nested tool results and tool-call arguments, and
// merges the produced entity map into the session's stored map.
func (b redactionBundle) redactBlocks(ctx context.Context, sessionID string, blocks []types.Block) ([]types.Block, error) {
	if !b.enabled() || len(blocks) == 0 {
		return blocks, nil
	}
	var texts []types.Block
	collectRedactable(blocks, &texts)
	if len(texts) == 0 {
		return blocks, nil
	}
	info, _ := types.RunInfoFrom(ctx)
	if info.Principal.Tenant == "" {
		if p, ok := types.PrincipalFrom(ctx); ok {
			info.Principal = p
		}
	}
	info.SessionID = sessionID
	ctx = types.WithRunInfo(ctx, info)
	redacted, m, err := b.redactor.Redact(ctx, texts, b.policy)
	if err != nil {
		return nil, fmt.Errorf("redact history: %w", err)
	}
	if len(redacted) != len(texts) {
		return nil, fmt.Errorf("redact history: redactor returned %d blocks, want %d", len(redacted), len(texts))
	}
	if b.maps == nil {
		return nil, fmt.Errorf("redaction map store missing")
	}
	m.Session, m.Tenant = sessionID, info.Principal.Tenant
	if old, err := b.maps.Get(ctx, info.Principal.Tenant, sessionID); err == nil {
		for token, entity := range old.Entries {
			if m.Entries == nil {
				m.Entries = make(map[string]types.Entity)
			}
			m.Entries[token] = entity
		}
	} else if !errors.Is(err, stores.ErrRedactionMapNotFound) {
		return nil, fmt.Errorf("load redaction map: %w", err)
	}
	if err := b.maps.Put(ctx, info.Principal.Tenant, sessionID, m); err != nil {
		return nil, fmt.Errorf("store redaction map: %w", err)
	}
	cursor := 0
	out, err := applyRedactedBlocks(blocks, redacted, &cursor)
	if err != nil {
		return nil, err
	}
	if cursor != len(redacted) {
		return nil, fmt.Errorf("redact history: consumed %d of %d blocks", cursor, len(redacted))
	}
	return out, nil
}

// collectRedactable flattens every text-bearing field of blocks into Text
// blocks the redactor can span. Nested block containers and tool-call
// arguments ride the same pass so one map entry covers the whole entity.
func collectRedactable(blocks []types.Block, out *[]types.Block) {
	for _, block := range blocks {
		switch v := block.(type) {
		case types.Text:
			*out = append(*out, types.Text{Text: v.Text})
		case types.Reasoning:
			if v.Text != "" {
				*out = append(*out, types.Text{Text: v.Text})
			}
		case types.ToolUse:
			if len(v.Args) > 0 {
				*out = append(*out, types.Text{Text: string(v.Args)})
			}
		case types.ToolResult:
			collectRedactable(v.Content, out)
			if v.Error != nil && v.Error.Message != "" {
				*out = append(*out, types.Text{Text: v.Error.Message})
			}
		case types.Document:
			collectRedactable(v.Content, out)
		case types.Compaction:
			collectRedactable(v.Summary, out)
		}
	}
}

// applyRedactedBlocks reconciles the redacted Text stream back into the
// original block tree in the same traversal order collectRedactable uses.
func applyRedactedBlocks(blocks []types.Block, redacted []types.Block, cursor *int) ([]types.Block, error) {
	if len(blocks) == 0 {
		return blocks, nil
	}
	out := make([]types.Block, len(blocks))
	for i, block := range blocks {
		switch v := block.(type) {
		case types.Text:
			text, err := nextRedactedText(redacted, cursor)
			if err != nil {
				return nil, err
			}
			v.Text = text
			out[i] = v
		case types.Reasoning:
			if v.Text != "" {
				text, err := nextRedactedText(redacted, cursor)
				if err != nil {
					return nil, err
				}
				v.Text = text
			}
			out[i] = v
		case types.ToolUse:
			if len(v.Args) > 0 {
				text, err := nextRedactedText(redacted, cursor)
				if err != nil {
					return nil, err
				}
				if !jsontext.Value(text).IsValid() {
					return nil, fmt.Errorf("redact tool arguments: redacted value is not valid json")
				}
				v.Args = jsontext.Value(text)
			}
			out[i] = v
		case types.ToolResult:
			content, err := applyRedactedBlocks(v.Content, redacted, cursor)
			if err != nil {
				return nil, err
			}
			v.Content = content
			if v.Error != nil && v.Error.Message != "" {
				text, err := nextRedactedText(redacted, cursor)
				if err != nil {
					return nil, err
				}
				cloned := *v.Error
				cloned.Message = text
				v.Error = &cloned
			}
			out[i] = v
		case types.Document:
			content, err := applyRedactedBlocks(v.Content, redacted, cursor)
			if err != nil {
				return nil, err
			}
			v.Content = content
			out[i] = v
		case types.Compaction:
			summary, err := applyRedactedBlocks(v.Summary, redacted, cursor)
			if err != nil {
				return nil, err
			}
			v.Summary = summary
			out[i] = v
		default:
			out[i] = block
		}
	}
	return out, nil
}

func nextRedactedText(redacted []types.Block, cursor *int) (string, error) {
	if *cursor >= len(redacted) {
		return "", fmt.Errorf("redact history: redactor returned too few blocks")
	}
	text, ok := redacted[*cursor].(types.Text)
	if !ok {
		return "", fmt.Errorf("redact history: redactor returned %T, want Text", redacted[*cursor])
	}
	*cursor++
	return text.Text, nil
}

func (lc *Lifecycle) redactMessages(ctx context.Context, msgs []types.Message) ([]types.Message, error) {
	return redactMessages(ctx, lc.sessionID, msgs, lc.redaction)
}

// redactState applies the configured redaction policy to the resumable
// checkpoint state: pending tool calls and the native driver record both
// carry call arguments and settled tool results.
func (lc *Lifecycle) redactState(ctx context.Context, st runtime.State) (runtime.State, error) {
	if !lc.redaction.enabled() {
		return st, nil
	}
	backend, hasBackend, err := decodeBackendForRedaction(st.Backend)
	if err != nil {
		return st, err
	}
	var batch *nativeBatchContinuation
	if hasBackend && backend.Driver != nil {
		batch = backend.Driver.Batch
	}
	blocks := make([]types.Block, 0, len(st.Pending))
	for _, call := range st.Pending {
		blocks = append(blocks, call)
	}
	callStart, resultStart := -1, -1
	if batch != nil {
		callStart = len(blocks)
		for _, call := range batch.Calls {
			blocks = append(blocks, call)
		}
		resultStart = len(blocks)
		for _, res := range batch.Results {
			blocks = append(blocks, res)
		}
	}
	redacted, err := lc.redaction.redactBlocks(ctx, lc.sessionID, blocks)
	if err != nil {
		return st, err
	}
	pending := make([]types.ToolUse, len(st.Pending))
	for i := range pending {
		call, ok := redacted[i].(types.ToolUse)
		if !ok {
			return st, fmt.Errorf("redact checkpoint state: pending call %d became %T", i, redacted[i])
		}
		pending[i] = call
	}
	st.Pending = pending
	if batch == nil {
		return st, nil
	}
	calls := make([]types.ToolUse, len(batch.Calls))
	for i := range calls {
		call, ok := redacted[callStart+i].(types.ToolUse)
		if !ok {
			return st, fmt.Errorf("redact checkpoint state: batch call %d became %T", i, redacted[callStart+i])
		}
		calls[i] = call
	}
	results := make([]types.ToolResult, len(batch.Results))
	for i := range results {
		res, ok := redacted[resultStart+i].(types.ToolResult)
		if !ok {
			return st, fmt.Errorf("redact checkpoint state: batch result %d became %T", i, redacted[resultStart+i])
		}
		results[i] = res
	}
	batch.Calls, batch.Results = calls, results
	enc, err := encodeNativeBackend(backend)
	if err != nil {
		return st, err
	}
	st.Backend = enc
	return st, nil
}

func decodeBackendForRedaction(raw []byte) (nativeBackend, bool, error) {
	if len(raw) == 0 {
		return nativeBackend{}, false, nil
	}
	backend, err := decodeNativeBackend(runtime.State{Backend: raw})
	if err != nil {
		return nativeBackend{}, false, fmt.Errorf("redact checkpoint state: %w", err)
	}
	return backend, true, nil
}

// redactApprovals applies the configured redaction policy to the persisted
// approval requests a suspension carries before the checkpoint is encoded.
// The fingerprint is recomputed from the redacted arguments so it never
// carries the raw entity text.
func (lc *Lifecycle) redactApprovals(ctx context.Context, r runtime.AgentRun, aps []checkpointApproval) error {
	if len(aps) == 0 || !lc.redaction.enabled() {
		return nil
	}
	blocks := make([]types.Block, len(aps))
	for i := range aps {
		blocks[i] = aps[i].Call
	}
	redacted, err := lc.redaction.redactBlocks(ctx, lc.sessionID, blocks)
	if err != nil {
		return err
	}
	for i := range aps {
		call, ok := redacted[i].(types.ToolUse)
		if !ok {
			return fmt.Errorf("redact approvals: call %d became %T", i, redacted[i])
		}
		aps[i].Call = call
		aps[i].Fingerprint = ToolFingerprint(lc.specFor(r, call.Name), json.RawMessage(call.Args))
	}
	return nil
}
