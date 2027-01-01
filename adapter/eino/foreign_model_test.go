package eino

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/retry"
)

// foreignProfile is the platform-keyed profile every foreign-model bridge
// scenario runs; the wrapped fake owns the credential.
var foreignProfile = types.ModelProfile{
	Name:        "foreign-eino",
	Version:     "v9",
	Pricing:     types.Pricing{Input: 0.25, Output: 0.5},
	MaxInFlight: 4,
}

func profileWithKeys(mode types.KeyMode) types.ModelProfile {
	p := foreignProfile
	p.Keys = mode
	return p
}

func profileWithCaps(caps types.Caps) types.ModelProfile {
	p := foreignProfile
	p.Caps = caps
	return p
}

// fakeForeignModel is the scripted eino chat model: every call records its
// schema messages and the resolved eino options, and the call's script
// decides what the stream returns.
type fakeForeignModel struct {
	mu            sync.Mutex
	scripts       []foreignScript
	calls         []foreignStreamCall
	writers       []*schema.StreamWriter[*schema.Message]
	withToolsUsed bool
}

type foreignScript struct {
	chunks  []*schema.Message
	openErr error
	recvErr error
	// witness closes on a refused pipe send: the refusal proves the reader
	// released the stream before the script ended; a script without one is
	// array-backed and closes freely.
	witness chan struct{}
	// onEOF fires inside Recv at the stream's EOF, before the io.EOF
	// surfaces to the bridge, so a test can cancel exactly between the
	// loop-top check and the EOF return; the script serves its chunks
	// through a pipe the producer closes after the last chunk.
	onEOF func() (any, error)
	// merge serves prebuilt named sources through MergeNamedStreamReaders,
	// whose one SourceEOF per finished source precedes the merged EOF.
	merge map[string]*schema.StreamReader[*schema.Message]
	// coop drives a producer on the context the bridge passed to Stream:
	// once its second send is held inside the bridge's pending read, the
	// producer cancels that context, closes the writer and releases the
	// read, so the cause wins over the held chunk.
	coop func(ctx context.Context, popped chan struct{}, released chan struct{}, sw *schema.StreamWriter[*schema.Message])
}

type foreignOpts struct {
	tools       []*schema.ToolInfo
	maxTokens   *int
	temperature *float32
	toolChoice  *schema.ToolChoice
}

type foreignStreamCall struct {
	msgs []*schema.Message
	opts foreignOpts
}

func newFakeForeignModel(scripts ...foreignScript) *fakeForeignModel {
	return &fakeForeignModel{scripts: scripts}
}

func (f *fakeForeignModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("fake eino model: Generate is not on the bridge boundary")
}

func (f *fakeForeignModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withToolsUsed = true
	return f, nil
}

func (f *fakeForeignModel) Stream(ctx context.Context, msgs []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	o := model.GetCommonOptions(&model.Options{}, opts...)
	call := foreignStreamCall{msgs: msgs, opts: foreignOpts{tools: o.Tools, maxTokens: o.MaxTokens, temperature: o.Temperature, toolChoice: o.ToolChoice}}
	f.mu.Lock()
	idx := len(f.calls)
	f.calls = append(f.calls, call)
	var script foreignScript
	if idx < len(f.scripts) {
		script = f.scripts[idx]
	}
	f.mu.Unlock()
	if script.openErr != nil {
		return nil, script.openErr
	}
	if script.merge != nil {
		return schema.MergeNamedStreamReaders(script.merge), nil
	}
	if script.onEOF != nil {
		sr, sw := schema.Pipe[*schema.Message](0)
		f.mu.Lock()
		f.writers = append(f.writers, sw)
		f.mu.Unlock()
		go func() {
			for _, c := range script.chunks {
				if sw.Send(c, nil) {
					return
				}
			}
			sw.Close()
		}()
		return schema.StreamReaderWithConvert(sr,
			func(m *schema.Message) (*schema.Message, error) { return m, nil },
			schema.WithOnEOF(script.onEOF)), nil
	}
	if script.coop != nil {
		sr, sw := schema.Pipe[*schema.Message](0)
		f.mu.Lock()
		f.writers = append(f.writers, sw)
		f.mu.Unlock()
		popped := make(chan struct{})
		released := make(chan struct{})
		go script.coop(ctx, popped, released, sw)
		reads := 0
		return schema.StreamReaderWithConvert(sr,
			func(m *schema.Message) (*schema.Message, error) {
				reads++
				if reads == 2 {
					// The second read holds the item inside Recv, so
					// the producer's cancel lands in the pending window
					// before this return reaches the bridge.
					close(popped)
					<-released
				}
				return m, nil
			}), nil
	}
	if script.witness == nil && script.recvErr == nil {
		return schema.StreamReaderFromArray(script.chunks), nil
	}
	sr, sw := schema.Pipe[*schema.Message](0)
	f.mu.Lock()
	f.writers = append(f.writers, sw)
	f.mu.Unlock()
	go func() {
		for _, c := range script.chunks {
			if sw.Send(c, nil) {
				if script.witness != nil {
					close(script.witness)
				}
				return
			}
		}
		if script.recvErr != nil {
			sw.Send(nil, script.recvErr)
			// The probe send is refused exactly when the reader closed on
			// the Recv-error exit, so the witness proves that close too.
			if sw.Send(&schema.Message{}, nil) && script.witness != nil {
				close(script.witness)
			}
			return
		}
		sw.Close()
	}()
	return sr, nil
}

func (f *fakeForeignModel) streamCalls() []foreignStreamCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]foreignStreamCall(nil), f.calls...)
}

// eofWriterSawClose probes the last pipe-backed stream after its call
// returned: eino shows the reader's Close to the writer side only as a
// refused send, so the probe runs once the bridge is done with the stream.
func (f *fakeForeignModel) eofWriterSawClose() bool {
	f.mu.Lock()
	sw := f.writers[len(f.writers)-1]
	f.mu.Unlock()
	return sw.Send(&schema.Message{}, nil)
}

// toolBindingTouched reports whether the bridge reached for the wrapped
// model's own WithTools binding; the per-call option set is the only
// binding channel the bridge may use.
func (f *fakeForeignModel) toolBindingTouched() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.withToolsUsed
}

func foreignText(s string) *schema.Message {
	return &schema.Message{Role: schema.Assistant, Content: s}
}

func foreignCallChunk(id string, idx int, name, args string) *schema.Message {
	i := idx
	return &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
		ID:       id,
		Index:    &i,
		Function: schema.FunctionCall{Name: name, Arguments: args},
	}}}
}

// foreignStandaloneChunk streams a nil-index tool-call fragment, the shape
// eino keeps out of the per-index fold.
func foreignStandaloneChunk(id, name, args string) *schema.Message {
	return &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
		ID:       id,
		Function: schema.FunctionCall{Name: name, Arguments: args},
	}}}
}

func foreignMetaChunk(reason string, u *schema.TokenUsage) *schema.Message {
	return &schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{FinishReason: reason, Usage: u}}
}

