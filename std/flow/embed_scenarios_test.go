package flow_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

const (
	embedServedVersion = "text-embedding-3-small"
	embedKeyID         = "key-embed-1"
	embedDims          = 1536
)

func embedScenarioProfile() types.ModelProfile {
	return types.ModelProfile{
		Name:     "embed-small",
		Version:  "text-embedding-small-v2",
		Endpoint: "https://api.provider.test/v1",
		Caps:     types.Caps{Embed: types.EmbedCaps{Dimensions: []int{embedDims}}},
		Pricing:  types.Pricing{Input: 0.0005},
	}
}

func embedRunInfo() types.RunInfo {
	return types.RunInfo{Flow: "embed-flow", SessionID: "sess-1", RunID: "run-1", RootRunID: "run-1"}
}

func embedVectors(n, dims int) []types.Embedding {
	vs := make([]types.Embedding, n)
	for i := range vs {
		vs[i] = types.Embedding{Vector: make([]float32, dims), ModelVersion: embedServedVersion, Dimensions: dims}
	}
	return vs
}

func embedChain(p types.ModelProfile, emb types.Embedder) std.EmbedFunc {
	return std.EmbedTelemetry(p)(std.EmbedCost(p)(std.EmbedRetry()(emb.Embed)))
}

// embedTestCtx carries a deadline one second inside the test's own, so a
// retry wait can never run past the test bound.
func embedTestCtx(t *testing.T) context.Context {
	t.Helper()
	dl, ok := t.Deadline()
	if !ok {
		dl = time.Now().Add(30 * time.Second)
	}
	ctx, cancel := context.WithDeadline(t.Context(), dl.Add(-time.Second))
	t.Cleanup(cancel)
	return ctx
}

func embedRunCtx(t *testing.T, st *chains.LimitsState, urec *embedUsageRecorder, srec *embedSpanRecorder) context.Context {
	t.Helper()
	ctx := chains.WithLimitsState(embedTestCtx(t), st)
	if urec != nil {
		ctx = chains.WithUsageRecorder(ctx, urec)
	}
	return types.WithRunInfo(types.WithTelemetry(ctx, srec), embedRunInfo())
}

func costClose(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

func embedAttrString(attrs []types.Attr, key string) (string, bool) {
	for _, a := range attrs {
		if a.Key == key {
			v, _ := a.Value.(string)
			return v, true
		}
	}
	return "", false
}

func embedAttrInt(attrs []types.Attr, key string) (int64, bool) {
	for _, a := range attrs {
		if a.Key == key {
			v, _ := a.Value.(int64)
			return v, true
		}
	}
	return 0, false
}

func embedAttrFloat(attrs []types.Attr, key string) (float64, bool) {
	for _, a := range attrs {
		if a.Key == key {
			v, _ := a.Value.(float64)
			return v, true
		}
	}
	return 0, false
}

type embedSpanRecord struct {
	name  string
	start []types.Attr
	end   []types.Attr
	ends  int
}

// embedSpanRecorder captures spans; the scenarios assert spans only, so
// Count and Record stay unobserved.
type embedSpanRecorder struct {
	mu    sync.Mutex
	spans []*embedSpanRecord
}

func (r *embedSpanRecorder) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	s := &embedSpanRecord{name: name, start: append([]types.Attr(nil), attrs...)}
	r.mu.Lock()
	r.spans = append(r.spans, s)
	r.mu.Unlock()
	return ctx, func(end ...types.Attr) {
		r.mu.Lock()
		defer r.mu.Unlock()
		s.end = append(s.end, end...)
		s.ends++
	}
}

func (r *embedSpanRecorder) Count(context.Context, string, int64, ...types.Attr)    {}
func (r *embedSpanRecorder) Record(context.Context, string, float64, ...types.Attr) {}

func (r *embedSpanRecorder) spansNamed(name string) []*embedSpanRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*embedSpanRecord
	for _, s := range r.spans {
		if s.name == name {
			out = append(out, s)
		}
	}
	return out
}

// embedUsageRecorder captures every settlement record the ledger reports.
type embedUsageRecorder struct {
	mu      sync.Mutex
	records []chains.UsageRecord
}

func (r *embedUsageRecorder) RecordUsage(_ context.Context, rec chains.UsageRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec)
}

func (r *embedUsageRecorder) snapshot() []chains.UsageRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]chains.UsageRecord(nil), r.records...)
}

type embedStep struct {
	resp types.EmbedResponse
	err  error
}

