package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/victorzhuk/gohan/adapter/internal/sse"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/tokens"
)

// maxStagedToolCalls bounds how many calls one stream may stage before it
// refuses the response, beside the aggregate argument byte cap.
const maxStagedToolCalls = 128

type wireToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type streamUsageObserverKey struct{}

// WithStreamUsageObserver reports normalized provider token counts when a stream
// reads them. The callback runs synchronously before yielding that frame's
// deltas. Reports are snapshots and must not be summed or treated as completion.
// Terminal chunks and cancellation errors retain their ordinary semantics.
func WithStreamUsageObserver(ctx context.Context, observe func(types.Usage)) context.Context {
	return context.WithValue(ctx, streamUsageObserverKey{}, observe)
}

type wireUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

func (u *wireUsage) reported() bool {
	if u == nil || u.PromptTokens < 0 || u.CompletionTokens < 0 || u.CacheWriteTokens < 0 {
		return false
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens < 0 {
		return false
	}
	cached := 0
	if u.PromptTokensDetails != nil {
		cached = u.PromptTokensDetails.CachedTokens
	}
	if cached > u.PromptTokens || u.CacheWriteTokens > u.PromptTokens || cached > u.PromptTokens-u.CacheWriteTokens {
		return false
	}
	return u.PromptTokens != 0 || u.CompletionTokens != 0
}

type wireChunk struct {
	Model   string `json:"model"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content          string              `json:"content"`
			ReasoningContent *string             `json:"reasoning_content"`
			Reasoning        *string             `json:"reasoning"`
			Refusal          string              `json:"refusal"`
			ToolCalls        []wireToolCallDelta `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage       `json:"usage"`
	Error *wireErrorDetail `json:"error"`
}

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

// toolCall accumulates one streamed tool call: the identity the provider
// sent and the argument fragments. The fragments stay apart from the
// identity so a preview never carries an executable argument set.
type toolCall struct {
	id        string
	name      string
	fragments []string
	bytes     int
}

// args joins the accumulated fragments once, when the call completes.
func (t *toolCall) args() string {
	switch len(t.fragments) {
	case 0:
		return ""
	case 1:
		return t.fragments[0]
	default:
		return strings.Join(t.fragments, "")
	}
}

// streamRun carries the state of one streamed response: the pending tool
// calls, the served model and the usage accounting.
type streamRun struct {
	provider *Provider
	req      types.ModelRequest
	keyID    string
	yield    func(types.ModelChunk, error) bool
	ctx      context.Context
	forced   bool
	observe  func(types.Usage)
	token    string

	served      string
	finish      string
	streamed    textTally
	pending     map[int]*toolCall
	order       []int
	completed   []types.ToolUse
	stagedBytes int
	wire        *wireUsage
	reported    bool
	refused     bool
}

// canceled reports the caller's cancellation: the context of the run
// ended the stream.
func (r *streamRun) canceled() bool {
	return r.ctx.Err() != nil
}

// reportCancel yields the terminal cancellation exactly once: no success
// chunk, no usage and no finish may follow it.
func (r *streamRun) reportCancel() bool {
	if r.reported {
		return false
	}
	r.reported = true
	r.yield(types.ModelChunk{}, context.Cause(r.ctx))
	return false
}

// reportUsage keeps the last valid nonzero report so absent or malformed
// trailing blocks cannot erase measured usage.
func (r *streamRun) reportUsage(u *wireUsage) {
	if !u.reported() {
		return
	}
	r.wire = u
	if r.observe != nil && !r.canceled() {
		r.observe(*r.reportedUsage())
	}
}

// stage records a recognized finish reason and defers the commit to
// [DONE] or clean EOF. A provider error or an unknown reason fails at
// once, before any pending call can be emitted. A staged refusal wins
// over whatever reason follows: the commit reports the refusal.
func (r *streamRun) stage(raw string) bool {
	if r.refused {
		return true
	}
	switch raw {
	case "tool_calls", "length", "content_filter", "stop":
		r.finish = raw
		return true
	case "error":
		r.fail(types.ClassTransient, errors.New("provider ended the stream with an error"))
		return false
	default:
		r.fail(types.ClassTransient, fmt.Errorf("provider ended the stream with an unknown reason %q", raw))
		return false
	}
}

// commit ends the stream at [DONE] (done) or at clean EOF. EOF without a
// staged reason and without a pending call is a premature end; a staged
// refusal ends a clean EOF too.
func (r *streamRun) commit(done bool) bool {
	if r.canceled() {
		return r.reportCancel()
	}
	if !done && r.finish == "" && !r.refused && len(r.pending) == 0 {
		r.fail(types.ClassTransient, errors.New("provider ended the stream without a finish reason"))
		return false
	}
	return r.end(r.finish)
}

// stream decodes the SSE body and yields chunks on the caller's goroutine.
// Generate owns and closes the response body; stream returns at the first
// refusal and yields nothing after a terminal error.
func (p *Provider) stream(ctx context.Context, resp *http.Response, req types.ModelRequest, keyID string, yield func(types.ModelChunk, error) bool) {
	observe, _ := ctx.Value(streamUsageObserverKey{}).(func(types.Usage))
	run := &streamRun{
		provider: p,
		req:      req,
		keyID:    keyID,
		yield:    yield,
		ctx:      ctx,
		forced:   p.forcedSchema(req),
		observe:  observe,
		token:    bearerToken(resp),
		pending:  map[int]*toolCall{},
	}
	for frame, err := range sse.Frames(resp.Body) {
		if err != nil {
			if run.canceled() {
				run.reportCancel()
				return
			}
			run.fail(types.ClassTransient, fmt.Errorf("read stream: %w", err))
			return
		}
		if run.canceled() {
			run.reportCancel()
			return
		}
		if bytes.Equal(bytes.TrimSpace(frame.Data), []byte("[DONE]")) {
			run.commit(true)
			return
		}
		var chunk wireChunk
		if err := json.Unmarshal(frame.Data, &chunk); err != nil {
			run.fail(types.ClassTransient, fmt.Errorf("decode stream chunk: %w", err))
			return
		}
		if chunk.Error != nil {
			message := redactToken(run.token, chunk.Error.Message)
			run.fail(frameErrorClass(*chunk.Error), fmt.Errorf("provider error: %s", message))
			return
		}
		if len(chunk.Choices) > 1 {
			run.fail(types.ClassPermanent, fmt.Errorf("stream chunk carries %d choices; multi-choice responses are unsupported", len(chunk.Choices)))
			return
		}
		if len(chunk.Choices) == 1 && chunk.Choices[0].Index != 0 {
			run.fail(types.ClassPermanent, fmt.Errorf("stream chunk carries choice index %d; only index 0 is supported", chunk.Choices[0].Index))
			return
		}
		if chunk.Model != "" {
			run.served = chunk.Model
		}
		finish := ""
		for _, choice := range chunk.Choices {
			if choice.FinishReason != nil {
				finish = *choice.FinishReason
			}
		}
		run.reportUsage(chunk.Usage)
		if !run.consume(chunk) {
			return
		}
		if finish != "" && !run.stage(finish) {
			return
		}
	}
	run.commit(false)
}

// forcedSchema reports whether the request forces a structured response.
// The condition is the one the request assembler uses to map the response
// schema: a forced response carries its payload as text and never
// completes a wire tool call.
func (p *Provider) forcedSchema(req types.ModelRequest) bool {
	return len(req.Options.ResponseSchema) > 0 && p.profile.Caps.Constrained
}

// consume streams the content, the reasoning and the tool-call previews of
// one chunk. It reports false when the consumer refused the chunk.
func (r *streamRun) consume(chunk wireChunk) bool {
	for _, choice := range chunk.Choices {
		if choice.Delta.Refusal != "" {
			r.refused = true
			r.streamed.add(choice.Delta.Refusal)
		}
		if choice.Delta.Content != "" {
			if r.canceled() {
				return r.reportCancel()
			}
			r.streamed.add(choice.Delta.Content)
			if !r.yield(types.ModelChunk{Kind: types.DeltaText, Delta: choice.Delta.Content}, nil) {
				return false
			}
		}
		reasoning := ""
		if choice.Delta.ReasoningContent != nil {
			reasoning = *choice.Delta.ReasoningContent
		} else if choice.Delta.Reasoning != nil {
			reasoning = *choice.Delta.Reasoning
		}
		if reasoning != "" {
			if r.canceled() {
				return r.reportCancel()
			}
			r.streamed.add(reasoning)
			if !r.yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: reasoning}, nil) {
				return false
			}
		}
		for _, delta := range choice.Delta.ToolCalls {
			if !r.preview(delta) {
				return false
			}
		}
	}
	return true
}

