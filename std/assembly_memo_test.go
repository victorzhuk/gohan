package std

import (
	"context"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/cache"
)

type memoBuildProvider struct {
	calls int
}

func (p *memoBuildProvider) Slot() types.ContextSlot { return types.SlotStatic }

func (p *memoBuildProvider) Provide(context.Context, types.RunInfo) ([]types.Block, error) {
	p.calls++
	return []types.Block{types.Text{Text: "static"}}, nil
}

type memoAttrSink struct {
	mu     sync.Mutex
	counts map[string]int64
	attrs  map[string][]types.Attr
}

func newMemoAttrSink() *memoAttrSink {
	return &memoAttrSink{counts: map[string]int64{}, attrs: map[string][]types.Attr{}}
}

func (s *memoAttrSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *memoAttrSink) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[name] += n
	s.attrs[name] = append(s.attrs[name], attrs...)
}

func (s *memoAttrSink) Record(context.Context, string, float64, ...types.Attr) {}

func (s *memoAttrSink) count(name string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[name]
}

func (s *memoAttrSink) attrValue(name, key string) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.attrs[name] {
		if a.Key == key {
			return a.Value, true
		}
	}
	return nil, false
}

func memoInput(system string, providers map[types.ContextSlot][]types.ContextProvider) types.AssembleInput {
	return types.AssembleInput{
		Run:       types.RunInfo{RunID: "r1", SessionID: "s1", Principal: types.Principal{Tenant: "t1", Subject: "u1"}},
		Profile:   types.ModelProfile{Name: "primary", Version: "v1"},
		System:    []types.Block{types.Text{Text: system}},
		Input:     []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}},
		Providers: providers,
	}
}

func memoProviders(p *memoBuildProvider) map[types.ContextSlot][]types.ContextProvider {
	return map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {p}}
}

func memoCtx(in types.AssembleInput, sink *memoAttrSink) context.Context {
	ctx := types.WithRunInfo(context.Background(), in.Run)
	if sink != nil {
		ctx = types.WithTelemetry(ctx, sink)
	}
	return ctx
}