// embedStub scripts one result per call. splitInto makes one call stand
// for the inner sends an adapter performs when it batches texts itself.
type embedStub struct {
	profile   types.ModelProfile
	script    []embedStep
	splitInto int
	calls     int
	sends     int
}

func (s *embedStub) Profile() types.ModelProfile { return s.profile }

func (s *embedStub) Embed(_ context.Context, _ types.EmbedRequest) (types.EmbedResponse, error) {
	i := s.calls
	if i >= len(s.script) {
		i = len(s.script) - 1
	}
	step := s.script[i]
	s.calls++
	s.sends += max(s.splitInto, 1)
	return step.resp, step.err
}

func TestEmbedScenarios(t *testing.T) {
	p := embedScenarioProfile()
	servedUsage := func(tokens int) types.EmbedUsage {
		return types.EmbedUsage{InputTokens: tokens, KeyID: embedKeyID, ModelVersion: embedServedVersion}
	}
	twoTexts := types.EmbedRequest{Texts: []string{"first", "second"}, Dimensions: embedDims}

	t.Run("model.embed-span-usage", func(t *testing.T) {
		rec := &embedSpanRecorder{}
		emb := &embedStub{profile: p, script: []embedStep{{resp: types.EmbedResponse{
			Vectors: embedVectors(2, embedDims),
			Usage:   servedUsage(42),
		}}}}
		ctx := types.WithTelemetry(embedTestCtx(t), rec)
		resp, err := embedChain(p, emb)(ctx, twoTexts)
		if err != nil {
			t.Fatalf("embed: %v", err)
		}
		if len(resp.Vectors) != 2 || resp.Vectors[0].Dimensions != embedDims {
			t.Fatalf("vectors = %d, want two of width %d", len(resp.Vectors), embedDims)
		}
		if emb.calls != 1 {
			t.Fatalf("embedder calls = %d, want one", emb.calls)
		}
		spans := rec.spansNamed(gohan.SpanEmbeddings)
		if len(spans) != 1 {
			t.Fatalf("embeddings spans = %d, want one per call", len(spans))
		}
		sp := spans[0]
		if v, ok := embedAttrString(sp.start, types.KeyModelProfile); !ok || v != p.Name {
			t.Fatalf("start profile attr = %q (ok %v), want %q", v, ok, p.Name)
		}
		if sp.ends != 1 {
			t.Fatalf("span ends = %d, want exactly one", sp.ends)
		}
		if v, ok := embedAttrString(sp.end, types.KeyModelEndpoint); !ok || v != p.Endpoint {
			t.Fatalf("end endpoint attr = %q (ok %v), want %q", v, ok, p.Endpoint)
		}
		if v, ok := embedAttrString(sp.end, types.KeyModelVersion); !ok || v != embedServedVersion {
			t.Fatalf("end version attr = %q (ok %v), want the served model %q", v, ok, embedServedVersion)
		}
		if v, ok := embedAttrString(sp.end, types.KeyModelKeyID); !ok || v != embedKeyID {
			t.Fatalf("end key-id attr = %q (ok %v), want %q", v, ok, embedKeyID)
		}
		if v, ok := embedAttrInt(sp.end, types.KeyUsageInput); !ok || v != 42 {
			t.Fatalf("end usage input = %d (ok %v), want 42", v, ok)
		}
		wantCost := float64(42) * p.Pricing.Input
		if v, ok := embedAttrFloat(sp.end, types.KeyCost); !ok || !costClose(v, wantCost) {
			t.Fatalf("end cost = %v (ok %v), want %v", v, ok, wantCost)
		}

		splitRec := &embedSpanRecorder{}
		split := &embedStub{profile: p, splitInto: 2, script: []embedStep{{resp: types.EmbedResponse{
			Vectors: embedVectors(2, embedDims),
			Usage:   servedUsage(42),
		}}}}
		splitCtx := types.WithTelemetry(embedTestCtx(t), splitRec)
		if _, err := embedChain(p, split)(splitCtx, twoTexts); err != nil {
			t.Fatalf("split embed: %v", err)
		}
		if split.sends != 2 {
			t.Fatalf("inner sends = %d, want the two sub-batches", split.sends)
		}
		if n := len(splitRec.spansNamed(gohan.SpanEmbeddings)); n != 1 {
			t.Fatalf("split embeddings spans = %d, want exactly one per wrapped call", n)
		}

		bareRec := &embedSpanRecorder{}
		bare := &embedStub{profile: p, script: []embedStep{{resp: types.EmbedResponse{Vectors: embedVectors(1, embedDims)}}}}
		bareCtx := types.WithTelemetry(embedTestCtx(t), bareRec)
		if _, err := bare.Embed(bareCtx, types.EmbedRequest{Texts: []string{"first"}}); err != nil {
			t.Fatalf("bare embed: %v", err)
		}
		if n := len(bareRec.spansNamed(gohan.SpanEmbeddings)); n != 0 {
			t.Fatalf("bare embeddings spans = %d, want none without middleware", n)
		}
	})

	t.Run("model.embed-cost-run-ledger", func(t *testing.T) {
		wantCost := float64(42) * p.Pricing.Input

		t.Run("success charges once", func(t *testing.T) {
			st := chains.NewLimitsState()
			urec := &embedUsageRecorder{}
			srec := &embedSpanRecorder{}
			emb := &embedStub{profile: p, script: []embedStep{{resp: types.EmbedResponse{
				Vectors: embedVectors(2, embedDims),
				Usage:   servedUsage(42),
			}}}}
			ctx := embedRunCtx(t, st, urec, srec)
			if _, err := embedChain(p, emb)(ctx, twoTexts); err != nil {
				t.Fatalf("embed: %v", err)
			}
			if emb.calls != 1 {
				t.Fatalf("embedder calls = %d, want one", emb.calls)
			}
			if !costClose(st.Cost(), wantCost) {
				t.Fatalf("ledger cost = %v, want %v", st.Cost(), wantCost)
			}
			if st.InputTokens() != 42 || st.Tokens() != 42 {
				t.Fatalf("ledger tokens = %d input, %d total, want 42 each", st.InputTokens(), st.Tokens())
			}
			if snap := st.Snapshot(); snap.InputTokens != 42 {
				t.Fatalf("snapshot input tokens = %d, want 42", snap.InputTokens)
			}
			recs := urec.snapshot()
			if len(recs) != 1 {
				t.Fatalf("settlement records = %d, want one", len(recs))
			}
			if !recs[0].Reported || recs[0].Usage.InputTokens != 42 || recs[0].Profile != p.Name {
				t.Fatalf("record 0 = %+v, want the reported 42-token usage for %q", recs[0], p.Name)
			}
			if !costClose(recs[0].Cost, wantCost) {
				t.Fatalf("record 0 cost = %v, want %v", recs[0].Cost, wantCost)
			}
			if recs[0].Usage.KeyID != "" {
				t.Fatalf("record 0 usage carries key id %q, want it dropped", recs[0].Usage.KeyID)
			}
			spans := srec.spansNamed(gohan.SpanEmbeddings)
			if len(spans) != 1 || spans[0].ends != 1 {
				t.Fatalf("embeddings spans = %d, want one closed span", len(spans))
			}
			if v, ok := embedAttrInt(spans[0].end, types.KeyUsageInput); !ok || v != 42 {
				t.Fatalf("end usage input = %d (ok %v), want 42", v, ok)
			}
			if v, ok := embedAttrFloat(spans[0].end, types.KeyCost); !ok || !costClose(v, wantCost) {
				t.Fatalf("end cost = %v (ok %v), want %v", v, ok, wantCost)
			}
		})

		t.Run("failure with completed usage charges once", func(t *testing.T) {
			st := chains.NewLimitsState()
			urec := &embedUsageRecorder{}
			srec := &embedSpanRecorder{}
			emb := &embedStub{profile: p, script: []embedStep{{resp: types.EmbedResponse{Usage: servedUsage(42)},
				err: &types.ModelError{Class: types.ClassTransient, Provider: p.Name, Err: errors.New("upstream reset")},
			}}}
			ctx := embedRunCtx(t, st, urec, srec)
			_, err := embedChain(p, emb)(ctx, types.EmbedRequest{Texts: []string{"first"}, Dimensions: embedDims})
			if err == nil {
				t.Fatal("embed = nil error, want the attempt failure")
			}
			if emb.calls != 1 {
				t.Fatalf("embedder calls = %d, want no replay once usage completed", emb.calls)
			}
			if !costClose(st.Cost(), wantCost) {
				t.Fatalf("ledger cost = %v, want %v charged on failure", st.Cost(), wantCost)
			}
			if st.InputTokens() != 42 {
				t.Fatalf("ledger input tokens = %d, want 42", st.InputTokens())
			}
			recs := urec.snapshot()
			if len(recs) != 1 || !recs[0].Reported {
				t.Fatalf("settlement records = %+v, want one reported settlement", recs)
			}
			spans := srec.spansNamed(gohan.SpanEmbeddings)
			if len(spans) != 1 || spans[0].ends != 1 {
				t.Fatalf("embeddings spans = %d, want one closed span", len(spans))
			}
			if v, ok := embedAttrInt(spans[0].end, types.KeyUsageInput); !ok || v != 42 {
				t.Fatalf("end usage input = %d (ok %v), want the completed 42", v, ok)
			}
		})

		t.Run("no run context charges nothing and still spans", func(t *testing.T) {
			st := chains.NewLimitsState()
			urec := &embedUsageRecorder{}
			srec := &embedSpanRecorder{}
			emb := &embedStub{profile: p, script: []embedStep{{resp: types.EmbedResponse{
				Vectors: embedVectors(1, embedDims),
				Usage:   servedUsage(42),
			}}}}
			ctx := types.WithTelemetry(chains.WithUsageRecorder(chains.WithLimitsState(embedTestCtx(t), st), urec), srec)
			if _, err := embedChain(p, emb)(ctx, types.EmbedRequest{Texts: []string{"first"}, Dimensions: embedDims}); err != nil {
				t.Fatalf("embed: %v", err)
			}
			if st.Cost() != 0 || st.InputTokens() != 0 {
				t.Fatalf("ledger charged %v cost, %d input tokens, want nothing without run info", st.Cost(), st.InputTokens())
			}
			if recs := urec.snapshot(); len(recs) != 0 {
				t.Fatalf("settlement records = %d, want none without run info", len(recs))
			}
			if n := len(srec.spansNamed(gohan.SpanEmbeddings)); n != 1 {
				t.Fatalf("embeddings spans = %d, want the span outside a run too", n)
			}
		})
	})

	t.Run("retry replays transient zero-usage failure", func(t *testing.T) {
		emb := &embedStub{profile: p, script: []embedStep{
			{err: &types.ModelError{Class: types.ClassTransient, Provider: p.Name, Err: errors.New("connect reset")}},
			{err: &types.ModelError{Class: types.ClassTransient, Provider: p.Name, Err: errors.New("connect reset")}},
			{resp: types.EmbedResponse{Vectors: embedVectors(2, embedDims), Usage: servedUsage(42)}},
		}}
		start := time.Now()
		resp, err := std.EmbedRetry()(emb.Embed)(embedTestCtx(t), twoTexts)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("embed after retries: %v", err)
		}
		if emb.calls != 3 {
			t.Fatalf("embedder calls = %d, want initial plus two replays", emb.calls)
		}
		if resp.Usage.InputTokens != 42 {
			t.Fatalf("usage input = %d, want the successful attempt's 42", resp.Usage.InputTokens)
		}
		if elapsed < 300*time.Millisecond {
			t.Fatalf("elapsed = %v, want the real 100ms plus 200ms waits", elapsed)
		}
	})

	t.Run("retry never replays completed usage", func(t *testing.T) {
		emb := &embedStub{profile: p, script: []embedStep{{resp: types.EmbedResponse{Usage: servedUsage(42)},
			err: &types.ModelError{Class: types.ClassTransient, Provider: p.Name, Err: errors.New("upstream reset")},
		}}}
		resp, err := std.EmbedRetry()(emb.Embed)(embedTestCtx(t), types.EmbedRequest{Texts: []string{"first"}, Dimensions: embedDims})
		if err == nil {
			t.Fatal("embed = nil error, want the attempt failure")
		}
		if emb.calls != 1 {
			t.Fatalf("embedder calls = %d, want no replay once usage completed", emb.calls)
		}
		if resp.Usage.InputTokens != 42 {
			t.Fatalf("usage input = %d, want the failed attempt's completed 42", resp.Usage.InputTokens)
		}
	})

	t.Run("retry never replays rate-limited failure", func(t *testing.T) {
		emb := &embedStub{profile: p, script: []embedStep{{err: &types.ModelError{
			Class: types.ClassRateLimited, Provider: p.Name, RetryAfter: 7 * time.Second, Err: errors.New("quota"),
		}}}}
		_, err := std.EmbedRetry()(emb.Embed)(embedTestCtx(t), types.EmbedRequest{Texts: []string{"first"}, Dimensions: embedDims})
		if err == nil {
			t.Fatal("embed = nil error, want the rate-limited failure")
		}
		if emb.calls != 1 {
			t.Fatalf("embedder calls = %d, want the rate limit to surface at once", emb.calls)
		}
	})
}
