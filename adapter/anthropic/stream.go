package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	gohansse "github.com/victorzhuk/gohan/adapter/internal/sse"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/tokens"
)

const maxStagedToolCalls = 128

// textTally carries the three inputs the token heuristic reads from text,
// so a stream is estimated without keeping its text.
type textTally struct {
	bytes, nonASCII int
	head            byte
	seen            bool
}

func (t *textTally) add(s string) {
	t.bytes += len(s)
	for _, r := range s {
		if r >= utf8.RuneSelf {
			t.nonASCII += utf8.RuneLen(r)
		}
	}
	if !t.seen {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			t.head, t.seen = trimmed[0], true
		}
	}
}

// tokens is the heuristic's text rule: JSON-like bytes/3, more than a
// quarter non-ASCII bytes/2, otherwise bytes/4, rounding up.
func (t textTally) tokens() int {
	switch {
	case t.bytes == 0:
		return 0
	case t.head == '{' || t.head == '[':
		return (t.bytes + 2) / 3
	case 4*t.nonASCII > t.bytes:
		return (t.bytes + 1) / 2
	default:
		return (t.bytes + 3) / 4
	}
}

// blockState owns one content block index: its call identity, its own
// argument fragments and its lifecycle, so two indices never share an
// accumulator.
type blockState struct {
	id      string
	name    string
	index   int
	tool    bool
	forced  bool
	done    bool
	emitted bool
	args    strings.Builder
}

type streamState struct {
	ctx          context.Context
	schemaForced bool
	usage        types.Usage
	usageSeen    bool
	req          types.ModelRequest
	streamed     textTally
	// stop and stopSeen record the message_delta stop reason; the finish
	// chunk is owed only at the terminal decision.
	stop         types.FinishReason
	stopSeen     bool
	blocks       map[int]*blockState
	specs        []types.ToolSpec
	providerTool []types.ToolUse
	// truncated records that an open tool index was pending when the
	// pending bytes got flushed. The flush marks those blocks emitted,
	// so the per-event recomputation loses the signal: the flag keeps
	// the truncation terminal owed at clean EOF.
	truncated bool
	token     string
}

func (m *Model) decode(ctx context.Context, r io.Reader, req types.ModelRequest, state *assembled, keyID string, yield func(types.ModelChunk, error) bool) {
	st := &streamState{ctx: ctx, schemaForced: state.schemaForced, specs: state.specs, req: req, token: state.token}
	for frame, err := range gohansse.Frames(r) {
		if err != nil {
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassTransient,
				Provider: providerName,
				Err:      fmt.Errorf("read stream: %w", err),
			})
			return
		}
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return
		}
		if !m.dispatch(st, frame, keyID, yield) {
			return
		}
	}
	m.end(st, keyID, false, yield)
}

func (m *Model) dispatch(st *streamState, frame gohansse.Frame, keyID string, yield func(types.ModelChunk, error) bool) bool {
	switch frame.Event {
	case "message_start":
		return messageStart(st, frame.Data, yield)
	case "content_block_start":
		return contentBlockStart(st, frame.Data, yield)
	case "content_block_delta":
		return contentBlockDelta(st, frame.Data, yield)
	case "content_block_stop":
		return contentBlockStop(st, frame.Data, yield)
	case "message_delta":
		return messageDelta(st, frame.Data, yield)
	case "error":
		return streamErrorToken(frame.Data, yield, st.token)
	case "message_stop":
		m.end(st, keyID, true, yield)
		return false
	}
	return true
}

// canceled reports the caller's cancellation: the context of the stream
// ended.
func (st *streamState) canceled() bool {
	return st.ctx.Err() != nil
}

// reportCancel yields the terminal cancellation exactly once: no chunk,
// no finish and no usage may follow it.
func (st *streamState) reportCancel(yield func(types.ModelChunk, error) bool) bool {
	yield(types.ModelChunk{}, context.Cause(st.ctx))
	return false
}