func drainForeign(t *testing.T, m types.Model, req types.ModelRequest) ([]types.ModelChunk, error) {
	t.Helper()
	var out []types.ModelChunk
	var err error
	for c, e := range m.Generate(context.Background(), req) {
		if e != nil {
			err = e
			break
		}
		out = append(out, c)
	}
	return out, err
}

// foreignTerminal drains a call to exhaustion and asserts exactly one
// terminal error with no success chunk after it, so the terminal yield is
// provably the last one.
func foreignTerminal(t *testing.T, m types.Model, req types.ModelRequest) ([]types.ModelChunk, error) {
	t.Helper()
	next, stop := iter.Pull2(m.Generate(context.Background(), req))
	defer stop()
	var out []types.ModelChunk
	var terminal error
	for {
		c, e, ok := next()
		if !ok {
			return out, terminal
		}
		if e != nil {
			if terminal != nil {
				t.Fatalf("second terminal error %v after %v", e, terminal)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("terminal yield carries %+v, want an empty chunk", c)
			}
			terminal = e
			continue
		}
		if terminal != nil {
			t.Fatalf("success chunk %+v after the terminal error %v", c, terminal)
		}
		out = append(out, c)
	}
}

func modelErrClass(t *testing.T, err error) types.ErrorClass {
	t.Helper()
	var me *types.ModelError
	if !errors.As(err, &me) {
		t.Fatalf("err %v, want *types.ModelError", err)
	}
	return me.Class
}

func foreignRequest() types.ModelRequest {
	return types.ModelRequest{
		Messages: []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}},
	}
}

