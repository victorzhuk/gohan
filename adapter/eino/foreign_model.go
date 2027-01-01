package eino

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"strings"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/tokens"
)

// The foreign-model bridge presents an eino chat model as a gohan
// types.Model so the governed chain composes it exactly as it composes a
// native model. The wrapped model is constructed and credentialed by the
// caller before the bridge exists, so the bridge never consults
// ProviderKeySource and reports an empty Usage.KeyID; governance applies
// through the standard model chain above the bridge.
//
// Requests convert at the *schema.Message boundary through foreignMessages:
// Text, ToolUse and ToolResult blocks and the system, user and assistant
// roles map in source order, so a result-only turn carries no synthesized
// empty role turn and results keep the position they hold between the
// turn's text and tool calls; anything else refuses at call time with
// ClassPermanent and names the part, so a block can never disappear
// silently. Nested ToolResult content carries Text only, and a streamed
// tool call's cumulative arguments honor the types.MaxToolArgsBytes cap
// before buffering. A caller cancellation observed at the read boundary
// wins over the delivered chunk, the EOF classification and the terminal
// batch: the reader is released first and the context cause is the last
// yield. Honoring cancellation is the bridge's obligation, because eino's
// reader Close cannot interrupt a Recv that is already parked: the caller
// context drives the wrapped Stream call, the loop re-reads it at the top
// of every turn, and the first return from Recv is checked before the
// delivered chunk, the EOF classification and the failure mapping alike,
// so a cancellation arriving after the loop-top check but before Recv
// returns still closes the reader and ends the stream with the cause.
// Governed
// sampling fields map onto the eino option set where it carries them
// (max tokens, temperature, tool choice); a governed field with no eino
// counterpart refuses. Every call binds exactly its request's tools through
// the eino WithTools option; an empty set binds no tools, and the wrapped
// model's preconfigured bindings are neither consulted nor mutated. Each
// spec's JSON schema becomes the bound tool's parameter definition, and a
// schema that does not parse refuses the call before any provider contact.
//
// Streaming folds eino message chunks in provider order. Eino identifies
// streamed tool calls by index and keeps index-less chunks standalone, so
// indexed fragments fold strictly per index while an index-less fragment
// opens its own unit or continues the last one; each ToolUse block is
// emitted complete, never partial, and no argument or name crosses between
// units. A unit's id and name are atomic: the first non-empty value wins
// and a differing one refuses the whole response. Usage fills on exactly
// one chunk, the final one; when the eino model reports none, the
// deterministic estimator fills it with Estimated true. An all-zero report
// counts as absent, so zero usage is never reported.
//
// Errors surface as one terminal yield. An upstream deadline under a live
// caller context maps to ClassTransient, the caller's own cancellation or
// deadline propagates unchanged, and every other failure maps to
// ClassPermanent, because an eino chat model returns plain errors with no
// status surface. The mapping applies identically to Stream-open and Recv
// failures; adapter-specific wrappers can refine it without a spec change.
// A *schema.SourceEOF notification is not a failure: when the wrapped
// stream is a MergeNamedStreamReaders merge, each finished source is
// reported once before the merged io.EOF, and the loop skips the notice
// after the cancellation check and before the failure mapping, so the
// remaining sources keep feeding the fold.
//
// Construction is NewForeignModel:
//
//	func NewForeignModel(cm model.ToolCallingChatModel, profile types.ModelProfile) (types.Model, error)
//
// Construction accepts only PlatformKey. TenantKey and TenantOrPlatformKey
// return a nil model and an error before any model call or key lookup,
// because both modes require per-call credential selection the fixed
// credential cannot serve. A profile declaring Caps.Constrained fails
// construction too: the bridge maps no response schema, and a profile
// promising the capability would let a constrained request pass unforced.
func NewForeignModel(cm model.ToolCallingChatModel, profile types.ModelProfile) (types.Model, error) {
	if cm == nil {
		return nil, errors.New("new eino foreign model: nil chat model")
	}
	if profile.Keys != types.PlatformKey {
		return nil, errors.New("new eino foreign model: the wrapped model owns its credential, only PlatformKey applies")
	}
	if profile.Caps.Constrained {
		return nil, errors.New("new eino foreign model: the bridge maps no response schema, Caps.Constrained does not apply")
	}
	return &foreignModel{cm: cm, profile: profile}, nil
}