// end is the terminal decision: message_stop (stopped) or clean EOF. A
// stream with neither a recognized stop reason at message_stop nor an
// open tool block ends prematurely: a malformed staged batch refuses as
// ClassPermanent, anything else fails as ClassTransient, and nothing else
// is emitted. Otherwise the staged batch is validated and emitted in block
// index order, the finish follows, and usage is reported once.
func (m *Model) end(st *streamState, keyID string, stopped bool, yield func(types.ModelChunk, error) bool) {
	if !flushOpenBlocks(st, yield) {
		return
	}
	if st.canceled() {
		st.reportCancel(yield)
		return
	}
	if !st.truncated && (!st.stopSeen || !stopped) {
		if err := batchRefusal(st); err != nil {
			yield(types.ModelChunk{}, err)
			return
		}
		detail := "before message_stop"
		if stopped {
			detail = "without a stop reason"
		}
		yield(types.ModelChunk{}, &types.ModelError{
			Class:    types.ClassTransient,
			Provider: providerName,
			Err:      errors.New("provider ended the stream " + detail),
		})
		return
	}
	if st.canceled() {
		st.reportCancel(yield)
		return
	}
	if !st.truncated && st.stop != types.FinishRefusal {
		if !emitBatch(st, yield) {
			return
		}
	}
	if st.canceled() {
		st.reportCancel(yield)
		return
	}
	finish := st.stop
	if st.truncated {
		finish = types.FinishMaxTokens
	}
	if !yield(types.ModelChunk{Finish: finish}, nil) {
		return
	}
	m.reportUsage(st, keyID, yield)
}

// completedBlocks returns the finished ordinary tool blocks in ascending
// block-index order; a forced block stays text and never joins the batch.
func completedBlocks(st *streamState) []*blockState {
	if len(st.blocks) == 0 {
		return nil
	}
	idx := make([]int, 0, len(st.blocks))
	for i, b := range st.blocks {
		if b.tool && b.done && !b.forced {
			idx = append(idx, i)
		}
	}
	sort.Ints(idx)
	out := make([]*blockState, 0, len(idx))
	for _, i := range idx {
		out = append(out, st.blocks[i])
	}
	return out
}

// batchRefusal reports the first completed call whose staged arguments are
// not valid JSON, so a malformed batch refuses before any executable call.
func batchRefusal(st *streamState) error {
	for _, b := range completedBlocks(st) {
		if args := b.args.String(); !json.Valid([]byte(args)) {
			return &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: providerName,
				Err:      fmt.Errorf("content block %d ended with invalid tool arguments %q", b.index, args),
			}
		}
	}
	return nil
}

// emitBatch validates the completed batch and yields one executable call
// per completed block in block-index order; the refusal wins over any
// emission.
func emitBatch(st *streamState, yield func(types.ModelChunk, error) bool) bool {
	if st.canceled() {
		return st.reportCancel(yield)
	}
	if err := batchRefusal(st); err != nil {
		yield(types.ModelChunk{}, err)
		return false
	}
	for _, b := range completedBlocks(st) {
		if st.canceled() {
			return st.reportCancel(yield)
		}
		if !yield(types.ModelChunk{
			Kind:    types.DeltaToolArgs,
			ToolUse: &types.ToolUse{ID: b.id, Name: b.name, Args: jsontext.Value(b.args.String())},
		}, nil) {
			return false
		}
	}
	return true
}

// reportUsage settles the usage record once at the terminal decision: the
// provider-reported counts stay intact, missing fields fall back to the
// shared heuristic over the original request and the streamed text and
// reasoning, and provider-executed calls are counted after the fallback
// record exists.
func (m *Model) reportUsage(st *streamState, keyID string, yield func(types.ModelChunk, error) bool) {
	if st.canceled() {
		st.reportCancel(yield)
		return
	}
	output := func() int {
		return tokens.Heuristic.Estimate(types.ModelRequest{
			Messages: []types.Message{{Blocks: []types.Block{types.Text{}}}},
		}, m.cfg.Profile.Caps) + st.streamed.tokens()
	}
	if !st.usageSeen {
		st.usage.InputTokens = tokens.Heuristic.Estimate(st.req, m.cfg.Profile.Caps)
		st.usage.OutputTokens = output()
		st.usage.Estimated = true
	} else if st.usage.OutputTokens == 0 {
		st.usage.OutputTokens = output()
		st.usage.Estimated = true
	}
	st.usage.KeyID = keyID
	st.usage.ModelVersion = orDefault(st.usage.ModelVersion, m.cfg.Profile.Version)
	gohan.CountProviderCalls(st.specs, st.providerTool, &st.usage)
	yield(types.ModelChunk{Usage: &st.usage}, nil)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func messageStart(st *streamState, data []byte, yield func(types.ModelChunk, error) bool) bool {
	var payload struct {
		Message struct {
			Model string `json:"model"`
			Usage struct {
				InputTokens              int `json:"input_tokens"`
				CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		yield(types.ModelChunk{}, decodeErr(err))
		return false
	}
	st.usage.InputTokens = payload.Message.Usage.InputTokens
	st.usage.CachedInputTokens = payload.Message.Usage.CacheReadInputTokens
	st.usage.CacheWriteTokens = payload.Message.Usage.CacheCreationInputTokens
	if st.usage.InputTokens < 0 || st.usage.CachedInputTokens < 0 || st.usage.CacheWriteTokens < 0 {
		yield(types.ModelChunk{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: providerName,
			Err:      errors.New("provider reported a negative usage count"),
		})
		return false
	}
	st.usage.ModelVersion = payload.Message.Model
	st.usageSeen = st.usage.InputTokens > 0 || st.usage.CacheWriteTokens > 0 || st.usage.CachedInputTokens > 0
	return true
}

func contentBlockStart(st *streamState, data []byte, yield func(types.ModelChunk, error) bool) bool {
	var payload struct {
		Index        int `json:"index"`
		ContentBlock struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"content_block"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		yield(types.ModelChunk{}, decodeErr(err))
		return false
	}
	b := &blockState{id: payload.ContentBlock.ID, name: payload.ContentBlock.Name, index: payload.Index}
	switch payload.ContentBlock.Type {
	case "tool_use":
		if payload.ContentBlock.ID == "" || payload.ContentBlock.Name == "" {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: providerName,
				Err:      fmt.Errorf("content block %d tool use has an empty id or name", payload.Index),
			})
			return false
		}
		b.tool = true
		b.forced = st.schemaForced
	case "server_tool_use":
		if payload.ContentBlock.Name == "" {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: providerName,
				Err:      fmt.Errorf("content block %d server tool use has an empty name", payload.Index),
			})
			return false
		}
		st.providerTool = append(st.providerTool, types.ToolUse{Name: payload.ContentBlock.Name})
	}
	if len(st.blocks) >= maxStagedToolCalls {
		yield(types.ModelChunk{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: providerName,
			Err:      fmt.Errorf("staged tool blocks above the count cap %d", maxStagedToolCalls),
		})
		return false
	}
	if st.blocks == nil {
		st.blocks = make(map[int]*blockState)
	}
	if _, dup := st.blocks[payload.Index]; dup {
		yield(types.ModelChunk{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: providerName,
			Err:      fmt.Errorf("provider repeated content block index %d", payload.Index),
		})
		return false
	}
	st.blocks[payload.Index] = b
	return true
}

