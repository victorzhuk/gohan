package std

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"unsafe"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/cache"
	"github.com/victorzhuk/gohan/std/tokens"
)

// AssembleInput carries everything one StablePrefix assembly reads. It
// mirrors the assembly contract: the providers map is keyed by slot and the
// history arrives already loaded, so assembly itself never touches a store.
type AssembleInput = types.AssembleInput

// StablePrefix assembles a request whose byte prefix up to the last
// CacheBreak is identical across runs that differ only after the boundary:
// no timestamps, run IDs or random values precede it, and tools are emitted
// sorted by name.
//
// A StablePrefix built through NewStablePrefix consults the content-keyed
// store the caller supplied: the pointer memo below stays the filter-free
// fast path, and a memo miss falls through to cache.Key. A hit returns the
// stored prefix without serving the freshly built one; a repopulating miss
// records the built prefix as the run's pending write, which publishes only
// through CommitPrefixCache at the run's clean settle, so an Uncertain run,
// a guard block, a refusal or a max_tokens finish never leaves an entry.
// The zero value carries no store or memo and assembles every call.
type StablePrefix struct {
	store        *cache.Store
	scope        cache.Scope
	operatorTurn string
	pending      *prefixPending
	memo         *prefixMemo
}

// PrefixOption adjusts a StablePrefix at construction.
type PrefixOption func(*StablePrefix)

// WithOperatorTurnPrompt sets the PromptSet.OperatorTurn string the
// assembler wraps operator-origin history turns with. An empty string
// disables the projection.
func WithOperatorTurnPrompt(s string) PrefixOption {
	return func(p *StablePrefix) { p.operatorTurn = s }
}

// WithCacheStore wires the exact-match store a lookup consults on a memo
// miss. The scope class is the one the cache step declares for its entries;
// an undeclared scope is shared across the tenant's principals.
func WithCacheStore(s *cache.Store, scope cache.Scope) PrefixOption {
	return func(p *StablePrefix) {
		p.store = s
		if scope == "" {
			scope = cache.ScopeShared
		}
		p.scope = scope
		p.pending = &prefixPending{runs: make(map[string]map[string]pendingEntry)}
	}
}

// NewStablePrefix returns an assembler configured by the options.
func NewStablePrefix(opts ...PrefixOption) StablePrefix {
	p := StablePrefix{memo: &prefixMemo{}}
	for _, opt := range opts {
		opt(&p)
	}
	return p
}

// The prefix memo holds the last assembled request for a filter-free input.
// The key captures the input's identity: slice backing pointers and lengths,
// the provider map identity, and the scalar and string values the providers
// observe. Inputs that are equal but freshly allocated simply rebuild; only
// identical inputs hit. A hit therefore requires the caller's slices and the
// provider map to be unchanged since the miss, so a caller must treat the
// assembled request and its inputs as read-only for the run's life. A
// non-nil filter never consults or updates the memo: a Go func value exposes
// no identity (reflect's Pointer and UnsafePointer both return the code
// pointer for kind Func), so no filter key can be sound.
//
// A store-backed entry holds only the content key and re-reads the store
// before serving: an evicted entry rebuilds, and a hit touches the store's
// LRU order. The request itself is never retained there because the store
// is the only source a store-backed hit serves from.
type prefixMemo struct {
	mu       sync.Mutex
	key      prefixKey
	have     bool
	req      types.ModelRequest
	storeKey string
}

func (m *prefixMemo) get(key prefixKey) (types.ModelRequest, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.have && m.key == key {
		return m.req, m.storeKey, true
	}
	return types.ModelRequest{}, "", false
}

func (m *prefixMemo) put(key prefixKey, req types.ModelRequest) {
	m.mu.Lock()
	m.key = key
	m.req = req
	m.storeKey = ""
	m.have = true
	m.mu.Unlock()
}

func (m *prefixMemo) putStore(key prefixKey, storeKey string) {
	m.mu.Lock()
	m.key = key
	m.req = types.ModelRequest{}
	m.storeKey = storeKey
	m.have = true
	m.mu.Unlock()
}

type sliceID struct {
	ptr unsafe.Pointer
	n   int
}

type prefixKey struct {
	providers     unsafe.Pointer
	tools         sliceID
	system        sliceID
	history       sliceID
	input         sliceID
	flow          string
	sessionID     string
	runID         string
	rootRunID     string
	parentID      string
	depth         int
	turn          int
	subject       string
	tenant        string
	scopes        sliceID
	latency       types.LatencyClass
	feature       string
	cluster       string
	costCtr       string
	residency     string
	releaseID     string
	variant       string
	mode          types.RunMode
	store         *cache.Store
	scope         cache.Scope
	promptVersion string
	promptName    string
	definitionVer string
	profileVer    string
	operatorTurn  string
	flags         unsafe.Pointer
}