func TestAssemblyMemoIsolation(t *testing.T) {
	t.Run("separate stores do not share entries", func(t *testing.T) {
		storeA := cache.NewStore()
		storeB := cache.NewStore()
		sink := newMemoAttrSink()
		in := memoInput("prompt", memoProviders(&memoBuildProvider{}))
		ctx := memoCtx(in, sink)
		pA := NewStablePrefix(WithCacheStore(storeA, cache.ScopeShared))
		pB := NewStablePrefix(WithCacheStore(storeB, cache.ScopeShared))

		first, err := pA.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(first); !ok || o.Hit {
			t.Fatalf("first outcome = %+v ok=%v, want miss", o, ok)
		}
		second, err := pB.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("second assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(second); !ok || o.Hit {
			t.Fatalf("second outcome = %+v ok=%v, want miss on the empty store", o, ok)
		}
		if got := sink.count("gohan.cache.miss"); got != 2 {
			t.Fatalf("miss count = %d, want 2", got)
		}
	})

	t.Run("store hits stay on their store and scope", func(t *testing.T) {
		sharedStore := cache.NewStore()
		otherStore := cache.NewStore()
		in := memoInput("prompt", nil)
		ctx := memoCtx(in, nil)
		shared := NewStablePrefix(WithCacheStore(sharedStore, cache.ScopeShared))
		perUser := NewStablePrefix(WithCacheStore(sharedStore, cache.ScopeUser))
		other := NewStablePrefix(WithCacheStore(otherStore, cache.ScopeShared))

		if _, err := shared.Assemble(ctx, in); err != nil {
			t.Fatalf("seed assemble: %v", err)
		}
		shared.CommitPrefixCache(ctx)
		hit, err := shared.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("hit assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(hit); !ok || !o.Hit {
			t.Fatalf("shared outcome = %+v ok=%v, want hit", o, ok)
		}
		for name, p := range map[string]StablePrefix{"scope": perUser, "store": other} {
			got, err := p.Assemble(ctx, in)
			if err != nil {
				t.Fatalf("%s assemble: %v", name, err)
			}
			if o, ok := chains.OutcomeOf(got); !ok || o.Hit {
				t.Fatalf("%s outcome = %+v ok=%v, want miss", name, o, ok)
			}
		}
	})

	t.Run("version identity invalidates the memo", func(t *testing.T) {
		p := NewStablePrefix()
		prov := &memoBuildProvider{}
		in := memoInput("prompt", memoProviders(prov))
		ctx := context.Background()

		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		in.Run.PromptVersion = "v2"
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("prompt version assemble: %v", err)
		}
		if prov.calls != 2 {
			t.Fatalf("provider calls = %d, want rebuild after prompt version change", prov.calls)
		}
		in.Profile.Version = "v2"
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("profile version assemble: %v", err)
		}
		if prov.calls != 3 {
			t.Fatalf("provider calls = %d, want rebuild after profile version change", prov.calls)
		}
	})

	t.Run("operator turn prompt invalidates the memo", func(t *testing.T) {
		prov := &memoBuildProvider{}
		in := memoInput("prompt", memoProviders(prov))
		ctx := context.Background()
		first := NewStablePrefix(WithOperatorTurnPrompt("fence one"))
		second := NewStablePrefix(WithOperatorTurnPrompt("fence two"))

		if _, err := first.Assemble(ctx, in); err != nil {
			t.Fatalf("first assemble: %v", err)
		}
		if _, err := second.Assemble(ctx, in); err != nil {
			t.Fatalf("second assemble: %v", err)
		}
		if prov.calls != 2 {
			t.Fatalf("provider calls = %d, want rebuild for the other operator prompt", prov.calls)
		}
	})

	t.Run("uncommitted miss is never served as a hit", func(t *testing.T) {
		store := cache.NewStore()
		sink := newMemoAttrSink()
		prov := &memoBuildProvider{}
		in := memoInput("prompt", memoProviders(prov))
		ctx := memoCtx(in, sink)
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))

		for i := range 2 {
			got, err := p.Assemble(ctx, in)
			if err != nil {
				t.Fatalf("assemble %d: %v", i, err)
			}
			if o, ok := chains.OutcomeOf(got); !ok || o.Hit {
				t.Fatalf("assemble %d outcome = %+v ok=%v, want miss", i, o, ok)
			}
		}
		if prov.calls != 2 {
			t.Fatalf("provider calls = %d, want 2 uncommitted rebuilds", prov.calls)
		}
		p.DropPrefixCache(ctx)
		p.CommitPrefixCache(ctx)
		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("assemble after drop: %v", err)
		}
		if prov.calls != 3 {
			t.Fatalf("provider calls = %d, want rebuild after the drop", prov.calls)
		}
		p.CommitPrefixCache(ctx)
		hit, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("assemble after commit: %v", err)
		}
		if o, ok := chains.OutcomeOf(hit); !ok || !o.Hit {
			t.Fatalf("committed outcome = %+v ok=%v, want hit", o, ok)
		}
		builds := prov.calls
		again, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("memoized hit assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(again); !ok || !o.Hit {
			t.Fatalf("memoized hit outcome = %+v ok=%v, want hit", o, ok)
		}
		if prov.calls != builds {
			t.Fatalf("provider calls = %d, want %d on a memoized hit", prov.calls, builds)
		}
	})

	t.Run("unkeyable request stays unmarked and misses", func(t *testing.T) {
		sink := newMemoAttrSink()
		p := NewStablePrefix(WithCacheStore(cache.NewStore(), cache.ScopeShared))
		in := memoInput("prompt", nil)
		in.Run.Principal = types.Principal{}
		ctx := memoCtx(in, sink)
		for i := range 2 {
			got, err := p.Assemble(ctx, in)
			if err != nil {
				t.Fatalf("assemble %d: %v", i, err)
			}
			if o, ok := chains.OutcomeOf(got); ok {
				t.Fatalf("assemble %d carried outcome %+v, want unmarked", i, o)
			}
		}
		if got := sink.count("gohan.cache.miss"); got != 2 {
			t.Fatalf("miss count = %d, want 2", got)
		}
		if got := sink.count("gohan.cache.hit"); got != 0 {
			t.Fatalf("hit count = %d, want 0", got)
		}
	})

	t.Run("hit carries the served profile version", func(t *testing.T) {
		store := cache.NewStore()
		sink := newMemoAttrSink()
		in := memoInput("prompt", nil)
		in.Profile.Version = "profile-v7"
		ctx := memoCtx(in, sink)
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))

		if _, err := p.Assemble(ctx, in); err != nil {
			t.Fatalf("seed assemble: %v", err)
		}
		p.CommitPrefixCache(ctx)
		hit, err := p.Assemble(ctx, in)
		if err != nil {
			t.Fatalf("hit assemble: %v", err)
		}
		if o, ok := chains.OutcomeOf(hit); !ok || !o.Hit {
			t.Fatalf("outcome = %+v ok=%v, want hit", o, ok)
		}
		value, ok := sink.attrValue("gohan.cache.hit", "version")
		if !ok || value != "profile-v7" {
			t.Fatalf("gohan.cache.hit version attr = %v ok=%v, want profile-v7", value, ok)
		}
	})
}