func contentBlockDelta(st *streamState, data []byte, yield func(types.ModelChunk, error) bool) bool {
	var payload struct {
		Index int `json:"index"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			Signature   string `json:"signature"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		yield(types.ModelChunk{}, decodeErr(err))
		return false
	}
	switch payload.Delta.Type {
	case "text_delta":
		st.streamed.add(payload.Delta.Text)
		return yield(types.ModelChunk{Kind: types.DeltaText, Delta: payload.Delta.Text}, nil)
	case "thinking_delta":
		st.streamed.add(payload.Delta.Thinking)
		return yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: payload.Delta.Thinking}, nil)
	case "signature_delta":
		raw, err := base64.StdEncoding.DecodeString(payload.Delta.Signature)
		if err != nil {
			yield(types.ModelChunk{}, decodeErr(err))
			return false
		}
		st.streamed.add(string(raw))
		return yield(types.ModelChunk{Kind: types.DeltaSignature, Delta: string(raw)}, nil)
	case "input_json_delta":
		b := st.blocks[payload.Index]
		if b == nil || !b.tool {
			return true
		}
		total := len(payload.Delta.PartialJSON)
		for _, other := range st.blocks {
			total += other.args.Len()
		}
		if total > types.MaxToolArgsBytes {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: providerName,
				Err:      fmt.Errorf("content block %d streamed tool arguments above the byte cap", b.index),
			})
			return false
		}
		b.args.WriteString(payload.Delta.PartialJSON)
		if b.forced {
			return true
		}
		return yield(types.ModelChunk{
			Kind:    types.DeltaToolArgs,
			Delta:   payload.Delta.PartialJSON,
			ToolUse: &types.ToolUse{ID: b.id, Name: b.name},
		}, nil)
	}
	return true
}

