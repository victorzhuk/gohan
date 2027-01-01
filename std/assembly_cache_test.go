package std

import (
	"context"
	jsonv2 "encoding/json/v2"
	"strings"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/cache"
	"github.com/victorzhuk/gohan/std/tokens"
)

type countingSink struct {
	mu     sync.Mutex
	counts map[string]int64
}

func newCountingSink() *countingSink {
	return &countingSink{counts: map[string]int64{}}
}

func (s *countingSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *countingSink) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[name] += n
}

func (s *countingSink) Record(context.Context, string, float64, ...types.Attr) {}

type buildCounter struct {
	calls int
}

func (p *buildCounter) Slot() types.ContextSlot { return types.SlotStatic }

func (p *buildCounter) Provide(_ context.Context, _ types.RunInfo) ([]types.Block, error) {
	p.calls++
	return []types.Block{types.Text{Text: "static"}}, nil
}

func cacheInput(system string, providers map[types.ContextSlot][]types.ContextProvider) types.AssembleInput {
	return types.AssembleInput{
		Run:       types.RunInfo{SessionID: "s1", RunID: "r1", Principal: types.Principal{Tenant: "t1", Subject: "u1"}},
		Profile:   types.ModelProfile{Name: "primary", Version: "v1"},
		System:    []types.Block{types.Text{Text: system}},
		Input:     []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}},
		Providers: providers,
	}
}

func freshCacheInput(system string, providers map[types.ContextSlot][]types.ContextProvider) types.AssembleInput {
	in := cacheInput(system, providers)
	in.System = append([]types.Block(nil), in.System...)
	in.Input = append([]types.Message(nil), in.Input...)
	return in
}

func cacheCtx(t *testing.T, sink *countingSink) context.Context {
	t.Helper()
	ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"})
	if sink != nil {
		ctx = types.WithTelemetry(ctx, sink)
	}
	return ctx
}

func marshalReq(t *testing.T, req types.ModelRequest) string {
	t.Helper()
	wire := req
	extra := make(map[string]any, len(req.Options.Extra))
	for k, v := range req.Options.Extra {
		if k == chains.ExtraKey {
			continue
		}
		extra[k] = v
	}
	wire.Options.Extra = extra
	// Marshal through the frozen ModelRequest codec (encoding/json/v2),
	// the same path cassette.go hashes: it strips Verify, which has no
	// wire form.
	raw, err := jsonv2.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	return string(raw)
}