func TestForeignModel(t *testing.T) {
	t.Run("runtime.eino-foreign-model-roundtrip", func(t *testing.T) {
		fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
			{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
				ID:       "out-1",
				Function: schema.FunctionCall{Name: "swap", Arguments: `{"a":1}`},
			}}},
			foreignMetaChunk("stop", &schema.TokenUsage{
				PromptTokens:       10,
				CompletionTokens:   5,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 4},
			}),
		}})
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		temp := 0.7
		req := types.ModelRequest{
			System: []types.Block{types.Text{Text: "sys"}},
			Tools:  []types.ToolSpec{{Name: "lookup", Description: "find"}},
			Messages: []types.Message{
				{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}},
				{Role: types.RoleAssistant, Blocks: []types.Block{
					types.Text{Text: "calling"},
					types.ToolUse{ID: "call-1", Name: "lookup", Args: json.RawMessage(`{"q":"go"}`)},
				}},
				{Role: types.RoleUser, Blocks: []types.Block{
					types.ToolResult{ID: "call-1", Content: []types.Block{types.Text{Text: "res"}}},
					types.Text{Text: "go on"},
				}},
			},
			Options: types.ModelOptions{MaxTokens: 128, Temperature: &temp},
		}
		chunks, err := drainForeign(t, m, req)
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		wantMsgs := []*schema.Message{
			{Role: schema.System, Content: "sys"},
			{Role: schema.User, Content: "hi"},
			{Role: schema.Assistant, Content: "calling", ToolCalls: []schema.ToolCall{{
				ID:       "call-1",
				Function: schema.FunctionCall{Name: "lookup", Arguments: `{"q":"go"}`},
			}}},
			{Role: schema.Tool, Content: "res", ToolCallID: "call-1"},
			{Role: schema.User, Content: "go on"},
		}
		calls := fake.streamCalls()
		if len(calls) != 1 {
			t.Fatalf("stream calls = %d, want 1", len(calls))
		}
		if !reflect.DeepEqual(calls[0].msgs, wantMsgs) {
			t.Fatalf("schema messages = %+v, want %+v", calls[0].msgs, wantMsgs)
		}
		if calls[0].opts.maxTokens == nil || *calls[0].opts.maxTokens != 128 {
			t.Fatalf("max tokens option = %v, want 128", calls[0].opts.maxTokens)
		}
		if calls[0].opts.temperature == nil || *calls[0].opts.temperature != float32(temp) {
			t.Fatalf("temperature option = %v, want %v", calls[0].opts.temperature, temp)
		}
		var complete []types.ModelChunk
		for _, c := range chunks {
			if c.Kind != types.DeltaToolArgs {
				complete = append(complete, c)
			}
		}
		if len(complete) != 2 {
			t.Fatalf("chunks = %+v, want the complete tool use and the terminal", chunks)
		}
		use := complete[0].ToolUse
		if use == nil || use.ID != "out-1" || use.Name != "swap" || string(use.Args) != `{"a":1}` {
			t.Fatalf("chunks[0].ToolUse = %+v, want the complete out-1 call", complete[0].ToolUse)
		}
		got := complete[1].Usage
		if got == nil {
			t.Fatalf("terminal chunk carries no usage")
		}
		if got.InputTokens != 6 || got.CachedInputTokens != 4 || got.OutputTokens != 5 {
			t.Fatalf("usage = %+v, want input 6, cached 4, output 5", got)
		}
		if got.KeyID != "" || got.Estimated || got.ModelVersion != "v9" {
			t.Fatalf("usage identity = %+v, want empty key id, no estimate, version v9", got)
		}
		if complete[1].Finish != types.FinishStop {
			t.Fatalf("finish = %q, want stop", complete[1].Finish)
		}

		t.Run("result-only turn", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{foreignText("ok")}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			req := types.ModelRequest{
				Messages: []types.Message{
					{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}},
					{Role: types.RoleAssistant, Blocks: []types.Block{types.ToolUse{ID: "call-1", Name: "lookup", Args: json.RawMessage(`{}`)}}},
					{Role: types.RoleUser, Blocks: []types.Block{types.ToolResult{ID: "call-1", Content: []types.Block{types.Text{Text: "res"}}}}},
					{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go on"}}},
				},
			}
			if _, err := drainForeign(t, m, req); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			wantMsgs := []*schema.Message{
				{Role: schema.User, Content: "hi"},
				{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
					ID:       "call-1",
					Function: schema.FunctionCall{Name: "lookup", Arguments: `{}`},
				}}},
				{Role: schema.Tool, Content: "res", ToolCallID: "call-1"},
				{Role: schema.User, Content: "go on"},
			}
			calls := fake.streamCalls()
			if len(calls) != 1 {
				t.Fatalf("stream calls = %d, want 1", len(calls))
			}
			if !reflect.DeepEqual(calls[0].msgs, wantMsgs) {
				t.Fatalf("schema messages = %+v, want %+v", calls[0].msgs, wantMsgs)
			}
		})

		t.Run("interleaved turn splits at results", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{foreignText("ok")}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			req := types.ModelRequest{
				Messages: []types.Message{
					{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}},
					{Role: types.RoleAssistant, Blocks: []types.Block{
						types.ToolUse{ID: "call-1", Name: "lookup", Args: json.RawMessage(`{"q":"a"}`)},
						types.ToolResult{ID: "call-1", Content: []types.Block{types.Text{Text: "first"}}},
						types.Text{Text: "noted"},
						types.ToolUse{ID: "call-2", Name: "swap", Args: json.RawMessage(`{"r":1}`)},
						types.ToolResult{ID: "call-2", Content: []types.Block{types.Text{Text: "second"}}},
						types.Text{Text: "done"},
					}},
				},
			}
			if _, err := drainForeign(t, m, req); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			wantMsgs := []*schema.Message{
				{Role: schema.User, Content: "hi"},
				{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
					ID:       "call-1",
					Function: schema.FunctionCall{Name: "lookup", Arguments: `{"q":"a"}`},
				}}},
				{Role: schema.Tool, Content: "first", ToolCallID: "call-1"},
				{Role: schema.Assistant, Content: "noted", ToolCalls: []schema.ToolCall{{
					ID:       "call-2",
					Function: schema.FunctionCall{Name: "swap", Arguments: `{"r":1}`},
				}}},
				{Role: schema.Tool, Content: "second", ToolCallID: "call-2"},
				{Role: schema.Assistant, Content: "done"},
			}
			calls := fake.streamCalls()
			if len(calls) != 1 {
				t.Fatalf("stream calls = %d, want 1", len(calls))
			}
			if !reflect.DeepEqual(calls[0].msgs, wantMsgs) {
				t.Fatalf("schema messages = %+v, want %+v", calls[0].msgs, wantMsgs)
			}
		})
	})

	t.Run("runtime.eino-foreign-model-stream", func(t *testing.T) {
		foldScript := foreignScript{chunks: []*schema.Message{
			foreignCallChunk("c1", 0, "swap", `{"a":`),
			foreignCallChunk("c2", 1, "swap", `{"b":`),
			foreignCallChunk("", 0, "", `1}`),
			foreignCallChunk("", 1, "", `1}`),
			foreignText("done"),
			foreignMetaChunk("tool_calls", nil),
		}}
		fake := newFakeForeignModel(
			foldScript,
			foreignScript{chunks: []*schema.Message{
				foreignCallChunk("a", 0, "swap", `{"a":`),
				foreignCallChunk("b", 0, "swap", `1}`),
			}},
			foreignScript{chunks: []*schema.Message{
				foreignCallChunk("", 0, "", `{"a":1}`),
				foreignMetaChunk("tool_calls", nil),
			}},
			foreignScript{chunks: []*schema.Message{
				foreignCallChunk("c", 0, "swap", `not json`),
				foreignMetaChunk("tool_calls", nil),
			}},
		)
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		chunks, err := drainForeign(t, m, foreignRequest())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		var text strings.Builder
		var uses []types.ToolUse
		usageChunks := 0
		for _, c := range chunks {
			if c.Kind == types.DeltaToolArgs {
				continue
			}
			switch {
			case c.ToolUse != nil:
				uses = append(uses, *c.ToolUse)
			case c.Usage != nil:
				usageChunks++
				if usageChunks > 1 {
					t.Fatalf("usage filled on more than one chunk: %+v", chunks)
				}
			case c.Delta != "":
				text.WriteString(c.Delta)
			}
		}
		if text.String() != "done" {
			t.Fatalf("text deltas = %q, want done", text.String())
		}
		if len(uses) != 2 {
			t.Fatalf("tool use blocks = %d, want 2: %+v", len(uses), chunks)
		}
		if uses[0].ID != "c1" || string(uses[0].Args) != `{"a":1}` {
			t.Fatalf("uses[0] = %+v, want the complete c1 call", uses[0])
		}
		if uses[1].ID != "c2" || string(uses[1].Args) != `{"b":1}` {
			t.Fatalf("uses[1] = %+v, want the complete c2 call", uses[1])
		}
		if usageChunks != 1 {
			t.Fatalf("usage chunks = %d, want exactly the final one", usageChunks)
		}
		if last := chunks[len(chunks)-1]; last.Usage == nil || last.Finish != types.FinishToolUse {
			t.Fatalf("terminal chunk = %+v, want usage and finish tool_use", last)
		}
		t.Run("indexed id change", func(t *testing.T) {
			chunks, err := foreignTerminal(t, m, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err = %v, want the permanent fold-time refusal", err)
			}
			if !strings.Contains(err.Error(), "from a to b") {
				t.Fatalf("err = %v, want the id change named", err)
			}
			for _, c := range chunks {
				if c.Kind != types.DeltaToolArgs {
					t.Fatalf("chunks = %+v, want no complete tool use before the refusal", chunks)
				}
			}
		})
		t.Run("empty id at completion", func(t *testing.T) {
			chunks, err := foreignTerminal(t, m, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err = %v, want the permanent completion refusal", err)
			}
			if !strings.Contains(err.Error(), "empty id or name") {
				t.Fatalf("err = %v, want the missing identity named", err)
			}
			if len(chunks) != 0 {
				t.Fatalf("chunks = %+v, want none before the refusal", chunks)
			}
		})
		t.Run("invalid arguments", func(t *testing.T) {
			chunks, err := foreignTerminal(t, m, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err = %v, want the permanent completion refusal", err)
			}
			if !strings.Contains(err.Error(), "invalid arguments") {
				t.Fatalf("err = %v, want the broken arguments named", err)
			}
			for _, c := range chunks {
				if c.Kind != types.DeltaToolArgs {
					t.Fatalf("chunks = %+v, want no complete tool use before the refusal", chunks)
				}
			}
		})

		t.Run("identity-only previews", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("c1", 0, "swap", `{"a":`),
				foreignCallChunk("", 0, "", `1}`),
				foreignMetaChunk("tool_calls", nil),
			}})
			previewModel, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := drainForeign(t, previewModel, foreignRequest())
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			var previews []types.ModelChunk
			var complete []types.ToolUse
			for _, c := range chunks {
				if c.Kind == types.DeltaToolArgs {
					previews = append(previews, c)
				}
				if c.ToolUse != nil && c.Kind != types.DeltaToolArgs {
					complete = append(complete, *c.ToolUse)
				}
			}
			if len(previews) != 2 {
				t.Fatalf("previews = %+v, want one per argument fragment", previews)
			}
			for i, want := range []string{`{"a":`, `1}`} {
				if previews[i].ToolUse == nil || previews[i].ToolUse.ID != "c1" || previews[i].ToolUse.Name != "swap" {
					t.Fatalf("preview[%d] = %+v, want identity-only c1 swap", i, previews[i])
				}
				if previews[i].Delta != want || len(previews[i].ToolUse.Args) != 0 {
					t.Fatalf("preview[%d] = %+v, want identity-only delta %q", i, previews[i], want)
				}
			}
			if len(complete) != 1 || complete[0].ID != "c1" || string(complete[0].Args) != `{"a":1}` {
				t.Fatalf("complete calls = %+v, want the single complete c1 call", complete)
			}
		})

		t.Run("gated calls on disallowed finish", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("c1", 0, "swap", `{"a":1}`),
				foreignMetaChunk("length", nil),
			}})
			gated, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := drainForeign(t, gated, foreignRequest())
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			for _, c := range chunks {
				if c.ToolUse != nil && c.Kind != types.DeltaToolArgs {
					t.Fatalf("gated emission yielded complete ToolUse %+v on disallowed finish", c)
				}
			}
			if last := chunks[len(chunks)-1]; last.Finish != types.FinishMaxTokens {
				t.Fatalf("terminal chunk = %+v, want max_tokens finish", last)
			}
		})

		t.Run("streamed text retention bounded", func(t *testing.T) {
			fold := newForeignFold(foreignProfile, foreignRequest())
			content := strings.Repeat("x", maxForeignTextRetained+32)
			var got []types.ModelChunk
			if !fold.consume(context.Background(), foreignText(content), func(c types.ModelChunk, err error) bool {
				got = append(got, c)
				return true
			}) {
				t.Fatal("consume refused a retained text chunk")
			}
			if len(fold.text) != maxForeignTextRetained {
				t.Fatalf("retained text = %d bytes, want bounded %d", len(fold.text), maxForeignTextRetained)
			}
			if len(got) != 1 || got[0].Delta != content {
				t.Fatalf("yielded = %+v, want the full text delta", got)
			}
		})

		t.Run("aggregate tool args cap", func(t *testing.T) {
			half := maxForeignToolArgsTotal/2 + 1
			big := strings.Repeat("a", half)
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("c1", 0, "swap", big),
				foreignCallChunk("c2", 1, "swap", big),
				foreignMetaChunk("tool_calls", nil),
			}})
			capped, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := foreignTerminal(t, capped, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err = %v, want permanent aggregate cap refusal", err)
			}
			if !strings.Contains(err.Error(), "aggregate byte cap") {
				t.Fatalf("err = %v, want aggregate byte cap named", err)
			}
			for _, c := range chunks {
				if c.ToolUse != nil && c.Kind != types.DeltaToolArgs {
					t.Fatalf("chunks = %+v, want no complete ToolUse after aggregate refusal", chunks)
				}
			}
		})
	})

	t.Run("runtime.eino-foreign-model-usage-estimate", func(t *testing.T) {
		// The all-zero report counts as absent, so the estimate fills the
		// only usage record.
		fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
			foreignText("hello"),
			foreignMetaChunk("stop", &schema.TokenUsage{}),
		}})
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		chunks, err := drainForeign(t, m, foreignRequest())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		usageChunks := 0
		for _, c := range chunks {
			if c.Usage != nil {
				usageChunks++
			}
		}
		if usageChunks != 1 {
			t.Fatalf("usage chunks = %d, want exactly one", usageChunks)
		}
		use := chunks[len(chunks)-1].Usage
		if use == nil {
			t.Fatalf("terminal chunk carries no usage")
		}
		if !use.Estimated {
			t.Fatalf("usage = %+v, want the estimated fallback", use)
		}
		if use.InputTokens <= 0 || use.OutputTokens <= 0 {
			t.Fatalf("usage = %+v, want a nonzero estimate", use)
		}
		if use.KeyID != "" {
			t.Fatalf("usage key id = %q, want empty", use.KeyID)
		}
		t.Run("negative usage refused", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignMetaChunk("stop", &schema.TokenUsage{
					PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: -1},
				}),
			}})
			neg, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := drainForeign(t, neg, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err = %v, want permanent negative usage refusal", err)
			}
			if !strings.Contains(err.Error(), "negative token usage") {
				t.Fatalf("err = %v, want negative token usage named", err)
			}
			if len(chunks) != 0 {
				t.Fatalf("chunks = %+v, want none before the refusal", chunks)
			}
		})
	})

	t.Run("runtime.eino-foreign-model-stream-teardown", func(t *testing.T) {
		t.Run("consumer break", func(t *testing.T) {
			witness := make(chan struct{})
			fake := newFakeForeignModel(foreignScript{
				chunks:  []*schema.Message{foreignText("one"), foreignText("two")},
				witness: witness,
			})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			next, stop := iter.Pull2(m.Generate(context.Background(), foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.Delta != "one" {
				t.Fatalf("first pull = (%+v, %v, %v), want the first chunk", c, err, ok)
			}
			stop()
			<-witness
			c, err, ok = next()
			if ok {
				t.Fatalf("pull after break = (%+v, %v, %v), want nothing after the break", c, err, ok)
			}
		})

		t.Run("child cancel on early exit", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{
				chunks: []*schema.Message{foreignText("one"), foreignText("two")},
			})
			probe := &ctxWatchModel{inner: fake, done: make(chan struct{})}
			m, err := NewForeignModel(probe, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			next, stop := iter.Pull2(m.Generate(context.Background(), foreignRequest()))
			c, err, ok := next()
			if !ok || err != nil || c.Delta != "one" {
				t.Fatalf("first pull = (%+v, %v, %v), want the first chunk", c, err, ok)
			}
			stop()
			select {
			case <-probe.done:
			case <-time.After(time.Second):
				t.Fatal("child context was not canceled after consumer early exit")
			}
		})

		t.Run("caller cancel", func(t *testing.T) {
			witness := make(chan struct{})
			fake := newFakeForeignModel(foreignScript{
				chunks:  []*schema.Message{foreignText("one"), foreignText("two")},
				witness: witness,
			})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var yields int
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.Delta != "one" {
				t.Fatalf("first pull = (%+v, %v, %v), want the first chunk", c, err, ok)
			}
			yields++
			cancel()
			_, err, ok = next()
			if !ok {
				t.Fatalf("pull after cancel = (%+v, %v, %v), want the terminal error", c, err, ok)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the caller context error", err)
			}
			yields++
			if _, _, ok := next(); ok {
				t.Fatalf("want nothing after the terminal cancellation")
			}
			stop()
			<-witness
			if yields != 2 {
				t.Fatalf("yields = %d, want the chunk and the terminal error only", yields)
			}
		})

		t.Run("clean eof", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{
				chunks:  []*schema.Message{foreignText("done")},
				witness: make(chan struct{}),
			})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := drainForeign(t, m, foreignRequest())
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if len(chunks) != 2 || chunks[0].Delta != "done" || chunks[1].Usage == nil {
				t.Fatalf("chunks = %+v, want the text and the terminal usage chunk", chunks)
			}
			// The bridge closes the reader before the terminal yield, so the
			// pipe writer sees the close as a refused send; a missing close
			// panics the probe instead, sending into a drained stream.
			if !fake.eofWriterSawClose() {
				t.Fatalf("the pipe writer never saw the reader close after the clean EOF")
			}
		})

		t.Run("cancel at eof boundary", func(t *testing.T) {
			// WithOnEOF fires inside Recv, before the io.EOF surfaces, so
			// the cancellation lands after the loop-top check and before
			// Recv returns EOF: the deterministic interleave the read
			// boundary owns. The streamed tool fragment folds without a
			// yield, so a cancelled EOF must not complete it out.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fake := newFakeForeignModel(foreignScript{
				chunks: []*schema.Message{
					foreignText("one"),
					foreignCallChunk("c1", 0, "swap", `{"a":1}`),
				},
				onEOF: func() (any, error) { cancel(); return nil, io.EOF },
			})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.Delta != "one" {
				t.Fatalf("first pull = (%+v, %v, %v), want the served text chunk", c, err, ok)
			}
			c, err, ok = next()
			for ok && err == nil && c.Kind == types.DeltaToolArgs {
				c, err, ok = next()
			}
			if !ok {
				t.Fatalf("pull after cancel = (%+v, %v, %v), want the terminal cancellation", c, err, ok)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("chunk = %+v, want no late tool use or usage after cancellation", c)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the caller context cause", err)
			}
			var me *types.ModelError
			if errors.As(err, &me) {
				t.Fatalf("err %v, want the bare context cause without classification", err)
			}
			if _, _, ok := next(); ok {
				t.Fatalf("want nothing after the terminal cancellation")
			}
			stop()
			if !fake.eofWriterSawClose() {
				t.Fatalf("the pipe writer never saw the reader close at the cancelled EOF")
			}
		})

		t.Run("cooperative producer cancel", func(t *testing.T) {
			// The producer runs on the context the bridge passed to
			// Stream: the conversion wrapper holds its second item inside
			// the pending read, the producer cancels that context and
			// closes the writer, and the test joins it before probing.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			joined := make(chan struct{})
			fake := newFakeForeignModel(foreignScript{coop: func(ctx context.Context, popped chan struct{}, released chan struct{}, sw *schema.StreamWriter[*schema.Message]) {
				defer close(joined)
				if ctx.Err() != nil {
					return
				}
				if sw.Send(foreignText("one"), nil) {
					return
				}
				if sw.Send(foreignText("two"), nil) {
					return
				}
				// The second send completes only inside the bridge's next
				// Recv, so the pop witness proves a pending read.
				<-popped
				cancel()
				sw.Close()
				close(released)
			}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.Delta != "one" {
				t.Fatalf("first pull = (%+v, %v, %v), want the served text chunk", c, err, ok)
			}
			c, err, ok = next()
			if !ok {
				t.Fatalf("pull after cancel = (%+v, %v, %v), want the terminal cancellation", c, err, ok)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("chunk = %+v, want the held chunk dropped for the cause", c)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the caller context cause", err)
			}
			if _, _, ok := next(); ok {
				t.Fatalf("want nothing after the terminal cancellation")
			}
			stop()
			<-joined
			if !fake.eofWriterSawClose() {
				t.Fatalf("the pipe writer never saw the reader close after the cooperative cancel")
			}
		})

		t.Run("cancel after text before fold", func(t *testing.T) {
			// One chunk carries text and an oversized fragment: the
			// consumer cancels while accepting the text yield, so the
			// cause must win before the fold-time refusal surfaces.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{{
				Role:    schema.Assistant,
				Content: "hi",
				ToolCalls: []schema.ToolCall{{
					ID:       "c1",
					Function: schema.FunctionCall{Name: "swap", Arguments: strings.Repeat("a", types.MaxToolArgsBytes+1)},
				}},
			}}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.Delta != "hi" {
				t.Fatalf("first pull = (%+v, %v, %v), want the text yield", c, err, ok)
			}
			cancel()
			c, err, ok = next()
			if !ok {
				t.Fatalf("pull after cancel = (%+v, %v, %v), want the terminal cancellation", c, err, ok)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("chunk = %+v, want none after cancellation", c)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the cause before the fold-time refusal", err)
			}
			var me *types.ModelError
			if errors.As(err, &me) {
				t.Fatalf("err %v, want the bare cause, not the permanent refusal", err)
			}
			if _, _, ok := next(); ok {
				t.Fatalf("want nothing after the terminal cancellation")
			}
		})

		t.Run("cancel between terminal yields", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("c1", 0, "swap", `{"a":1}`),
				foreignCallChunk("c2", 1, "swap", `{"b":2}`),
				foreignMetaChunk("tool_calls", &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5}),
			}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.ToolUse == nil || c.ToolUse.ID != "c1" {
				t.Fatalf("first pull = (%+v, %v, %v), want the complete c1 call", c, err, ok)
			}
			cancel()
			c, err, ok = next()
			if !ok {
				t.Fatalf("pull after cancel = (%+v, %v, %v), want the terminal cancellation", c, err, ok)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("chunk = %+v, want no second tool use and no usage after cancellation", c)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the caller context error", err)
			}
			if _, _, ok := next(); ok {
				t.Fatalf("want nothing after the terminal cancellation")
			}
		})

		t.Run("cancel before final usage", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("c1", 0, "swap", `{"a":1}`),
				foreignMetaChunk("tool_calls", &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5}),
			}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok || err != nil || c.ToolUse == nil || c.ToolUse.ID != "c1" {
				t.Fatalf("first pull = (%+v, %v, %v), want the complete c1 call", c, err, ok)
			}
			cancel()
			c, err, ok = next()
			if !ok {
				t.Fatalf("pull after cancel = (%+v, %v, %v), want the terminal cancellation", c, err, ok)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("chunk = %+v, want no finish or usage after cancellation", c)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the caller context error instead of the usage chunk", err)
			}
			if _, _, ok := next(); ok {
				t.Fatalf("want nothing after the terminal cancellation")
			}
		})
	})

	t.Run("named merge source eof", func(t *testing.T) {
		// MergeNamedStreamReaders reports one SourceEOF per finished
		// source before the merged EOF; the loop must skip the notices
		// and serve the surviving source through to the terminal batch.
		fake := newFakeForeignModel(foreignScript{merge: map[string]*schema.StreamReader[*schema.Message]{
			"text": schema.StreamReaderFromArray([]*schema.Message{foreignText("hello")}),
			"tool": schema.StreamReaderFromArray([]*schema.Message{
				foreignCallChunk("c1", 0, "swap", `{"a":1}`),
				foreignMetaChunk("tool_calls", &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5}),
			}),
		}})
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		chunks, err := drainForeign(t, m, foreignRequest())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		var text strings.Builder
		var uses []types.ToolUse
		var terminal types.ModelChunk
		for _, c := range chunks {
			if c.Kind == types.DeltaToolArgs {
				continue
			}
			switch {
			case c.ToolUse != nil:
				uses = append(uses, *c.ToolUse)
			case c.Usage != nil:
				terminal = c
			case c.Delta != "":
				text.WriteString(c.Delta)
			}
		}
		if text.String() != "hello" {
			t.Fatalf("text deltas = %q, want hello served past the finished source", text.String())
		}
		if len(uses) != 1 || uses[0].ID != "c1" || string(uses[0].Args) != `{"a":1}` {
			t.Fatalf("tool uses = %+v, want the complete c1 call", uses)
		}
		if terminal.Usage == nil || terminal.Finish != types.FinishToolUse {
			t.Fatalf("terminal chunk = %+v, want the usage and finish from the merged EOF", terminal)
		}
		if terminal.Usage.Estimated || terminal.Usage.InputTokens != 10 || terminal.Usage.OutputTokens != 5 {
			t.Fatalf("usage = %+v, want the reported 10/5 without estimation", terminal.Usage)
		}
	})

	t.Run("runtime.eino-foreign-model-error-class", func(t *testing.T) {
		t.Run("upstream deadline on open", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{
				openErr: fmt.Errorf("upstream: %w", context.DeadlineExceeded),
			})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := foreignTerminal(t, m, foreignRequest())
			if modelErrClass(t, err) != types.ClassTransient {
				t.Fatalf("err class = %v, want transient", err)
			}
			if len(chunks) != 0 {
				t.Fatalf("chunks = %+v, want none before the terminal error", chunks)
			}
		})

		t.Run("recv failure", func(t *testing.T) {
			witness := make(chan struct{})
			fake := newFakeForeignModel(foreignScript{
				chunks:  []*schema.Message{foreignText("hi")},
				recvErr: errors.New("provider boom"),
				witness: witness,
			})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := foreignTerminal(t, m, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err class = %v, want permanent", err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "hi" {
				t.Fatalf("chunks = %+v, want the one success chunk before the error", chunks)
			}
			// The Recv-error exit closes the reader, so the producer's
			// post-error probe send is refused and the witness closes.
			<-witness
		})

		t.Run("caller context already ended", func(t *testing.T) {
			fake := newFakeForeignModel(foreignScript{})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			next, stop := iter.Pull2(m.Generate(ctx, foreignRequest()))
			defer stop()
			c, err, ok := next()
			if !ok {
				t.Fatalf("pull = (%+v, %v, %v), want the terminal cancellation", c, err, ok)
			}
			if c != (types.ModelChunk{}) {
				t.Fatalf("chunk = %+v, want none before the terminal cancellation", c)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the caller context error propagated", err)
			}
			if _, isModel := err.(*types.ModelError); isModel {
				t.Fatalf("err %v, want the bare context error without retry", err)
			}
			if _, _, ok := next(); ok {
				t.Fatalf("pull after the terminal = (%+v, %v, %v), want exhaustion", c, err, ok)
			}
			if calls := len(fake.streamCalls()); calls != 0 {
				t.Fatalf("stream calls = %d, want none on an ended context", calls)
			}
		})
	})

	t.Run("runtime.eino-foreign-model-tool-binding", func(t *testing.T) {
		fake := newFakeForeignModel(
			foreignScript{chunks: []*schema.Message{foreignText("1")}},
			foreignScript{chunks: []*schema.Message{foreignText("2")}},
			foreignScript{chunks: []*schema.Message{
				foreignStandaloneChunk("p1", "lookup", `{"q":1}`),
				foreignStandaloneChunk("p2", "swap", `{"r":2}`),
				foreignMetaChunk("tool_calls", nil),
			}},
			foreignScript{chunks: []*schema.Message{foreignText("4")}},
		)
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		first := foreignRequest()
		first.Tools = []types.ToolSpec{{Name: "a"}, {Name: "b", Schema: json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}}}`)}}
		first.Options.ToolChoice = types.ToolChoiceAuto
		second := foreignRequest()
		second.Tools = []types.ToolSpec{{Name: "c", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`)}}
		second.Options.ToolChoice = types.ToolChoiceNone
		third := foreignRequest()
		third.Options.ToolChoice = types.ToolChoiceAny
		fourth := foreignRequest()
		for _, req := range []types.ModelRequest{first, second} {
			if _, err := drainForeign(t, m, req); err != nil {
				t.Fatalf("Generate: %v", err)
			}
		}
		thirdChunks, err := drainForeign(t, m, third)
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if _, err := drainForeign(t, m, fourth); err != nil {
			t.Fatalf("Generate: %v", err)
		}
		calls := fake.streamCalls()
		if len(calls) != 4 {
			t.Fatalf("stream calls = %d, want 4", len(calls))
		}
		wantTools := [][]string{{"a", "b"}, {"c"}, {}, {}}
		for i, want := range wantTools {
			got := foreignToolNames(calls[i].opts.tools)
			if !slices.Equal(got, want) {
				t.Fatalf("call %d tools = %v, want %v", i, got, want)
			}
		}
		wantChoice := []schema.ToolChoice{schema.ToolChoiceAllowed, schema.ToolChoiceForbidden, schema.ToolChoiceForced}
		for i, want := range wantChoice {
			got := calls[i].opts.toolChoice
			if got == nil || *got != want {
				t.Fatalf("call %d tool choice = %v, want %v", i, got, want)
			}
		}
		if calls[3].opts.toolChoice != nil {
			t.Fatalf("call 3 tool choice = %v, want none for the empty choice", calls[3].opts.toolChoice)
		}
		var uses []types.ToolUse
		for _, c := range thirdChunks {
			if c.Kind == types.DeltaToolArgs {
				continue
			}
			if c.ToolUse != nil {
				uses = append(uses, *c.ToolUse)
			}
		}
		if len(uses) != 2 || uses[0].ID != "p1" || uses[0].Name != "lookup" || string(uses[0].Args) != `{"q":1}` {
			t.Fatalf("tool uses = %+v, want the complete p1 call first", uses)
		}
		if uses[1].ID != "p2" || uses[1].Name != "swap" || string(uses[1].Args) != `{"r":2}` {
			t.Fatalf("tool uses = %+v, want the complete p2 call second", uses)
		}
		if calls[0].opts.tools[0].ParamsOneOf != nil || calls[0].opts.tools[1].ParamsOneOf == nil {
			t.Fatalf("call 0 parameter schemas = (%v, %v), want the schemaless tool empty and the schematized one bound", calls[0].opts.tools[0].ParamsOneOf, calls[0].opts.tools[1].ParamsOneOf)
		}
		js, err := calls[1].opts.tools[0].ToJSONSchema()
		if err != nil || js.Type != "object" {
			t.Fatalf("tool c parameter schema = (%+v, %v), want the object schema bound", js, err)
		}
		if fake.toolBindingTouched() {
			t.Fatalf("the wrapped model's preconfigured bindings were consulted or mutated")
		}
	})

	t.Run("runtime.eino-foreign-model-surface", func(t *testing.T) {
		t.Run("unsupported block kind", func(t *testing.T) {
			req := foreignRequest()
			req.Messages[0].Blocks = append(req.Messages[0].Blocks, types.Image{MIME: "image/png", Data: []byte{1}})
			refuseForeignSurface(t, req, "Image")
		})
		t.Run("nested result content", func(t *testing.T) {
			req := foreignRequest()
			req.Messages[0].Blocks = append(req.Messages[0].Blocks,
				types.ToolResult{ID: "call-1", Content: []types.Block{types.Image{MIME: "image/png", Data: []byte{1}}}})
			refuseForeignSurface(t, req, "Image")
			req = foreignRequest()
			req.Messages[0].Blocks = append(req.Messages[0].Blocks,
				types.ToolResult{ID: "call-2", Content: []types.Block{types.ToolUse{ID: "call-2", Name: "lookup", Args: json.RawMessage(`{}`)}}})
			refuseForeignSurface(t, req, "ToolUse")
		})
		t.Run("extra key", func(t *testing.T) {
			req := foreignRequest()
			req.Options.Extra = map[string]any{"weather": true}
			refuseForeignSurface(t, req, "weather")
		})
		t.Run("response schema without constrained", func(t *testing.T) {
			req := foreignRequest()
			req.Options.ResponseSchema = json.RawMessage(`{"type":"object"}`)
			refuseForeignSurface(t, req, "response schema")
		})
		t.Run("tool choice", func(t *testing.T) {
			req := foreignRequest()
			req.Options.ToolChoice = types.ToolChoice("maybe")
			refuseForeignSurface(t, req, "tool choice maybe")
		})
		t.Run("priority", func(t *testing.T) {
			req := foreignRequest()
			req.Options.Priority = 1
			refuseForeignSurface(t, req, "priority")
		})
		t.Run("affinity key", func(t *testing.T) {
			req := foreignRequest()
			req.Options.AffinityKey = "tenant-a"
			refuseForeignSurface(t, req, "affinity key")
		})
		t.Run("tool schema", func(t *testing.T) {
			req := foreignRequest()
			req.Tools = []types.ToolSpec{{Name: "broken", Schema: json.RawMessage(`{"type":"object"`)}}
			refuseForeignSurface(t, req, "broken")
		})
		t.Run("undeclared role", func(t *testing.T) {
			req := foreignRequest()
			req.Messages[0].Role = types.Role("tool")
			refuseForeignSurface(t, req, "role tool")
		})
		t.Run("constrained profile rejected at construction", func(t *testing.T) {
			fake := newFakeForeignModel()
			m, err := NewForeignModel(fake, profileWithCaps(types.Caps{Constrained: true}))
			if m != nil || err == nil {
				t.Fatalf("NewForeignModel = (%v, %v), want nil model and an error", m, err)
			}
			if calls := len(fake.streamCalls()); calls != 0 {
				t.Fatalf("stream calls = %d, want none", calls)
			}
		})
	})

	t.Run("runtime.eino-foreign-model-governed-chain", func(t *testing.T) {
		fake := newFakeForeignModel(
			foreignScript{openErr: fmt.Errorf("upstream: %w", context.DeadlineExceeded)},
			foreignScript{chunks: []*schema.Message{
				foreignText("ok"),
				foreignMetaChunk("stop", &schema.TokenUsage{PromptTokens: 100, CompletionTokens: 20}),
			}},
		)
		fm, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		tel := newForeignSpanTel()
		stack, err := gohan.Build(
			gohan.WithLimitBaseline(foreignLimits()),
			gohan.WithTelemetry(tel),
			gohan.WithModels(fm),
			gohan.WithLimits("chat", foreignLimits()),
			gohan.WithModelMiddleware(
				retry.Exponential(retry.WithMaxRetries(3), retry.WithBackoff(time.Millisecond), retry.WithMaxBackoff(2*time.Millisecond)),
				limit.Limits(foreignLimits(), foreignProfile.Pricing),
			),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request:     gohan.FlowRequest{Name: "chat"},
				Profile:     foreignProfile.Name,
				Instruction: []types.Block{types.Text{Text: "bridge instruction"}},
			}),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		rc, err := stack.RecipeModelFor(foreignProfile.Name, "chat")
		if err != nil {
			t.Fatalf("recipe model: %v", err)
		}
		ctx := rc.Invocation(context.Background())
		var chunks []types.ModelChunk
		var callErr error
		for c, e := range rc.Call(ctx, foreignRequest()) {
			if e != nil {
				callErr = e
				break
			}
			chunks = append(chunks, c)
		}
		if callErr != nil {
			t.Fatalf("governed call: %v", callErr)
		}
		if calls := len(fake.streamCalls()); calls != 2 {
			t.Fatalf("stream calls = %d, want the failed attempt retried once", calls)
		}
		var text strings.Builder
		for _, c := range chunks {
			if c.Kind == types.DeltaText && c.ToolUse == nil {
				text.WriteString(c.Delta)
			}
		}
		if text.String() != "ok" {
			t.Fatalf("text = %q, want ok", text.String())
		}
		span := tel.span(t, "chat")
		if got := span.attr(types.KeyModelProfile); got != foreignProfile.Name {
			t.Fatalf("span profile = %q, want %q", got, foreignProfile.Name)
		}
		if got := span.endAttr(types.KeyUsageInput); got != int64(100) {
			t.Fatalf("span usage input = %v, want 100", got)
		}
		if got := span.endAttr(types.KeyUsageOutput); got != int64(20) {
			t.Fatalf("span usage output = %v, want 20", got)
		}
		st, ok := chains.LimitsStateFrom(ctx)
		if !ok {
			t.Fatalf("no limits ledger on the invocation context")
		}
		if st.TreeTokens() != 120 {
			t.Fatalf("ledger tokens = %d, want the served 120 charged through the limit step", st.TreeTokens())
		}
	})

	t.Run("runtime.eino-foreign-model-key-mode", func(t *testing.T) {
		for _, mode := range []types.KeyMode{types.TenantKey, types.TenantOrPlatformKey} {
			fake := newFakeForeignModel(foreignScript{})
			m, err := NewForeignModel(fake, profileWithKeys(mode))
			if m != nil || err == nil {
				t.Fatalf("key mode %d: NewForeignModel = (%v, %v), want nil model and an error", mode, m, err)
			}
			if calls := len(fake.streamCalls()); calls != 0 {
				t.Fatalf("key mode %d: stream calls = %d, want none before any call or key lookup", mode, calls)
			}
		}
		fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{foreignText("served")}})
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("platform mode: NewForeignModel: %v", err)
		}
		chunks, err := drainForeign(t, m, foreignRequest())
		if err != nil {
			t.Fatalf("platform mode: Generate: %v", err)
		}
		if chunks[0].Delta != "served" {
			t.Fatalf("delta = %q, want the served text", chunks[0].Delta)
		}
		if use := chunks[len(chunks)-1].Usage; use == nil || use.KeyID != "" {
			t.Fatalf("usage = %+v, want a record with an empty key id", chunks[len(chunks)-1].Usage)
		}
	})

	t.Run("model.foreign-model-no-key-lookup", func(t *testing.T) {
		fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{foreignText("served")}})
		m, err := NewForeignModel(fake, foreignProfile)
		if err != nil {
			t.Fatalf("NewForeignModel: %v", err)
		}
		chunks, err := drainForeign(t, m, foreignRequest())
		if err != nil {
			t.Fatalf("Generate: %v", err)
		}
		if chunks[0].Delta != "served" {
			t.Fatalf("delta = %q, want the call served", chunks[0].Delta)
		}
		if use := chunks[len(chunks)-1].Usage; use == nil || use.KeyID != "" {
			t.Fatalf("usage = %+v, want empty key id", chunks[len(chunks)-1].Usage)
		}
	})

	t.Run("model.foreign-model-tenant-mode-rejected", func(t *testing.T) {
		for _, mode := range []types.KeyMode{types.TenantKey, types.TenantOrPlatformKey} {
			fake := newFakeForeignModel()
			m, err := NewForeignModel(fake, profileWithKeys(mode))
			if m != nil || err == nil {
				t.Fatalf("key mode %d: NewForeignModel = (%v, %v), want nil model and an error", mode, m, err)
			}
			if calls := len(fake.streamCalls()); calls != 0 {
				t.Fatalf("key mode %d: stream calls = %d, want no model call or key lookup", mode, calls)
			}
		}
	})

	t.Run("streamed tool args byte cap", func(t *testing.T) {
		valid := "{\"a\":\"" + strings.Repeat("a", types.MaxToolArgsBytes-8) + "\"}"
		// over stays valid JSON at cap+1 bytes, so a missing cap check
		// cannot hide behind a syntax rejection.
		over := "{\"a\":\"" + strings.Repeat("a", types.MaxToolArgsBytes-7) + "\"}"

		t.Run("exact cap completes", func(t *testing.T) {
			split := len(valid) / 2
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("call-1", 0, "echo", valid[:split]),
				foreignCallChunk("", 0, "", valid[split:]),
				foreignMetaChunk("tool_calls", &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5}),
			}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := drainForeign(t, m, foreignRequest())
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			var uses []types.ToolUse
			for _, c := range chunks {
				if c.Kind == types.DeltaToolArgs {
					continue
				}
				if c.ToolUse != nil {
					uses = append(uses, *c.ToolUse)
				}
			}
			if len(uses) != 1 || uses[0].ID != "call-1" {
				t.Fatalf("tool uses = %+v, want one executable call-1", uses)
			}
			if string(uses[0].Args) != valid {
				t.Fatalf("call args = %d bytes, want the full %d-byte argument set", len(uses[0].Args), len(valid))
			}
			last := chunks[len(chunks)-1]
			if last.Finish != types.FinishToolUse || last.Usage == nil {
				t.Fatalf("terminal chunk = %+v, want finish tool_use and usage", last)
			}
		})

		t.Run("fragmented overflow refuses", func(t *testing.T) {
			split := len(over) - 4
			fake := newFakeForeignModel(foreignScript{chunks: []*schema.Message{
				foreignCallChunk("call-1", 0, "echo", over[:split]),
				foreignCallChunk("", 0, "", over[split:]),
				foreignMetaChunk("tool_calls", &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5}),
			}})
			m, err := NewForeignModel(fake, foreignProfile)
			if err != nil {
				t.Fatalf("NewForeignModel: %v", err)
			}
			chunks, err := foreignTerminal(t, m, foreignRequest())
			if modelErrClass(t, err) != types.ClassPermanent {
				t.Fatalf("err class = %v, want permanent", err)
			}
			if !strings.Contains(err.Error(), `tool call "call-1" carries arguments above the byte cap`) {
				t.Fatalf("err = %v, want the capped call named", err)
			}
			for _, c := range chunks {
				if c.Kind != types.DeltaToolArgs || c.Usage != nil || c.Finish != "" {
					t.Fatalf("chunks = %+v, want no executable call, finish or usage", chunks)
				}
			}
		})
	})
}