func contentBlockStop(st *streamState, data []byte, yield func(types.ModelChunk, error) bool) bool {
	var payload struct {
		Index int `json:"index"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		yield(types.ModelChunk{}, decodeErr(err))
		return false
	}
	b := st.blocks[payload.Index]
	if b == nil || !b.tool || b.done {
		return true
	}
	args := b.args.String()
	if b.forced {
		b.done = true
		b.emitted = true
		if args == "" {
			return true
		}
		st.streamed.add(args)
		return yield(types.ModelChunk{Kind: types.DeltaText, Delta: args}, nil)
	}
	// The ordinary batch stages here: the terminal decision validates the
	// complete batch before any executable call is emitted.
	if b.args.Len() == 0 {
		b.args.WriteString("{}")
	}
	b.done = true
	return true
}

func messageDelta(st *streamState, data []byte, yield func(types.ModelChunk, error) bool) bool {
	var payload struct {
		Delta struct {
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
		Usage struct {
			InputTokens              *int `json:"input_tokens"`
			CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
			OutputTokens             *int `json:"output_tokens"`
			CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		yield(types.ModelChunk{}, decodeErr(err))
		return false
	}
	for _, count := range []*int{payload.Usage.InputTokens, payload.Usage.CacheReadInputTokens, payload.Usage.OutputTokens, payload.Usage.CacheCreationInputTokens} {
		if count != nil && *count < 0 {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: providerName,
				Err:      errors.New("provider reported a negative usage count"),
			})
			return false
		}
	}
	if payload.Usage.InputTokens != nil {
		st.usage.InputTokens = *payload.Usage.InputTokens
		st.usageSeen = true
	}
	if payload.Usage.CacheReadInputTokens != nil {
		st.usage.CachedInputTokens = *payload.Usage.CacheReadInputTokens
		st.usageSeen = true
	}
	if payload.Usage.OutputTokens != nil {
		st.usage.OutputTokens = *payload.Usage.OutputTokens
		st.usageSeen = true
	}
	if payload.Usage.CacheCreationInputTokens != nil {
		st.usage.CacheWriteTokens = *payload.Usage.CacheCreationInputTokens
		st.usageSeen = true
	}
	// The truncation is decided before the flush: the flush marks the open
	// blocks emitted, so afterwards no index looks unfinished any more.
	if !flushOpenBlocks(st, yield) {
		return false
	}
	if stop := payload.Delta.StopReason; stop != "" {
		finish, ok := stopFinish(stop)
		if !ok {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassTransient,
				Provider: providerName,
				Err:      fmt.Errorf("provider ended the stream with an unknown stop reason %q", stop),
			})
			return false
		}
		st.stop, st.stopSeen = finish, true
	}
	return true
}

// Ordinary tool fragments have already been exposed as previews. Forced
// output is buffered until the block closes or the stream truncates it.
func flushOpenBlocks(st *streamState, yield func(types.ModelChunk, error) bool) bool {
	// The truncation signal is sticky: the flush below marks the open blocks
	// emitted, so a later recomputation over the same blocks would lose it.
	blocks := openBlocks(st)
	if len(blocks) > 0 {
		st.truncated = true
	}
	for _, b := range blocks {
		if b.args.Len() == 0 {
			continue
		}
		b.emitted = true
		if !b.forced {
			continue
		}
		if st.canceled() {
			return st.reportCancel(yield)
		}
		args := b.args.String()
		st.streamed.add(args)
		if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: args}, nil) {
			return false
		}
	}
	return true
}

func openBlocks(st *streamState) []*blockState {
	if len(st.blocks) == 0 {
		return nil
	}
	idx := make([]int, 0, len(st.blocks))
	for i, b := range st.blocks {
		if b.tool && !b.done && !b.emitted {
			idx = append(idx, i)
		}
	}
	sort.Ints(idx)
	out := make([]*blockState, 0, len(idx))
	for _, i := range idx {
		out = append(out, st.blocks[i])
	}
	return out
}

func streamError(data []byte, yield func(types.ModelChunk, error) bool) bool {
	return streamErrorToken(data, yield, "")
}

func streamErrorToken(data []byte, yield func(types.ModelChunk, error) bool, token string) bool {
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		yield(types.ModelChunk{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: providerName,
			Err:      fmt.Errorf("malformed error frame: %w: %s", err, redactToken(token, frameSnippet(data))),
		})
		return false
	}
	class := classifyProviderError(0, payload.Error.Type)
	yield(types.ModelChunk{}, &types.ModelError{
		Class:    class,
		Provider: providerName,
		Code:     redactToken(token, payload.Error.Type),
		Err:      errors.New(redactToken(token, payload.Error.Message)),
	})
	return false
}

// frameSnippet bounds the raw provider bytes quoted in an error to 256
// bytes, so a malformed frame never carries the whole response body.
func frameSnippet(data []byte) string {
	const frameCap = 256
	if len(data) > frameCap {
		return string(data[:frameCap])
	}
	return string(data)
}

// stopFinish maps an Anthropic stop reason onto the shared finish reasons;
// an unrecognized reason reports false so the stream refuses it.
func stopFinish(stop string) (types.FinishReason, bool) {
	switch stop {
	case "end_turn", "stop_sequence":
		return types.FinishStop, true
	case "tool_use":
		return types.FinishToolUse, true
	case "max_tokens":
		return types.FinishMaxTokens, true
	case "refusal":
		return types.FinishRefusal, true
	default:
		return "", false
	}
}

func decodeErr(err error) error {
	return &types.ModelError{
		Class:    types.ClassPermanent,
		Provider: providerName,
		Err:      fmt.Errorf("decode response: %w", err),
	}
}