// preview streams one argument fragment with the identity of its call. The
// arguments stay empty: a preview carries the identity, never an argument
// set that could reach tool execution. A forced response previews
// nothing: its payload surfaces as text. The cap stops a hostile endpoint
// from growing the heap before core can refuse the set.
func (r *streamRun) preview(delta wireToolCallDelta) bool {
	if r.canceled() {
		return r.reportCancel()
	}
	if _, ok := r.pending[delta.Index]; !ok && len(r.pending) >= maxStagedToolCalls {
		r.fail(types.ClassPermanent, fmt.Errorf("staged tool calls above the count cap %d", maxStagedToolCalls))
		return false
	}
	acc := r.call(delta.Index)
	if delta.ID != "" {
		if acc.id != "" && acc.id != delta.ID {
			r.fail(types.ClassPermanent, fmt.Errorf("tool call index %d changed id from %q to %q", delta.Index, acc.id, delta.ID))
			return false
		}
		acc.id = delta.ID
	}
	if delta.Function.Name != "" {
		acc.name += delta.Function.Name
	}
	fragment := delta.Function.Arguments
	if fragment == "" {
		return true
	}
	if acc.bytes+len(fragment) > types.MaxToolArgsBytes {
		r.fail(types.ClassPermanent, fmt.Errorf("tool call %q carries arguments above the byte cap", acc.id))
		return false
	}
	if r.stagedBytes+len(fragment) > types.MaxToolArgsBytes {
		r.fail(types.ClassPermanent, fmt.Errorf("staged tool arguments above the aggregate byte cap %d", types.MaxToolArgsBytes))
		return false
	}
	acc.bytes += len(fragment)
	r.stagedBytes += len(fragment)
	acc.fragments = append(acc.fragments, fragment)
	if r.forced {
		return true
	}
	return r.yield(types.ModelChunk{
		Kind:    types.DeltaToolArgs,
		Delta:   fragment,
		ToolUse: &types.ToolUse{ID: acc.id, Name: acc.name},
	}, nil)
}