func refuseForeignSurface(t *testing.T, req types.ModelRequest, name string) {
	t.Helper()
	fake := newFakeForeignModel()
	m, err := NewForeignModel(fake, foreignProfile)
	if err != nil {
		t.Fatalf("NewForeignModel: %v", err)
	}
	chunks, err := drainForeign(t, m, req)
	if modelErrClass(t, err) != types.ClassPermanent {
		t.Fatalf("err class = %v, want permanent naming the unsupported part", err)
	}
	if !strings.Contains(err.Error(), name) {
		t.Fatalf("err %v, want the unsupported part %q named", err, name)
	}
	if len(chunks) != 0 {
		t.Fatalf("chunks = %+v, want the refusal before any chunk", chunks)
	}
	if calls := len(fake.streamCalls()); calls != 0 {
		t.Fatalf("stream calls = %d, want the refusal before any provider call", calls)
	}
}

func foreignToolNames(tools []*schema.ToolInfo) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return names
}

func foreignLimits() types.RunLimits {
	return types.RunLimits{
		MaxTurns:            1 << 10,
		MaxToolCalls:        1 << 10,
		MaxCost:             1e6,
		MaxTotalTokens:      1 << 20,
		MaxWallClock:        time.Minute,
		SoftRatio:           0.8,
		MaxDepth:            4,
		MaxParallelChildren: 2,
		MaxParallelTools:    2,
	}
}

