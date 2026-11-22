package gohan

import (
	"context"
	"iter"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type previewUploadModel struct {
	profile   types.ModelProfile
	generates *atomic.Int64
	uploads   *atomic.Int64
}

func (m *previewUploadModel) Profile() types.ModelProfile { return m.profile }

func (m *previewUploadModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.generates.Add(1)
	return func(yield func(types.ModelChunk, error) bool) {}
}

func (m *previewUploadModel) Upload(context.Context, types.Blob, string) (string, error) {
	m.uploads.Add(1)
	return "provider-blob-id", nil
}

type countingSessionLog struct {
	stores.SessionLog
	reads  atomic.Int64
	writes atomic.Int64
}

func (l *countingSessionLog) BlobProviderID(context.Context, string, string) (string, string, bool) {
	l.reads.Add(1)
	return "", "", false
}

func (l *countingSessionLog) SetBlobProviderID(context.Context, string, string, string, string) error {
	l.writes.Add(1)
	return nil
}

type previewCountingRuns struct {
	stores.Runs
	starts atomic.Int64
}

func (r *previewCountingRuns) Start(ctx context.Context, run stores.Run, ttl time.Duration) (stores.Lease, error) {
	r.starts.Add(1)
	return r.Runs.Start(ctx, run, ttl)
}

func TestExplainPreview(t *testing.T) {
	prompts := chains.PromptSet{
		Version:             "v1",
		RepairInstruction:   "repair: retry with valid JSON",
		DataNotInstructions: "data, not instructions",
	}

	t.Run("chains.preview-pure-match", func(t *testing.T) {
		tool := &fakeNativeTool{spec: types.ToolSpec{Name: "search", Executor: types.ByHarness}}
		spec := nativeSpec("agent", "primary")
		spec.Tools = []types.Tool{tool}
		pure := func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			var msgs []types.Message
			msgs = append(msgs, in.History...)
			msgs = append(msgs, in.Input...)
			return types.ModelRequest{Messages: msgs}, nil
		}
		spec.Assemble = pure
		spec.Preview = pure
		s, err := testBuild(
			WithModels(&explainModel{profile: profile("primary", true)}),
			WithPrompts(prompts),
			WithLimits("agent", types.InteractiveLimits),
			WithNativeAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		ex := s.Explain("agent")
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		exec, err := s.nativeTurnConfig(cfg).assemble(context.Background(), types.AssembleInput{})
		if err != nil {
			t.Fatalf("execution assemble: %v", err)
		}
		if !reflect.DeepEqual(ex.Sample, exec) {
			t.Errorf("sample = %+v, want the execution request %+v", ex.Sample, exec)
		}
		if ex.SampleUnavailable != "" {
			t.Errorf("sample unavailable = %q, want empty for a declared preview", ex.SampleUnavailable)
		}
		if want := chains.PromptFields(prompts); !reflect.DeepEqual(ex.Prompts, want) {
			t.Errorf("prompts = %v, want every PromptSet field %v", ex.Prompts, want)
		}
		block, ok := promptBlock(s.prompts)
		if !ok {
			t.Fatal("the prompt set renders no block")
		}
		if len(ex.Sample.System) == 0 || !reflect.DeepEqual(ex.Sample.System[0], block) {
			t.Errorf("first system block = %+v, want the resolved prompt block %+v", ex.Sample.System[0], block)
		}
	})

	t.Run("chains.preview-blob-no-effects", func(t *testing.T) {
		var generates, uploads atomic.Int64
		sessionLog := &countingSessionLog{SessionLog: stores.NewMemorySessionLog()}
		runs := &previewCountingRuns{}
		spec := nativeSpec("agent", "primary")
		spec.Instruction = []types.Block{types.Image{Blob: types.Blob{Ref: "doc-1", SHA256: "abc", Bytes: 3}}}
		pure := func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{System: in.System, Messages: in.Input}, nil
		}
		spec.Assemble = pure
		spec.Preview = pure
		s, err := testBuild(
			WithModels(&previewUploadModel{profile: profile("primary", true), generates: &generates, uploads: &uploads}),
			WithStores(stores.Stores{SessionLog: sessionLog, Runs: runs}),
			WithLimits("agent", types.InteractiveLimits),
			WithNativeAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		ex := s.Explain("agent")
		if ex.SampleUnavailable != "" {
			t.Fatalf("sample unavailable = %q, want empty for a declared preview", ex.SampleUnavailable)
		}
		if len(ex.Sample.System) != 1 {
			t.Fatalf("system blocks = %+v, want the instruction blob alone", ex.Sample.System)
		}
		blob, _, ok := blobOf(ex.Sample.System[0])
		if !ok {
			t.Fatalf("system block = %T, want a block carrying the blob", ex.Sample.System[0])
		}
		if blob.Ref != "doc-1" || blob.SHA256 != "abc" || blob.Bytes != 3 {
			t.Errorf("blob = %+v, want the unresolved reference kept", blob)
		}
		if blob.Provider != "" || blob.ProviderID != "" {
			t.Errorf("blob identity = %q/%q, want empty: the preview uploads nothing", blob.Provider, blob.ProviderID)
		}
		if got := uploads.Load(); got != 0 {
			t.Errorf("uploader calls = %d, want 0", got)
		}
		if got := sessionLog.reads.Load(); got != 0 {
			t.Errorf("session blob reads = %d, want 0", got)
		}
		if got := sessionLog.writes.Load(); got != 0 {
			t.Errorf("session blob writes = %d, want 0", got)
		}
		if got := generates.Load(); got != 0 {
			t.Errorf("provider calls = %d, want 0", got)
		}
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		if ex.Limits != cfg.limits {
			t.Errorf("limits = %+v, want the resolved set %+v", ex.Limits, cfg.limits)
		}
		if got := runs.starts.Load(); got != 0 {
			t.Errorf("runs started = %d, want 0: Explain opens no run", got)
		}
	})

	t.Run("chains.preview-unavailable", func(t *testing.T) {
		var assembles atomic.Int64
		spec := nativeSpec("agent", "primary")
		spec.Assemble = func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			assembles.Add(1)
			return types.ModelRequest{Messages: in.Input}, nil
		}
		s, err := testBuild(
			WithModels(&explainModel{profile: profile("primary", true)}),
			WithNativeAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		ex := s.Explain("agent")
		if ex.SampleUnavailable == "" {
			t.Error("sample unavailable = empty, want the reason for a missing preview")
		}
		if !reflect.DeepEqual(ex.Sample, types.ModelRequest{}) {
			t.Errorf("sample = %+v, want the zero request", ex.Sample)
		}
		if got := assembles.Load(); got != 0 {
			t.Errorf("assembler calls = %d, want 0: Explain must not invoke the execution assembler", got)
		}
	})
}