func TestPrefixCache(t *testing.T) {
	t.Run("cache.key-includes-manifest", func(t *testing.T) {
		store := cache.NewStore()
		sink := newCountingSink()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		ctx := cacheCtx(t, sink)

		if _, err := p.Assemble(ctx, cacheInput("prompt A", nil)); err != nil {
			t.Fatalf("assemble A: %v", err)
		}
		if got := sink.counts["gohan.cache.miss"]; got != 1 {
			t.Fatalf("miss count = %d, want 1 after the first assembly", got)
		}
		if _, err := p.Assemble(ctx, cacheInput("prompt B", nil)); err != nil {
			t.Fatalf("assemble B: %v", err)
		}
		if got := sink.counts["gohan.cache.miss"]; got != 2 {
			t.Fatalf("miss count = %d, want 2 after the changed prompt set", got)
		}
		if got := sink.counts["gohan.cache.hit"]; got != 0 {
			t.Fatalf("hit count = %d, want 0 across different manifests", got)
		}
	})

	t.Run("cache.prefix-miss-repopulates", func(t *testing.T) {
		store := cache.NewStore()
		counter := &buildCounter{}
		providers := map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {counter}}
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		in := cacheInput("prompt A", providers)
		ctx := types.WithRunInfo(cacheCtx(t, nil), in.Run)

		first, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		p.CommitPrefixCache(ctx)
		second, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("second assemble: %v", err)
		}
		if counter.calls != 1 {
			t.Fatalf("provider calls = %d, want 1 assembly for the key", counter.calls)
		}
		if marshalReq(t, first) != marshalReq(t, second) {
			t.Fatal("served prefix differs between the two calls")
		}
	})

	t.Run("cache.prefix-hit", func(t *testing.T) {
		store := cache.NewStore()
		counter := &buildCounter{}
		providers := func() map[types.ContextSlot][]types.ContextProvider {
			return map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {counter}}
		}
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		ctx := types.WithRunInfo(cacheCtx(t, nil), cacheInput("prompt A", nil).Run)

		first, err := p.Assemble(ctx, freshCacheInput("prompt A", providers()))
		if err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		// Clean settle: the miss write is pending until the run commits it.
		p.CommitPrefixCache(ctx)
		// A different input evicts the single-slot memo, so the repeat
		// falls through to the content-keyed store.
		if _, err := p.Assemble(ctx, cacheInput("prompt B", nil)); err != nil {
			t.Fatalf("evicting assemble: %v", err)
		}
		repeat, err := p.Assemble(ctx, freshCacheInput("prompt A", providers()))
		if err != nil {
			t.Fatalf("repeat assemble: %v", err)
		}
		o, ok := chains.OutcomeOf(repeat)
		if !ok || !o.Hit {
			t.Fatalf("outcome = %+v ok=%v, want a hit mark", o, ok)
		}
		mark, ok := chains.OutcomeOf(first)
		if !ok || mark.Hit {
			t.Fatalf("first outcome = %+v ok=%v, want a write mark", mark, ok)
		}
		firstWire := marshalReq(t, first)
		repeatWire := marshalReq(t, repeat)
		if repeatWire != firstWire {
			t.Fatal("stored prefix is not byte-identical to the first assembly")
		}
	})

	t.Run("usage marks report write on a miss and cached read on a hit", func(t *testing.T) {
		store := cache.NewStore()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		ctx := types.WithRunInfo(cacheCtx(t, nil), cacheInput("prompt A", nil).Run)

		miss, err := p.Assemble(ctx, cacheInput("prompt A", nil))
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		o, ok := chains.OutcomeOf(miss)
		if !ok || o.Hit || o.Tokens <= 0 {
			t.Fatalf("miss outcome = %+v ok=%v, want a write mark with tokens", o, ok)
		}
		if miss.Options.MaxTokens != 0 {
			t.Fatalf("assembled options drifted: %+v", miss.Options)
		}

		// Clean settle: the miss write publishes here, so the cached read
		// consults the store.
		p.CommitPrefixCache(ctx)
		hit, err := p.Assemble(ctx, cacheInput("prompt A", nil))
		if err != nil {
			t.Fatalf("repeat assemble: %v", err)
		}
		o, ok = chains.OutcomeOf(hit)
		if !ok || !o.Hit || o.Tokens <= 0 {
			t.Fatalf("hit outcome = %+v ok=%v, want a hit mark with tokens", o, ok)
		}
	})

	t.Run("cache.prefix-suffix-excluded", func(t *testing.T) {
		store := cache.NewStore()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		providers := map[types.ContextSlot][]types.ContextProvider{
			types.SlotTurn: {fixedProvider{slot: types.SlotTurn, blocks: []types.Block{types.Text{Text: strings.Repeat("turn ", 64)}}}},
		}
		in := cacheInput("prompt A", providers)
		in.History = []types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: strings.Repeat("history ", 64)}}}}
		in.Input = []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: strings.Repeat("input ", 64)}}}}
		ctx := types.WithRunInfo(cacheCtx(t, nil), in.Run)

		miss, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		o, ok := chains.OutcomeOf(miss)
		if !ok || o.Hit {
			t.Fatalf("miss outcome = %+v ok=%v, want a write mark", o, ok)
		}
		want := tokens.Heuristic.Estimate(types.ModelRequest{System: miss.System, Tools: miss.Tools}, in.Profile.Caps)
		if o.Tokens != want {
			t.Fatalf("cached-prefix tokens = %d, want %d excluding history, turn and input", o.Tokens, want)
		}
		if full := tokens.Heuristic.Estimate(miss, in.Profile.Caps); full <= want {
			t.Fatalf("full estimate = %d, want greater than cached prefix %d", full, want)
		}

		p.CommitPrefixCache(ctx)
		hit, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("hit assemble: %v", err)
		}
		oh, ok := chains.OutcomeOf(hit)
		if !ok || !oh.Hit {
			t.Fatalf("hit outcome = %+v ok=%v, want a hit mark", oh, ok)
		}
		if oh.Tokens != want {
			t.Fatalf("hit cached-prefix tokens = %d, want %d", oh.Tokens, want)
		}
	})

	t.Run("zero value assembles without consulting a store", func(t *testing.T) {
		sink := newCountingSink()
		ctx := cacheCtx(t, sink)
		in := cacheInput("prompt A", nil)

		if _, err := (StablePrefix{}).Assemble(ctx, in); err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		if _, err := (StablePrefix{}).Assemble(ctx, in); err != nil {
			t.Fatalf("second assemble: %v", err)
		}
		if len(sink.counts) != 0 {
			t.Fatalf("counts = %v, want no cache metrics without a store", sink.counts)
		}
	})

	t.Run("cache.hit-miss-metrics", func(t *testing.T) {
		store := cache.NewStore()
		sink := newCountingSink()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		in := cacheInput("prompt A", nil)
		ctx := types.WithRunInfo(cacheCtx(t, sink), in.Run)

		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		p.CommitPrefixCache(ctx)
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("second assemble: %v", err)
		}
		if got := sink.counts["gohan.cache.miss"]; got != 1 {
			t.Fatalf("gohan.cache.miss = %d, want 1", got)
		}
		if got := sink.counts["gohan.cache.hit"]; got != 1 {
			t.Fatalf("gohan.cache.hit = %d, want 1", got)
		}
	})

	t.Run("prefix memo tracks prompt identity and flags snapshot", func(t *testing.T) {
		prov := &buildCounter{}
		in := cacheInput("prompt A", map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {prov}})
		p := NewStablePrefix()
		ctx := context.Background()

		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		in.Run.PromptName = "other-prompt"
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("prompt name assemble: %v", err)
		}
		in.Run.DefinitionVersion = "v2"
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("definition version assemble: %v", err)
		}
		in.Run.Flags = map[string]any{"checkout": true}
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("flags assemble: %v", err)
		}
		in.Run.Flags = map[string]any{"checkout": true}
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("replacement flags assemble: %v", err)
		}
		if prov.calls != 5 {
			t.Fatalf("provider calls = %d, want 5 rebuilds for changed prompt identity and flags", prov.calls)
		}
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("memoized assemble: %v", err)
		}
		if prov.calls != 5 {
			t.Fatalf("provider calls = %d, want memo hit for unchanged input", prov.calls)
		}
	})

	t.Run("missing run id misses without write mark", func(t *testing.T) {
		store := cache.NewStore()
		sink := newCountingSink()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		input := func() types.AssembleInput {
			in := freshCacheInput("prompt A", nil)
			in.Run.RunID = ""
			return in
		}

		firstIn := input()
		ctx := types.WithRunInfo(cacheCtx(t, sink), firstIn.Run)
		first, err := p.Assemble(ctx, firstIn)
		if err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(first); ok {
			t.Fatalf("first outcome = %+v, want unmarked request without a run id", o)
		}
		p.CommitPrefixCache(ctx)
		repeat, err := p.Assemble(ctx, input())
		if err != nil {
			t.Fatalf("repeat assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(repeat); ok {
			t.Fatalf("repeat outcome = %+v, want unmarked request without a run id", o)
		}
		if got := sink.counts["gohan.cache.miss"]; got != 2 {
			t.Fatalf("gohan.cache.miss = %d, want 2", got)
		}
		if got := sink.counts["gohan.cache.hit"]; got != 0 {
			t.Fatalf("gohan.cache.hit = %d, want 0", got)
		}
	})

	t.Run("missing run id still reads committed entries", func(t *testing.T) {
		store := cache.NewStore()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		seed := freshCacheInput("prompt A", nil)
		seedCtx := types.WithRunInfo(cacheCtx(t, nil), seed.Run)
		if _, err := p.Assemble(seedCtx, seed); err != nil {
			t.Fatalf("seed assemble: %v", err)
		}
		p.CommitPrefixCache(seedCtx)

		reader := freshCacheInput("prompt A", nil)
		reader.Run.RunID = ""
		readerCtx := types.WithRunInfo(cacheCtx(t, nil), reader.Run)
		hit, err := p.Assemble(readerCtx, reader)
		if err != nil {
			t.Fatalf("reader assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(hit); !ok || !o.Hit {
			t.Fatalf("reader outcome = %+v ok=%v, want hit from the committed entry", o, ok)
		}
	})

	t.Run("pending entries isolate tenants sharing a run id", func(t *testing.T) {
		store := cache.NewStore()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		input := func(tenant, subject string) types.AssembleInput {
			in := freshCacheInput("prompt A", nil)
			in.Run.RunID = "shared-run"
			in.Run.Principal = types.Principal{Tenant: tenant, Subject: subject}
			return in
		}
		tenantA := input("t1", "u1")
		tenantB := input("t2", "u2")
		ctxA := types.WithRunInfo(cacheCtx(t, nil), tenantA.Run)
		ctxB := types.WithRunInfo(cacheCtx(t, nil), tenantB.Run)

		if _, err := p.Assemble(ctxA, tenantA); err != nil {
			t.Fatalf("assemble tenant A: %v", err)
		}
		if _, err := p.Assemble(ctxB, tenantB); err != nil {
			t.Fatalf("assemble tenant B: %v", err)
		}
		p.CommitPrefixCache(ctxA)

		other, err := p.Assemble(ctxB, input("t2", "u2"))
		if err != nil {
			t.Fatalf("assemble tenant B after A commit: %v", err)
		}
		if o, ok := chains.OutcomeOf(other); !ok || o.Hit {
			t.Fatalf("tenant B outcome = %+v ok=%v, want miss until its own commit", o, ok)
		}
		own, err := p.Assemble(ctxA, input("t1", "u1"))
		if err != nil {
			t.Fatalf("assemble tenant A after commit: %v", err)
		}
		if o, ok := chains.OutcomeOf(own); !ok || !o.Hit {
			t.Fatalf("tenant A outcome = %+v ok=%v, want hit after its commit", o, ok)
		}
		p.CommitPrefixCache(ctxB)
		published, err := p.Assemble(ctxB, input("t2", "u2"))
		if err != nil {
			t.Fatalf("assemble tenant B after commit: %v", err)
		}
		if o, ok := chains.OutcomeOf(published); !ok || !o.Hit {
			t.Fatalf("tenant B outcome = %+v ok=%v, want hit after its commit", o, ok)
		}
	})

	t.Run("store hit takes the reader cost tags", func(t *testing.T) {
		store := cache.NewStore()
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		writer := freshCacheInput("prompt A", nil)
		writer.Run.CostTags = types.CostTags{Feature: "writer", Environment: "prod", CostCenter: "cc1"}
		writerCtx := types.WithRunInfo(cacheCtx(t, nil), writer.Run)
		written, err := p.Assemble(writerCtx, writer)
		if err != nil {
			t.Fatalf("writer assemble: %v", err)
		}
		p.CommitPrefixCache(writerCtx)

		reader := freshCacheInput("prompt A", nil)
		reader.Run.CostTags = types.CostTags{Feature: "reader", Environment: "staging", CostCenter: "cc2"}
		readerCtx := types.WithRunInfo(cacheCtx(t, nil), reader.Run)
		hit, err := p.Assemble(readerCtx, reader)
		if err != nil {
			t.Fatalf("reader assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(hit); !ok || !o.Hit {
			t.Fatalf("reader outcome = %+v ok=%v, want hit", o, ok)
		}
		if hit.Metadata.CostTags != reader.Run.CostTags {
			t.Fatalf("hit cost tags = %+v, want %+v", hit.Metadata.CostTags, reader.Run.CostTags)
		}
		strippedWriter, strippedHit := written, hit
		strippedWriter.Metadata = types.RequestMetadata{}
		strippedHit.Metadata = types.RequestMetadata{}
		if marshalReq(t, strippedWriter) != marshalReq(t, strippedHit) {
			t.Fatal("hit content differs from the stored prefix")
		}
	})
}

func TestPrefixCacheSettlement(t *testing.T) {
	providers := func(counter *buildCounter) map[types.ContextSlot][]types.ContextProvider {
		return map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {counter}}
	}

	t.Run("pending entry publishes on commit only", func(t *testing.T) {
		store := cache.NewStore()
		counter := &buildCounter{}
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		in := cacheInput("prompt A", providers(counter))
		runCtx := types.WithRunInfo(cacheCtx(t, nil), in.Run)

		// All inputs stay alive, so the pointer memo never collapses two
		// assembles into one and every store consult is deliberate.
		inputs := make([]types.AssembleInput, 3)
		for i := range inputs {
			inputs[i] = freshCacheInput("prompt A", providers(counter))
		}

		if _, err := p.Assemble(runCtx, inputs[0]); err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		if _, err := p.Assemble(runCtx, inputs[1]); err != nil {
			t.Fatalf("uncommitted assemble: %v", err)
		}
		if counter.calls != 2 {
			t.Fatalf("provider calls = %d, want 2 rebuilds before the commit", counter.calls)
		}
		p.CommitPrefixCache(runCtx)
		third, err := p.Assemble(runCtx, inputs[2])
		if err != nil {
			t.Fatalf("committed assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(third); !ok || !o.Hit {
			t.Fatalf("outcome = %+v ok=%v, want a hit mark after the commit", o, ok)
		}
	})

	t.Run("dropped run leaves no entry", func(t *testing.T) {
		store := cache.NewStore()
		counter := &buildCounter{}
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		in := cacheInput("prompt A", providers(counter))
		runCtx := types.WithRunInfo(cacheCtx(t, nil), in.Run)

		first, second := freshCacheInput("prompt A", providers(counter)), freshCacheInput("prompt A", providers(counter))
		if _, err := p.Assemble(runCtx, first); err != nil {
			t.Fatalf("assemble: %v", err)
		}
		p.DropPrefixCache(runCtx)
		repeat, err := p.Assemble(runCtx, second)
		if err != nil {
			t.Fatalf("repeat assemble: %v", err)
		}
		if counter.calls != 2 {
			t.Fatalf("provider calls = %d, want a rebuild after the drop", counter.calls)
		}
		if o, ok := chains.OutcomeOf(repeat); !ok || o.Hit {
			t.Fatalf("outcome = %+v ok=%v, want a miss after the drop", o, ok)
		}
	})

	t.Run("prompt version changes the key", func(t *testing.T) {
		store := cache.NewStore()
		counter := &buildCounter{}
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))

		v1 := freshCacheInput("prompt A", providers(counter))
		v1.Run.PromptVersion = "v1"
		ctxV1 := types.WithRunInfo(cacheCtx(t, nil), v1.Run)
		if _, err := p.Assemble(ctxV1, v1); err != nil {
			t.Fatalf("assemble v1: %v", err)
		}
		p.CommitPrefixCache(ctxV1)

		v2 := freshCacheInput("prompt A", providers(counter))
		v2.Run.PromptVersion = "v2"
		ctxV2 := types.WithRunInfo(cacheCtx(t, nil), v2.Run)
		second, err := p.Assemble(ctxV2, v2)
		if err != nil {
			t.Fatalf("assemble v2: %v", err)
		}
		if counter.calls != 2 {
			t.Fatalf("provider calls = %d, want v2 to rebuild instead of serving v1's entry", counter.calls)
		}
		if o, ok := chains.OutcomeOf(second); !ok || o.Hit {
			t.Fatalf("outcome = %+v ok=%v, want a miss for the changed prompt version", o, ok)
		}
	})
}