// call returns the accumulator of one tool-call index. The identity the
// provider sent stays with the index, so a fragment without an identity
// still previews under the call it belongs to.
func (r *streamRun) call(index int) *toolCall {
	acc, ok := r.pending[index]
	if !ok {
		acc = &toolCall{}
		r.pending[index] = acc
		r.order = append(r.order, index)
	}
	return acc
}

// completeBatch validates every pending call before any of them is emitted:
// a batch that carries an invalid argument set is refused whole, so no
// sibling of a broken call ever reaches tool execution. A forced response
// completes no call at all: its payload surfaces as text.
func (r *streamRun) completeBatch() bool {
	calls := r.pendingCalls()
	if r.forced {
		for i := range calls {
			if r.canceled() {
				return r.reportCancel()
			}
			r.streamed.add(string(calls[i].Args))
			if !r.yield(types.ModelChunk{Kind: types.DeltaText, Delta: string(calls[i].Args)}, nil) {
				return false
			}
		}
		r.clear()
		return true
	}
	for _, call := range calls {
		if call.ID == "" || call.Name == "" {
			r.fail(types.ClassPermanent, fmt.Errorf("tool call %q completed with an empty id or name", call.ID))
			return false
		}
		if !json.Valid(call.Args) {
			r.fail(types.ClassPermanent, fmt.Errorf("tool call %q carries invalid arguments %q", call.ID, string(call.Args)))
			return false
		}
	}
	for i := range calls {
		if r.canceled() {
			return r.reportCancel()
		}
		r.completed = append(r.completed, calls[i])
		if !r.yield(types.ModelChunk{ToolUse: &calls[i]}, nil) {
			return false
		}
	}
	r.clear()
	return true
}

// pendingCalls returns the accumulated calls in provider order.
func (r *streamRun) pendingCalls() []types.ToolUse {
	calls := make([]types.ToolUse, 0, len(r.order))
	for _, index := range r.order {
		acc := r.pending[index]
		calls = append(calls, types.ToolUse{
			ID:   acc.id,
			Name: acc.name,
			Args: json.RawMessage(acc.args()),
		})
	}
	return calls
}

// abandon drops every pending call: an argument set the provider never
// finished never reaches tool execution.
func (r *streamRun) abandon() {
	r.clear()
}

// clear drops the pending calls: they are completed or abandoned, never
// pending any more.
func (r *streamRun) clear() {
	clear(r.pending)
	r.order = nil
	r.stagedBytes = 0
}

// end closes the stream: it completes or abandons the pending calls and
// reports the terminal reason and the usage exactly once. It reports false
// when the stream must stop: the consumer refused the terminal chunk or the
// terminal was a failure. A staged refusal abandons the pending calls and
// wins over whatever finish reason follows it.
func (r *streamRun) end(raw string) bool {
	if r.refused {
		r.abandon()
		return r.terminal(types.FinishRefusal)
	}
	switch raw {
	case "tool_calls":
		if !r.completeBatch() {
			return false
		}
		return r.terminal(types.FinishToolUse)
	case "length":
		r.abandon()
		return r.terminal(types.FinishMaxTokens)
	case "content_filter":
		r.abandon()
		return r.terminal(types.FinishRefusal)
	case "stop":
		if len(r.pending) > 0 {
			r.abandon()
			return r.terminal(types.FinishMaxTokens)
		}
		return r.terminal(types.FinishStop)
	case "":
		finish := types.FinishReason("")
		if len(r.pending) > 0 {
			r.abandon()
			finish = types.FinishMaxTokens
		}
		return r.terminal(finish)
	}
	return false
}