// foreignSpanTel records the spans the governed chain opens, so the
// scenario asserts the profile and the settled usage the bridge served.
type foreignSpanTel struct {
	mu    sync.Mutex
	spans []*foreignSpan
}

type foreignSpan struct {
	name  string
	attrs []types.Attr
	end   []types.Attr
}

func newForeignSpanTel() *foreignSpanTel { return &foreignSpanTel{} }

func (t *foreignSpanTel) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	t.mu.Lock()
	span := &foreignSpan{name: name, attrs: attrs}
	t.spans = append(t.spans, span)
	t.mu.Unlock()
	return ctx, func(end ...types.Attr) {
		t.mu.Lock()
		span.end = end
		t.mu.Unlock()
	}
}

func (*foreignSpanTel) Count(context.Context, string, int64, ...types.Attr) {}

func (*foreignSpanTel) Record(context.Context, string, float64, ...types.Attr) {}

func (*foreignSpanTel) Gauge(context.Context, string, float64, ...types.Attr) {}

func (t *foreignSpanTel) span(tb testing.TB, name string) *foreignSpan {
	tb.Helper()
	t.mu.Lock()
	defer t.mu.Unlock()
	var found *foreignSpan
	for _, s := range t.spans {
		if s.name == name {
			found = s
		}
	}
	if found == nil {
		tb.Fatalf("spans %v, want one named %q", t.spanNames(), name)
	}
	return found
}

func (t *foreignSpanTel) spanNames() []string {
	names := make([]string, 0, len(t.spans))
	for _, s := range t.spans {
		names = append(names, s.name)
	}
	return names
}

func (s *foreignSpan) attr(key string) any {
	for _, a := range s.attrs {
		if a.Key == key {
			return a.Value
		}
	}
	return nil
}

func (s *foreignSpan) endAttr(key string) any {
	for _, a := range s.end {
		if a.Key == key {
			return a.Value
		}
	}
	return nil
}