type foreignModel struct {
	cm      model.ToolCallingChatModel
	profile types.ModelProfile
}

func (f *foreignModel) Profile() types.ModelProfile { return f.profile }

func (f *foreignModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if err := f.check(ctx, req); err != nil {
			yield(types.ModelChunk{}, err)
			return
		}
		msgs := foreignMessages(withForeignSystem(req))
		streamCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		reader, err := f.cm.Stream(streamCtx, msgs, foreignOptions(req)...)
		if err != nil {
			yield(types.ModelChunk{}, classifyForeignErr(f.profile.Name, ctx, err))
			return
		}
		fold := newForeignFold(f.profile, req)
		// The reader closes exactly once on every exit: the caller's break
		// or cancellation, a Recv failure and the clean EOF each release it
		// before the iterator returns.
		for {
			if ctx.Err() != nil {
				reader.Close()
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			chunk, err := reader.Recv()
			// The cancellation observed after Recv wins over the delivered
			// chunk and over the EOF classification alike.
			if ctx.Err() != nil {
				reader.Close()
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			if err != nil {
				if _, fromSource := schema.GetSourceName(err); fromSource {
					// MergeNamedStreamReaders reports each finished
					// source once before the merged EOF; the notice is
					// stream control, so the remaining sources keep
					// feeding the fold.
					continue
				}
				reader.Close()
				if errors.Is(err, io.EOF) {
					if !fold.complete(ctx, yield) {
						yield(types.ModelChunk{}, context.Cause(ctx))
					}
					return
				}
				yield(types.ModelChunk{}, classifyForeignErr(f.profile.Name, ctx, err))
				return
			}
			if !fold.consume(ctx, chunk, yield) {
				cancel()
				reader.Close()
				return
			}
		}
	}
}

// check refuses the undeclared request surface before any chunk is yielded
// and any provider call is made. Extra keys are read in sorted order so the
// named key is deterministic.
func (f *foreignModel) check(ctx context.Context, req types.ModelRequest) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if len(req.Options.ResponseSchema) > 0 {
		return f.permanent(errors.New("response schema: the bridge maps no constrained output"))
	}
	if req.Options.ToolChoice != "" {
		if _, ok := foreignToolChoice(req.Options.ToolChoice); !ok {
			return f.permanent(errors.New("tool choice " + string(req.Options.ToolChoice) + ": outside the declared surface"))
		}
	}
	if req.Options.Priority != 0 {
		return f.permanent(errors.New("priority: the eino option set has no governed counterpart"))
	}
	if req.Options.AffinityKey != "" {
		return f.permanent(errors.New("affinity key: the eino option set has no governed counterpart"))
	}
	keys := make([]string, 0, len(req.Options.Extra))
	for k := range req.Options.Extra {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		return f.permanent(errors.New("extra key " + k + ": the eino option set has no pass-through channel"))
	}
	for _, s := range req.Tools {
		if _, err := foreignParamsOneOf(s); err != nil {
			return f.permanent(err)
		}
	}
	for _, b := range req.System {
		if err := checkForeignBlock(b); err != nil {
			return f.permanent(err)
		}
	}
	for _, m := range req.Messages {
		switch m.Role {
		case types.RoleSystem, types.RoleUser, types.RoleAssistant:
		default:
			return f.permanent(errors.New("role " + string(m.Role) + ": the bridge maps system, user and assistant only"))
		}
		for _, b := range m.Blocks {
			if err := checkForeignBlock(b); err != nil {
				return f.permanent(err)
			}
		}
	}
	return nil
}

func checkForeignBlock(b types.Block) error {
	switch v := b.(type) {
	case types.Text, types.ToolUse:
		return nil
	case types.ToolResult:
		for _, c := range v.Content {
			if _, ok := c.(types.Text); !ok {
				return fmt.Errorf("tool result content block kind %T: outside the declared surface", c)
			}
		}
		return nil
	default:
		return fmt.Errorf("block kind %T: outside the declared surface", b)
	}
}

func (f *foreignModel) permanent(err error) error {
	return &types.ModelError{Class: types.ClassPermanent, Provider: f.profile.Name, Err: err}
}