func (p StablePrefix) prefixID(in AssembleInput) prefixKey {
	ri := in.Run
	return prefixKey{
		providers:     reflect.ValueOf(in.Providers).UnsafePointer(),
		tools:         sliceID{unsafe.Pointer(unsafe.SliceData(in.Tools)), len(in.Tools)},
		system:        sliceID{unsafe.Pointer(unsafe.SliceData(in.System)), len(in.System)},
		history:       sliceID{unsafe.Pointer(unsafe.SliceData(in.History)), len(in.History)},
		input:         sliceID{unsafe.Pointer(unsafe.SliceData(in.Input)), len(in.Input)},
		flow:          ri.Flow,
		sessionID:     ri.SessionID,
		runID:         ri.RunID,
		rootRunID:     ri.RootRunID,
		parentID:      ri.ParentRunID,
		depth:         ri.Depth,
		turn:          ri.Turn,
		subject:       ri.Principal.Subject,
		tenant:        ri.Principal.Tenant,
		scopes:        sliceID{unsafe.Pointer(unsafe.SliceData(ri.Principal.Scopes)), len(ri.Principal.Scopes)},
		latency:       ri.LatencyClass,
		feature:       ri.CostTags.Feature,
		cluster:       ri.CostTags.Environment,
		costCtr:       ri.CostTags.CostCenter,
		residency:     ri.Residency,
		releaseID:     ri.ReleaseID,
		variant:       ri.Variant,
		mode:          ri.Mode,
		store:         p.store,
		scope:         p.scope,
		promptVersion: ri.PromptVersion,
		promptName:    ri.PromptName,
		definitionVer: ri.DefinitionVersion,
		profileVer:    in.Profile.Version,
		operatorTurn:  p.operatorTurn,
		flags:         reflect.ValueOf(ri.Flags).UnsafePointer(),
	}
}

// Assemble builds the request in the canonical order: system instruction,
// tool specs sorted by name, static providers, a CacheBreak, session
// providers, a second CacheBreak, history, turn providers, new input.
//
// With a store wired, a filter-free assembly re-reads the store for a
// memoized entry and falls through to cache.Key on a miss. A hit serves the
// stored prefix and fills Usage.CachedInputTokens through the request mark; a
// repopulating miss records the built prefix for CommitPrefixCache and marks
// Usage.CacheWriteTokens. The cache computes no cost.
func (p StablePrefix) Assemble(ctx context.Context, in AssembleInput) (types.ModelRequest, error) {
	if p.operatorTurn != "" {
		in.History = gohan.ProjectOperatorTurns(in.History, p.operatorTurn)
	}
	if in.Filter != nil {
		return build(ctx, in)
	}
	if p.store == nil {
		if p.memo == nil {
			return build(ctx, in)
		}
		key := p.prefixID(in)
		if req, _, ok := p.memo.get(key); ok {
			return req, nil
		}
		req, err := build(ctx, in)
		if err != nil {
			return types.ModelRequest{}, err
		}
		p.memo.put(key, req)
		return req, nil
	}
	key := p.prefixID(in)
	if _, storeKey, ok := p.memo.get(key); ok {
		if stored, hit := p.store.Get(storeKey); hit {
			return p.serve(ctx, in, stored, true, in.Profile.Version), nil
		}
	}
	req, err := build(ctx, in)
	if err != nil {
		return types.ModelRequest{}, err
	}
	keyStr, ok := p.cacheKey(ctx, in, req)
	if !ok {
		countCache(ctx, false, "")
		return req, nil
	}
	if stored, hit := p.store.Get(keyStr); hit {
		p.memo.putStore(key, keyStr)
		return p.serve(ctx, in, stored, true, in.Profile.Version), nil
	}
	if run := prefixRunKey(in.Run); run != "" {
		p.pending.record(run, key, keyStr, req)
		return p.serve(ctx, in, req, false, ""), nil
	}
	countCache(ctx, false, "")
	return req, nil
}

// serve counts the consult and returns the prefix marked with the outcome
// the charge site reads. Tokens come from the deterministic estimator, so
// a served prefix always reports the same count.
func (p StablePrefix) serve(ctx context.Context, in AssembleInput, req types.ModelRequest, hit bool, version string) types.ModelRequest {
	if hit {
		// Request metadata is normalized out of the key, so a stored prefix
		// carries the writer's tags until the reader's run reclaims them.
		req.Metadata.CostTags = in.Run.CostTags
	}
	o := chains.Outcome{Hit: hit, Tokens: cachedPrefixTokens(req, in.Profile.Caps)}
	countCache(ctx, hit, version)
	return chains.Mark(req, o)
}