// terminal yields the last chunk of the stream: the finish reason and the
// usage, with the estimate filling an absent provider report at every
// terminal. Both usage paths resolve the model version once here: the
// served model when the stream named one, otherwise the configured version.
func (r *streamRun) terminal(finish types.FinishReason) bool {
	if r.canceled() {
		return r.reportCancel()
	}
	version := r.served
	if version == "" {
		version = r.provider.profile.Version
	}
	use := r.provider.usageFrom(r.wire, r.keyID, version)
	if use == nil {
		use = r.provider.estimatedUsage(r.req, r.keyID, version, r.streamed)
	}
	if use != nil {
		reclassifyMark(use, r.req)
		gohan.CountProviderCalls(r.req.Tools, r.completed, use)
	}
	return r.yield(types.ModelChunk{Finish: finish, Usage: use}, nil)
}

// fail reports one terminal model error. The stream ends with it: the
// usage the provider reported before the failure rides on the error
// chunk so the measured spend still reaches a meter, and no completion
// follows.
func (r *streamRun) fail(class types.ErrorClass, err error) {
	r.yield(types.ModelChunk{Usage: r.reportedUsage()}, &types.ModelError{
		Class:    class,
		Provider: r.provider.profile.Name,
		Err:      err,
	})
}

// reportedUsage resolves the usage the provider reported before the
// failure, normalized like a terminal report. A stream that received no
// report returns nil: a failure invents no estimate.
func (r *streamRun) reportedUsage() *types.Usage {
	if r.wire == nil {
		return nil
	}
	version := r.served
	if version == "" {
		version = r.provider.profile.Version
	}
	use := r.provider.usageFrom(r.wire, r.keyID, version)
	if use != nil {
		reclassifyMark(use, r.req)
		gohan.CountProviderCalls(r.req.Tools, r.completed, use)
	}
	return use
}

// usageFrom fills the usage the provider reported. InputTokens excludes the
// cached input and cache-write detail the provider counts inside its prompt
// total; the request mark reclassifies the same share when the provider
// reports no detail, so no token is priced twice. A provider that reports no
// usage leaves the report to the estimate rule: a zero report never
// reaches the accounting.
func (p *Provider) usageFrom(wire *wireUsage, keyID, version string) *types.Usage {
	if !wire.reported() {
		return nil
	}
	use := &types.Usage{
		InputTokens:  wire.PromptTokens,
		OutputTokens: wire.CompletionTokens,
		KeyID:        keyID,
		ModelVersion: version,
	}
	if wire.PromptTokensDetails != nil {
		use.CachedInputTokens = wire.PromptTokensDetails.CachedTokens
	}
	switch p.profile.Caps.Cache {
	case types.CacheExplicit:
		use.CacheWriteTokens = wire.CacheWriteTokens
	case types.CacheAuto:
		if wire.PromptTokensDetails != nil {
			use.CachedInputTokens = wire.PromptTokensDetails.CachedTokens
		}
	default:
	}
	use.InputTokens = max(use.InputTokens-use.CachedInputTokens-use.CacheWriteTokens, 0)
	return use
}

// reclassifyMark moves the prefix an inclusive prompt total still counts
// into its cache category: a hit reports it as CachedInputTokens, a
// repopulating miss as CacheWriteTokens. A total that already carries a
// cache category is authoritative and stays alone. The move never exceeds
// the reported input, so a mark wider than the total cannot invent spend.
func reclassifyMark(use *types.Usage, req types.ModelRequest) {
	if use.CachedInputTokens > 0 || use.CacheWriteTokens > 0 {
		return
	}
	o, ok := chains.OutcomeOf(req)
	if !ok || o.Tokens <= 0 {
		return
	}
	moved := min(use.InputTokens, o.Tokens)
	use.InputTokens -= moved
	if o.Hit {
		use.CachedInputTokens = moved
		return
	}
	use.CacheWriteTokens = moved
}

func (p *Provider) estimatedUsage(req types.ModelRequest, keyID, version string, streamed textTally) *types.Usage {
	return &types.Usage{
		InputTokens: tokens.Heuristic.Estimate(req, p.profile.Caps),
		OutputTokens: tokens.Heuristic.Estimate(types.ModelRequest{
			Messages: []types.Message{{Blocks: []types.Block{types.Text{}}}},
		}, p.profile.Caps) + streamed.tokens(),
		KeyID:        keyID,
		ModelVersion: version,
		Estimated:    true,
	}
}