// classifyForeignErr maps one upstream failure onto the terminal yield. The
// caller's own end propagates as the context cause without retry; an
// upstream deadline under a live caller context retries as ClassTransient;
// anything else is ClassPermanent.
func classifyForeignErr(provider string, ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &types.ModelError{Class: types.ClassTransient, Provider: provider, Err: err}
	}
	return &types.ModelError{Class: types.ClassPermanent, Provider: provider, Err: err}
}

// withForeignSystem carries the request's system blocks as the leading
// system message, so system input crosses the same schema-message mapping
// the history does.
func withForeignSystem(req types.ModelRequest) []types.Message {
	if len(req.System) == 0 {
		return req.Messages
	}
	msgs := make([]types.Message, 0, len(req.Messages)+1)
	msgs = append(msgs, types.Message{Role: types.RoleSystem, Blocks: req.System})
	return append(msgs, req.Messages...)
}

// foreignMessages converts the history at the schema.Message boundary in
// block order: text and tool calls accumulate on the role turn preceding
// the results positioned after them, a result-only turn emits its tool
// messages without a synthesized empty role turn, and content after a
// result opens the next role turn, so every result stays adjacent to the
// call it answers. A turn without blocks keeps its bare role message, so
// empty turns stay alive.
func foreignMessages(in []types.Message) []*schema.Message {
	out := make([]*schema.Message, 0, len(in))
	for _, m := range in {
		var role schema.RoleType
		switch m.Role {
		case types.RoleUser:
			role = schema.User
		case types.RoleSystem:
			role = schema.System
		default:
			role = schema.Assistant
		}
		if len(m.Blocks) == 0 {
			out = append(out, &schema.Message{Role: role})
			continue
		}
		var cur *schema.Message
		for _, b := range m.Blocks {
			switch v := b.(type) {
			case types.Text:
				if cur == nil {
					cur = &schema.Message{Role: role}
				}
				cur.Content += v.Text
			case types.ToolUse:
				if cur == nil {
					cur = &schema.Message{Role: role}
				}
				cur.ToolCalls = append(cur.ToolCalls, schema.ToolCall{
					ID: v.ID,
					Function: schema.FunctionCall{
						Name:      v.Name,
						Arguments: string(v.Args),
					},
				})
			case types.ToolResult:
				if cur != nil {
					out = append(out, cur)
					cur = nil
				}
				out = append(out, &schema.Message{
					Role:       schema.Tool,
					Content:    textOf(v.Content),
					ToolCallID: v.ID,
				})
			}
		}
		if cur != nil {
			out = append(out, cur)
		}
	}
	return out
}

// foreignOptions binds exactly the request's tools per call: WithTools with
// a nil set normalizes to an empty binding, so an empty request binds no
// tools and the wrapped model's preconfigured bindings are never consulted.
func foreignOptions(req types.ModelRequest) []model.Option {
	opts := []model.Option{model.WithTools(toSchemaTools(req.Tools))}
	if req.Options.MaxTokens > 0 {
		opts = append(opts, model.WithMaxTokens(req.Options.MaxTokens))
	}
	if req.Options.Temperature != nil {
		opts = append(opts, model.WithTemperature(float32(*req.Options.Temperature)))
	}
	if tc, ok := foreignToolChoice(req.Options.ToolChoice); ok {
		opts = append(opts, model.WithToolChoice(tc))
	}
	return opts
}

// foreignToolChoice maps the governed choice onto the eino enum. The ok flag
// is false for the empty choice and any value outside the declared surface;
// check refuses those before options are built.
func foreignToolChoice(c types.ToolChoice) (schema.ToolChoice, bool) {
	switch c {
	case types.ToolChoiceAuto:
		return schema.ToolChoiceAllowed, true
	case types.ToolChoiceNone:
		return schema.ToolChoiceForbidden, true
	case types.ToolChoiceAny:
		return schema.ToolChoiceForced, true
	default:
		return "", false
	}
}

func toSchemaTools(specs []types.ToolSpec) []*schema.ToolInfo {
	out := make([]*schema.ToolInfo, 0, len(specs))
	for _, s := range specs {
		info := &schema.ToolInfo{Name: s.Name, Desc: s.Description}
		js, err := foreignParamsOneOf(s)
		// check refused invalid schemas, so the parse cannot fail here.
		if err == nil && js != nil {
			info.ParamsOneOf = schema.NewParamsOneOfByJSONSchema(js)
		}
		out = append(out, info)
	}
	return out
}