// cachedPrefixTokens estimates the cached prefix only: the request content
// through its last CacheBreak. History, turn providers and new input after
// the break are excluded so a provider without cache usage counters charges
// only the cached prefix.
func cachedPrefixTokens(req types.ModelRequest, caps types.Caps) int {
	prefix, ok := prefixThroughBreak(req)
	if !ok {
		return tokens.Heuristic.Estimate(req, caps)
	}
	return tokens.Heuristic.Estimate(prefix, caps)
}

// prefixThroughBreak truncates req after its last CacheBreak in canonical
// order: system blocks first, then messages. ok is false when req carries no
// CacheBreak.
func prefixThroughBreak(req types.ModelRequest) (types.ModelRequest, bool) {
	lastMsg, lastBlock := -1, -1
	for i, m := range req.Messages {
		for j, b := range m.Blocks {
			if _, ok := b.(types.CacheBreak); ok {
				lastMsg, lastBlock = i, j
			}
		}
	}
	if lastMsg >= 0 {
		prefix := req
		prefix.Messages = append([]types.Message(nil), req.Messages[:lastMsg+1]...)
		prefix.Messages[lastMsg].Blocks = prefix.Messages[lastMsg].Blocks[:lastBlock+1]
		return prefix, true
	}
	lastSystem := -1
	for i, b := range req.System {
		if _, ok := b.(types.CacheBreak); ok {
			lastSystem = i
		}
	}
	if lastSystem < 0 {
		return types.ModelRequest{}, false
	}
	prefix := req
	prefix.System = req.System[:lastSystem+1]
	prefix.Messages = nil
	return prefix, true
}

// cacheKey builds the contract key over the freshly built request. ok ==
// false means the request cannot be content-addressed: the miss stands and
// the run carries the freshly built request unmarked.
func (p StablePrefix) cacheKey(ctx context.Context, in AssembleInput, req types.ModelRequest) (string, bool) {
	scope := p.scope
	if scope == "" {
		scope = cache.ScopeShared
	}
	key, err := cache.Key(p.keyCtx(ctx, in), cache.Input{
		Scope:         scope,
		Manifest:      manifestOf(in),
		PromptVersion: in.Run.PromptVersion,
		Request:       req,
	})
	if err != nil {
		return "", false
	}
	return key, true
}

// prefixPending holds the entries a run recorded on assembly misses until
// the run settles. Publication happens only through commit, so a run that
// ends in a failure shape never leaves an entry behind; a run that never
// settles is dropped by the registry cap and simply misses later.
type pendingEntry struct {
	prefix prefixKey
	req    types.ModelRequest
}

type prefixPending struct {
	mu   sync.Mutex
	runs map[string]map[string]pendingEntry
}

// pendingRunLimit bounds the registry: past it the whole map resets.
// Dropping is always safe — it turns would-be writes into misses, never
// into stale hits.
const pendingRunLimit = 256

func (p *prefixPending) record(run string, prefix prefixKey, key string, req types.ModelRequest) {
	if run == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, live := p.runs[run]; !live && len(p.runs) >= pendingRunLimit {
		p.runs = make(map[string]map[string]pendingEntry)
	}
	entries, ok := p.runs[run]
	if !ok {
		entries = make(map[string]pendingEntry)
		p.runs[run] = entries
	}
	entries[key] = pendingEntry{prefix: prefix, req: req}
}

func (p *prefixPending) commit(run string, store *cache.Store, memo *prefixMemo) {
	if run == "" {
		return
	}
	p.mu.Lock()
	entries, ok := p.runs[run]
	delete(p.runs, run)
	p.mu.Unlock()
	if !ok {
		return
	}
	for key, entry := range entries {
		store.Put(key, entry.req)
		// Warm the memo only once the store accepted the entry; the memo
		// still re-reads the store before serving, so a later eviction
		// rebuilds instead of serving a dropped request.
		if memo != nil {
			memo.putStore(entry.prefix, key)
		}
	}
}

func (p *prefixPending) drop(run string) {
	if run == "" {
		return
	}
	p.mu.Lock()
	delete(p.runs, run)
	p.mu.Unlock()
}

// prefixRunKey scopes a run's pending entries to its tenant and RunID. A
// run without a RunID has no publishable identity and returns "".
func prefixRunKey(ri types.RunInfo) string {
	if ri.RunID == "" {
		return ""
	}
	return ri.Principal.Tenant + "\x00" + ri.RunID
}

// CommitPrefixCache publishes every entry the run recorded on assembly
// misses. It is the clean-settle seam: wire it into the terminal cache-write
// hook, which the driver consults only after the never-cache gate passed —
// a clean completion, nothing uncertain, a cacheable finish. A run ended in
// any other shape drops its entries instead.
func (p StablePrefix) CommitPrefixCache(ctx context.Context) {
	if p.pending == nil || p.store == nil {
		return
	}
	ri, _ := types.RunInfoFrom(ctx)
	if run := prefixRunKey(ri); run != "" {
		p.pending.commit(run, p.store, p.memo)
	}
}