func TestAssemblyMemoStoreRecheck(t *testing.T) {
	t.Run("capacity one eviction rebuilds on the same instance", func(t *testing.T) {
		store := cache.NewStore(cache.WithStoreCapacity(1))
		prov := &memoBuildProvider{}
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		pB := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		inA := memoInput("prompt A", memoProviders(prov))
		ctxA := memoCtx(inA, nil)
		inB := memoInput("prompt B", memoProviders(prov))
		ctxB := memoCtx(inB, nil)

		if _, err := p.Assemble(ctxA, inA); err != nil {
			t.Fatalf("seed A: %v", err)
		}
		p.CommitPrefixCache(ctxA)
		hitA, err := p.Assemble(ctxA, inA)
		if err != nil {
			t.Fatalf("hit A: %v", err)
		}
		if o, ok := chains.OutcomeOf(hitA); !ok || !o.Hit {
			t.Fatalf("A outcome = %+v ok=%v, want hit", o, ok)
		}

		if _, err := pB.Assemble(ctxB, inB); err != nil {
			t.Fatalf("seed B: %v", err)
		}
		pB.CommitPrefixCache(ctxB)

		builds := prov.calls
		rebuilt, err := p.Assemble(ctxA, inA)
		if err != nil {
			t.Fatalf("rebuilt A: %v", err)
		}
		if o, ok := chains.OutcomeOf(rebuilt); !ok || o.Hit {
			t.Fatalf("rebuilt outcome = %+v ok=%v, want miss after eviction", o, ok)
		}
		if prov.calls != builds+1 {
			t.Fatalf("provider calls = %d, want %d after eviction", prov.calls, builds+1)
		}
		p.DropPrefixCache(ctxA)
	})

	t.Run("memo hit touches the stored entry", func(t *testing.T) {
		store := cache.NewStore(cache.WithStoreCapacity(2))
		p := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		pB := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		inA := memoInput("prompt A", nil)
		inB := memoInput("prompt B", nil)
		inC := memoInput("prompt C", nil)
		ctxA := memoCtx(inA, nil)
		ctxB := memoCtx(inB, nil)
		ctxC := memoCtx(inC, nil)

		if _, err := p.Assemble(ctxA, inA); err != nil {
			t.Fatalf("seed A: %v", err)
		}
		p.CommitPrefixCache(ctxA)
		if _, err := p.Assemble(ctxA, inA); err != nil {
			t.Fatalf("memoize A: %v", err)
		}
		if _, err := pB.Assemble(ctxB, inB); err != nil {
			t.Fatalf("seed B: %v", err)
		}
		pB.CommitPrefixCache(ctxB)
		if _, err := p.Assemble(ctxA, inA); err != nil {
			t.Fatalf("touch A: %v", err)
		}
		if _, err := pB.Assemble(ctxC, inC); err != nil {
			t.Fatalf("seed C: %v", err)
		}
		pB.CommitPrefixCache(ctxC)

		check := NewStablePrefix(WithCacheStore(store, cache.ScopeShared))
		probe := memoInput("prompt A", nil)
		got, err := check.Assemble(memoCtx(probe, nil), probe)
		if err != nil {
			t.Fatalf("probe A: %v", err)
		}
		if o, ok := chains.OutcomeOf(got); !ok || !o.Hit {
			t.Fatalf("A outcome = %+v ok=%v, want hit after LRU touch", o, ok)
		}
	})
}