// foreignParamsOneOf parses the spec's JSON schema; an empty schema keeps
// the nil ParamsOneOf that signals a no-argument tool.
func foreignParamsOneOf(s types.ToolSpec) (*jsonschema.Schema, error) {
	if len(s.Schema) == 0 {
		return nil, nil
	}
	var js jsonschema.Schema
	if err := json.Unmarshal(s.Schema, &js); err != nil {
		return nil, fmt.Errorf("tool %s: schema: %w", s.Name, err)
	}
	return &js, nil
}

// foreignFold accumulates one streamed response: the text tally, the tool
// calls folding into first-appearance units and the metadata the terminal
// chunk reports.
type foreignFold struct {
	profile types.ModelProfile
	req     types.ModelRequest

	units     []*foreignCallAcc
	indexed   map[int]*foreignCallAcc
	lastNil   *foreignCallAcc
	text      string
	argsTotal int
	usage     *schema.TokenUsage
	finish    string
}

type foreignCallAcc struct {
	id        string
	name      string
	args      string
	previewed bool
}

// maxForeignTextRetained bounds the streamed text copy kept for the usage
// estimate, and maxForeignToolArgsTotal bounds staged arguments across all
// calls of one response.
const (
	maxForeignTextRetained  = types.MaxToolArgsBytes
	maxForeignToolArgsTotal = types.MaxToolArgsBytes
)

func newForeignFold(profile types.ModelProfile, req types.ModelRequest) *foreignFold {
	return &foreignFold{profile: profile, req: req, indexed: map[int]*foreignCallAcc{}}
}

func (f *foreignFold) consume(ctx context.Context, chunk *schema.Message, yield func(types.ModelChunk, error) bool) bool {
	if chunk.Content != "" {
		if len(f.text) < maxForeignTextRetained {
			room := maxForeignTextRetained - len(f.text)
			if len(chunk.Content) <= room {
				f.text += chunk.Content
			} else {
				f.text += chunk.Content[:room]
			}
		}
		if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: chunk.Content}, nil) {
			return false
		}
		// The consumer may cancel while accepting the text yield, so the
		// cause wins before this chunk's fragments fold.
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return false
		}
	}
	for _, tc := range chunk.ToolCalls {
		if !f.foldCall(tc, yield) {
			return false
		}
	}
	if meta := chunk.ResponseMeta; meta != nil {
		if u := meta.Usage; u != nil {
			if u.PromptTokens < 0 || u.CompletionTokens < 0 || u.PromptTokenDetails.CachedTokens < 0 {
				f.fail(yield, errors.New("negative token usage in model response"))
				return false
			}
			if u.PromptTokens != 0 || u.CompletionTokens != 0 {
				f.usage = u
			}
		}
		if meta.FinishReason != "" {
			f.finish = meta.FinishReason
		}
	}
	return true
}

func (f *foreignFold) foldCall(tc schema.ToolCall, yield func(types.ModelChunk, error) bool) bool {
	var acc *foreignCallAcc
	switch {
	case tc.Index != nil:
		acc = f.indexed[*tc.Index]
		if acc == nil {
			acc = f.open()
			f.indexed[*tc.Index] = acc
		}
	case tc.ID != "":
		// Eino keeps nil-index chunks standalone: the repeated id continues
		// the last unit, a fresh or differing one opens the next.
		if f.lastNil != nil && f.lastNil.id == tc.ID {
			acc = f.lastNil
		} else {
			acc = f.open()
			f.lastNil = acc
		}
	default:
		// An index-less fragment without an id is the streaming continuation
		// of the last standalone unit; ahead of any unit it stays id-less
		// and refuses at completion like eino's empty-id call.
		if f.lastNil == nil {
			acc = f.open()
			f.lastNil = acc
		} else {
			acc = f.lastNil
		}
	}
	if tc.ID != "" {
		if acc.id != "" && acc.id != tc.ID {
			f.fail(yield, errors.New("tool call index changed id from "+acc.id+" to "+tc.ID))
			return false
		}
		acc.id = tc.ID
	}
	if tc.Function.Name != "" {
		if acc.name != "" && acc.name != tc.Function.Name {
			f.fail(yield, errors.New("tool call changed name from "+acc.name+" to "+tc.Function.Name))
			return false
		}
		acc.name = tc.Function.Name
	}
	if len(acc.args)+len(tc.Function.Arguments) > types.MaxToolArgsBytes {
		f.fail(yield, fmt.Errorf("tool call %q carries arguments above the byte cap", acc.id))
		return false
	}
	if f.argsTotal+len(tc.Function.Arguments) > maxForeignToolArgsTotal {
		f.fail(yield, fmt.Errorf("tool call %q carries arguments above the aggregate byte cap", acc.id))
		return false
	}
	acc.args += tc.Function.Arguments
	f.argsTotal += len(tc.Function.Arguments)
	if acc.id != "" && acc.name != "" && (!acc.previewed || tc.Function.Arguments != "") {
		acc.previewed = true
		preview := types.ToolUse{ID: acc.id, Name: acc.name}
		if !yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &preview, Delta: tc.Function.Arguments}, nil) {
			return false
		}
	}
	return true
}