// DropPrefixCache discards the run's pending entries. Call it when a run
// ends Uncertain, guard-blocked, refused or max_tokens-truncated — any
// terminal shape the commit seam never fires for.
func (p StablePrefix) DropPrefixCache(ctx context.Context) {
	if p.pending == nil {
		return
	}
	ri, _ := types.RunInfoFrom(ctx)
	if run := prefixRunKey(ri); run != "" {
		p.pending.drop(run)
	}
}

func (p StablePrefix) keyCtx(ctx context.Context, in AssembleInput) context.Context {
	return types.WithPrincipal(ctx, in.Run.Principal)
}

func countCache(ctx context.Context, hit bool, version string) {
	tel := types.TelemetryFrom(ctx)
	if tel == nil {
		return
	}
	if hit {
		tel.Count(ctx, "gohan.cache.hit", 1, types.Attr{Key: "version", Value: version})
		return
	}
	tel.Count(ctx, "gohan.cache.miss", 1)
}

// manifestOf computes the manifest identity the key hashes: the system
// blocks carry the prompts, the provider slot layout stands in for the
// chains, the tool specs for the toolset, and the profile pins the model
// Version.
func manifestOf(in AssembleInput) cache.Manifest {
	return cache.Manifest{
		Prompts:      hashValues(blockValues(in.System)),
		Chains:       slotLayout(in.Providers),
		Toolset:      hashValues(toolValues(in.Tools)),
		ModelVersion: in.Profile.Version,
	}
}

func slotLayout(providers map[types.ContextSlot][]types.ContextProvider) string {
	slots := make([]int, 0, len(providers))
	for slot, ps := range providers {
		slots = append(slots, int(slot)*1000+len(ps))
	}
	sort.Ints(slots)
	return fmt.Sprint(slots)
}

func toolValues(specs []types.ToolSpec) []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, fmt.Sprintf("%s\x1f%s\x1f%s\x1f%v\x1f%s", s.Name, s.Description, s.Schema, s.Effect, strings.Join(s.RequiredScopes, ",")))
	}
	return out
}

func blockValues(blocks []types.Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, blockValue(b))
	}
	return out
}

func blockValue(b types.Block) string {
	switch v := b.(type) {
	case fmt.Stringer:
		return fmt.Sprintf("%T:%s", b, v.String())
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return fmt.Sprintf("%T", b)
		}
		return string(raw)
	}
}

func hashValues(vals []string) string {
	h := sha256.New()
	for _, v := range vals {
		_, _ = fmt.Fprintf(h, "%d\x1f%s\x1e", len(v), v)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func build(ctx context.Context, in AssembleInput) (types.ModelRequest, error) {
	tools, err := NarrowTools(in.Tools, in.Filter, in.Run.Turn)
	if err != nil {
		return types.ModelRequest{}, fmt.Errorf("narrow tools: %w", err)
	}
	sorted := make([]types.ToolSpec, len(tools))
	copy(sorted, tools)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	system := make([]types.Block, 0, len(in.System)+4)
	system = append(system, in.System...)
	system, err = appendSlot(ctx, system, in, types.SlotStatic, in.Run)
	if err != nil {
		return types.ModelRequest{}, err
	}
	system = append(system, types.CacheBreak{})
	system, err = appendSlot(ctx, system, in, types.SlotSession, in.Run)
	if err != nil {
		return types.ModelRequest{}, err
	}
	system = append(system, types.CacheBreak{})

	messages := make([]types.Message, 0, len(in.History)+len(in.Input)+1)
	messages = append(messages, in.History...)
	turn, err := provideSlot(ctx, in, types.SlotTurn, in.Run)
	if err != nil {
		return types.ModelRequest{}, err
	}
	if len(turn) > 0 {
		messages = append(messages, types.Message{Role: types.RoleUser, Blocks: turn})
	}
	messages = append(messages, in.Input...)

	return types.ModelRequest{
		System:   system,
		Tools:    sorted,
		Messages: messages,
		Metadata: types.RequestMetadata{CostTags: in.Run.CostTags},
	}, nil
}

func appendSlot(ctx context.Context, system []types.Block, in AssembleInput, slot types.ContextSlot, ri types.RunInfo) ([]types.Block, error) {
	blocks, err := provideSlot(ctx, in, slot, ri)
	if err != nil {
		return system, err
	}
	return append(system, blocks...), nil
}

func provideSlot(ctx context.Context, in AssembleInput, slot types.ContextSlot, ri types.RunInfo) ([]types.Block, error) {
	var blocks []types.Block
	for _, p := range in.Providers[slot] {
		got, err := p.Provide(ctx, ri)
		if err != nil {
			return nil, fmt.Errorf("provide slot %d: %w", slot, err)
		}
		blocks = append(blocks, got...)
	}
	return blocks, nil
}