func (f *foreignFold) open() *foreignCallAcc {
	acc := &foreignCallAcc{}
	f.units = append(f.units, acc)
	return acc
}

// complete folds every accumulated unit into complete ToolUse blocks in
// first-appearance order and yields the terminal chunk with the finish
// reason and the usage. A unit that carries no identity or a broken
// argument set refuses whole: no sibling of it is emitted. A unit that
// streamed no arguments at all is the parameterless call and emits {}.
// Cancellation observed between the yields or before the final usage
// yields nothing further and reports false, so Generate closes the reader
// and propagates the context cause; every other outcome reports true.
func (f *foreignFold) complete(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
	if len(f.units) > 0 && !foreignCallsPermitted(f.finish) {
		f.units = nil
	}
	calls := make([]types.ToolUse, 0, len(f.units))
	for _, acc := range f.units {
		if acc.id == "" || acc.name == "" {
			f.fail(yield, errors.New("tool call completed with an empty id or name"))
			return true
		}
		args := acc.args
		if args == "" {
			args = "{}"
		} else if !json.Valid([]byte(args)) {
			f.fail(yield, errors.New("tool call "+acc.id+" carries invalid arguments"))
			return true
		}
		calls = append(calls, types.ToolUse{ID: acc.id, Name: acc.name, Args: json.RawMessage(args)})
	}
	for i := range calls {
		if ctx.Err() != nil {
			return false
		}
		if !yield(types.ModelChunk{ToolUse: &calls[i]}, nil) {
			return true
		}
	}
	if ctx.Err() != nil {
		return false
	}
	yield(types.ModelChunk{Finish: foreignFinish(f.finish), Usage: f.reportedUsage()}, nil)
	return true
}

func (f *foreignFold) fail(yield func(types.ModelChunk, error) bool, err error) {
	yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassPermanent, Provider: f.profile.Name, Err: err})
}

// reportedUsage maps the eino report the stream carried; an absent or
// all-zero report resolves to the deterministic estimate, so zero usage is
// never reported and KeyID stays empty.
func (f *foreignFold) reportedUsage() *types.Usage {
	if u := f.usage; u != nil {
		return &types.Usage{
			InputTokens:       max(u.PromptTokens-u.PromptTokenDetails.CachedTokens, 0),
			CachedInputTokens: u.PromptTokenDetails.CachedTokens,
			OutputTokens:      u.CompletionTokens,
			ModelVersion:      f.profile.Version,
		}
	}
	return &types.Usage{
		InputTokens: tokens.Heuristic.Estimate(f.req, f.profile.Caps),
		OutputTokens: tokens.Heuristic.Estimate(types.ModelRequest{
			Messages: []types.Message{{Blocks: []types.Block{types.Text{Text: f.streamed()}}}},
		}, f.profile.Caps),
		ModelVersion: f.profile.Version,
		Estimated:    true,
	}
}

func (f *foreignFold) streamed() string {
	var b strings.Builder
	b.Grow(len(f.text) + f.argsTotal)
	b.WriteString(f.text)
	for _, acc := range f.units {
		b.WriteString(acc.args)
	}
	return b.String()
}

func foreignCallsPermitted(reason string) bool {
	switch reason {
	case "", "stop", "tool_calls":
		return true
	default:
		return false
	}
}

func foreignFinish(raw string) types.FinishReason {
	switch raw {
	case "stop":
		return types.FinishStop
	case "length":
		return types.FinishMaxTokens
	case "tool_calls":
		return types.FinishToolUse
	case "content_filter":
		return types.FinishRefusal
	default:
		return ""
	}
}
