package gohan

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// resolvedNativeConfig is the immutable resolution of one NativeSpec: the
// constructor reads this instead of resolving a profile or a strategy again.
type resolvedNativeConfig struct {
	flow            string
	model           types.Model
	profile         types.ModelProfile
	plan            StrategyPlan
	request         FlowRequest
	instruction     []types.Block
	promptRef       *PromptRef
	tools           []types.Tool
	specs           []types.ToolSpec
	clients         map[string]*http.Client
	assemble        func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error)
	preview         func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error)
	modelChain      chains.ModelChain
	toolChain       chains.ToolChain
	limits          types.RunLimits
	decider         types.Decider[*permission.ToolInvocation, permission.Verdict]
	taintPolicy     types.TaintHook
	liveControl     func(context.Context, *permission.ToolInvocation) (types.TaintAction, string)
	controlWait     time.Duration
	verifier        types.Verifier
	redactor        types.Redactor
	redactionPolicy types.RedactionPolicy
	memoryPolicy    stores.MemoryPolicy
	contextPolicy   stores.ContextPolicy
	// compactionFallback is the injected fallback Build validated against
	// the profile for a flow whose policy carries a compactor.
	compactionFallback stores.CompactionFallback
	// compactionCount resolves the full-request token count the compaction
	// trigger measures with: the model's TokenCounter when the model
	// implements the port, otherwise the declared estimator. Build resolves
	// it once per flow; a nil value never reaches a resolved configuration.
	compactionCount func(context.Context, types.ModelRequest) (int, error)
	// contextGuard is the guard the compaction stage consults at
	// StageContext before a summary is persisted; a flow whose policy
	// carries a compactor requires one at Build.
	contextGuard guards.Guard

	// estimator is the declared token estimator of the stack, bound for
	// every resolved flow independently of the compactor; calibration
	// reads it.
	estimator types.TokenEstimator
}

// resolvedNative returns the resolved configuration Build computed for the
// flow, or false when no such definition was registered.
func (s *Stack) resolvedNative(flow string) (*resolvedNativeConfig, bool) {
	c, ok := s.native[flow]
	return c, ok
}

// activeCompactor resolves the compaction seams a flow whose policy carries
// a compactor runs with: the counting source and the validated injected
// fallback. A flow without a compactor keeps the plain path and returns
// zero values. The refusal names the flow and the profile.
func (s *Stack) activeCompactor(flow string, profile types.ModelProfile, cp stores.ContextPolicy, model types.Model, guard guards.Guard) (guards.Guard, stores.CompactionFallback, func(context.Context, types.ModelRequest) (int, error), error) {
	if cp.Compactor == nil {
		return nil, nil, nil, nil
	}
	if guard == nil {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction needs a context guard bound with WithCompactionGuard", flow, profile.Name)
	}
	count := compactionCountOf(model, s.estimator, profile.Caps)
	if count == nil {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction needs a token count: the model implements no TokenCounter and no estimator is declared", flow, profile.Name)
	}
	fallback := s.compactionFallback
	if fallback == nil {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction needs a declared compaction fallback", flow, profile.Name)
	}
	if err := fallback.ValidateCompactionFallback(profile); err != nil {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction fallback: %w", flow, profile.Name, err)
	}
	if _, ok := s.stores.SessionLog.(stores.SessionCompactionAppender); !ok {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction needs a session log that implements stores.SessionCompactionAppender", flow, profile.Name)
	}
	if _, ok := s.stores.Audit.(stores.CompactionAuditAppender); !ok {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction needs an audit log that implements stores.CompactionAuditAppender", flow, profile.Name)
	}
	if _, ok := s.stores.EventLog.(stores.CompactionEventAppender); !ok {
		return nil, nil, nil, fmt.Errorf("flow %q: profile %q: compaction needs an event log that implements stores.CompactionEventAppender", flow, profile.Name)
	}
	return guard, fallback, count, nil
}

// compactionCountOf resolves the full-request counting source: the model's
// TokenCounter when the model implements the port, otherwise the declared
// estimator. A nil result means no source is resolvable; no default
// estimator is invented.
func compactionCountOf(model types.Model, est types.TokenEstimator, caps types.Caps) func(context.Context, types.ModelRequest) (int, error) {
	if counter, ok := model.(types.TokenCounter); ok {
		return counter.Count
	}
	if est != nil {
		return func(_ context.Context, req types.ModelRequest) (int, error) {
			return est.Estimate(req, caps), nil
		}
	}
	return nil
}

// resolveNative resolves every registered definition once: model by profile
// name, strategies, fidelity, then chain ordering. A rejected definition
// fails the build before any provider call happens.
func (s *Stack) resolveNative(defs []NativeSpec, profiles map[string]types.ModelProfile, redactor types.Redactor, redactionPolicy types.RedactionPolicy) error {
	resolved := make(map[string]*resolvedNativeConfig, len(defs))
	for _, spec := range defs {
		name := spec.Request.Name
		if _, dup := resolved[name]; dup {
			return fmt.Errorf("flow %q: already registered", name)
		}
		if _, dup := s.native[name]; dup {
			return fmt.Errorf("flow %q: already registered", name)
		}
		model, ok := modelForProfile(s.models, spec.Profile)
		if !ok {
			return fmt.Errorf("flow %q: profile %q not configured", name, spec.Profile)
		}
		static := cloneModelOptions(spec.ModelOptions)
		if err := checkSuccessorOptions(name, static, profiles[spec.Profile], profiles); err != nil {
			return err
		}
		req := spec.Request
		if key, ok := governedExtraKey(static.Extra); ok {
			return fmt.Errorf("flow %q: %w", name, types.ErrExtraGovernedKey{Key: key})
		}
		req.Tools = toolSpecs(spec.Tools)
		if s.skillSet != nil && flowLoadsSkills(req.Tools) {
			registered := make(map[string]struct{}, len(req.Tools))
			for _, t := range req.Tools {
				registered[t.Name] = struct{}{}
			}
			required := s.skillSet.RequiredTools()
			for _, skill := range slices.Sorted(maps.Keys(required)) {
				for _, tool := range required[skill] {
					if _, ok := registered[tool]; !ok {
						return fmt.Errorf("flow %q: skill %q requires unregistered tool %q", name, skill, tool)
					}
				}
			}
		}
		clients := make(map[string]*http.Client)
		for i := range req.Tools {
			toolSpec := req.Tools[i]
			if err := types.CheckEgress(toolSpec, toolSpec.Network); err != nil {
				return fmt.Errorf("flow %q: %w", name, err)
			}
			toolSpec.Capabilities.Exfil = types.DeriveExfil(toolSpec)
			req.Tools[i] = toolSpec
			if toolSpec.Egress != nil {
				if s.egressClient == nil {
					return fmt.Errorf("flow %q: %w", name, types.ErrEgressClientRequired{Name: toolSpec.Name})
				}
				clients[toolSpec.Name] = s.egressClient(*toolSpec.Egress)
			}
		}
		plan, err := s.ResolveStrategies(req, profiles, spec.Profile)
		if err != nil {
			return err
		}
		if plan.Structured == StructuredConstrained && len(static.ResponseSchema) > 0 {
			if err := types.ValidateStrictSchema(static.ResponseSchema); err != nil {
				return fmt.Errorf("flow %q: %w", name, err)
			}
		}
		if err := s.CheckFidelity(req, profiles, spec.Profile); err != nil {
			return err
		}
		assemble := spec.Assemble
		if assemble != nil && staticOptionsSet(static) {
			opts := static
			assemble = func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				req, err := spec.Assemble(ctx, in)
				if err != nil {
					return types.ModelRequest{}, err
				}
				mergeStaticOptions(&req.Options, opts)
				return req, nil
			}
		}
		preview := spec.Preview
		if preview != nil && staticOptionsSet(static) {
			opts := static
			preview = func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				req, err := spec.Preview(ctx, in)
				if err != nil {
					return types.ModelRequest{}, err
				}
				mergeStaticOptions(&req.Options, opts)
				return req, nil
			}
		}
		if err := chains.ValidateModelChain(spec.ModelChain); err != nil {
			return fmt.Errorf("flow %q: model chain: %w", name, err)
		}
		if err := chains.ValidateToolChain(spec.ToolChain); err != nil {
			return fmt.Errorf("flow %q: tool chain: %w", name, err)
		}
		if step, ok := cacheStep(spec.ModelChain); ok && !s.allowCache {
			if reason := cacheRefusal(req.Tools); reason != "" {
				return fmt.Errorf("flow %q: cache step %q: %s", name, step, reason)
			}
		}
		limits, ok := s.Limits(name)
		if !ok {
			// A definition flow registers through the foreign path after
			// Build resolved the named set; it resolves here under the
			// same precedence and the same strict rejection.
			named, hasNamed := s.limitOverrides[name]
			limits, err = resolveLimits(name, named, hasNamed, s.limitBaseline, s.hasLimitBaseline)
			if err != nil {
				return err
			}
			s.limits[name] = limits
			if limits.MaxCost == 0 && s.limitBaseline != types.BatchLimits {
				s.logger.Warn("gohan: run cost limit is unbounded", "flow", name)
			}
		}
		modelChain := modelChainWithMiddleware(spec.ModelChain, s.middleware)
		exfil, privateRead, untrusted := trifectaLegs(req.Tools)
		if s.telemetry != nil {
			state := int64(0)
			if exfil && privateRead && untrusted {
				state = 1
			}
			s.telemetry.Count(context.Background(), "gohan.build.trifecta", state, types.String("flow", name))
		}
		if exfil && privateRead && untrusted && spec.TaintPolicy == nil {
			return types.ErrTaintTrifecta{Flow: name, Exfil: true, PrivateRead: true, Untrusted: true}
		}
		verifier := spec.Verifier
		if verifier == nil {
			verifier = s.verifier
		}
		if spec.MemoryPolicy.Schema != nil || spec.MemoryPolicy.MaxEntries != 0 || spec.MemoryPolicy.TTL != 0 {
			if _, ok := s.stores.Notes.(stores.MemoryStore); !ok {
				return fmt.Errorf("flow %q: memory policy: %w", name, types.ErrMemoryStoreRequired)
			}
		}
		guard, fallback, count, err := s.activeCompactor(name, profiles[spec.Profile], spec.ContextPolicy, model, s.contextGuard)
		if err != nil {
			return err
		}
		if spec.PromptRef != nil {
			if len(spec.Instruction) > 0 {
				return fmt.Errorf("flow %q: instruction and prompt reference are mutually exclusive", name)
			}
			if spec.PromptRef.Name == "" {
				return fmt.Errorf("flow %q: prompt reference needs a name", name)
			}
			if s.promptSource == nil {
				return fmt.Errorf("flow %q: prompt reference needs WithPromptSource", name)
			}
		}
		resolved[name] = &resolvedNativeConfig{
			flow:               name,
			model:              model,
			profile:            profiles[spec.Profile],
			plan:               plan,
			request:            req,
			instruction:        cloneBlocks(spec.Instruction),
			promptRef:          clonePromptRef(spec.PromptRef),
			tools:              cloneTools(spec.Tools),
			specs:              req.Tools,
			clients:            clients,
			assemble:           assemble,
			preview:            preview,
			modelChain:         cloneModelChain(modelChain),
			toolChain:          cloneToolChain(spec.ToolChain),
			limits:             limits,
			decider:            spec.Decider,
			taintPolicy:        spec.TaintPolicy,
			liveControl:        spec.LiveControl,
			controlWait:        s.controlWait,
			verifier:           verifier,
			redactor:           redactor,
			redactionPolicy:    cloneRedactionPolicy(redactionPolicy),
			memoryPolicy:       spec.MemoryPolicy,
			contextPolicy:      cloneContextPolicy(spec.ContextPolicy),
			compactionFallback: fallback,
			compactionCount:    count,
			contextGuard:       guard,
			estimator:          s.estimator,
		}
	}

	if s.native == nil {
		s.native = resolved
		return nil
	}
	for name, cfg := range resolved {
		s.native[name] = cfg
	}
	return nil
}

// trifectaLegs computes the build trifecta over tool specs: any exfil
// capability, any private-read capability, any untrusted trust. A provider
// tool with Exfil is both the exfiltration and the untrusted-content leg:
// the provider sees the network and the model-supplied input in one hop.
func trifectaLegs(specs []types.ToolSpec) (exfil, privateRead, untrusted bool) {
	for _, spec := range specs {
		exfil = exfil || spec.Capabilities.Exfil
		privateRead = privateRead || spec.Capabilities.PrivateRead
		// Until provider assembly can declare trust, untrusted tools are the untrusted path.
		untrusted = untrusted || spec.Trust == types.Untrusted
		if spec.Executor == types.ByProvider && spec.Capabilities.Exfil {
			untrusted = true
		}
	}
	return exfil, privateRead, untrusted
}

// cacheStep names the first cache step of a chain: the outer slot the
// cache contract governs.
func cacheStep[M any](ch []chains.Step[M]) (string, bool) {
	for _, s := range ch {
		if s.Kind == chains.KindCache {
			return s.Name, true
		}
	}
	return "", false
}

// cacheRefusal names the rule a CacheStep trips. Every registered native
// definition constructs a conversation, so the conversation rule applies
// first; a registered tool with a non-read-only effect names itself.
func cacheRefusal(specs []types.ToolSpec) string {
	for _, spec := range specs {
		if spec.Effect != types.ReadOnly {
			return fmt.Sprintf("refused on tool %q with a non-read-only effect", spec.Name)
		}
	}
	return "refused on a conversation flow"
}

func governedExtraKey(extra map[string]any) (string, bool) {
	for _, key := range slices.Sorted(maps.Keys(extra)) {
		if types.IsGovernedModelOptionKey(key) {
			return key, true
		}
	}
	return "", false
}

func staticOptionsSet(o types.ModelOptions) bool {
	return o.MaxTokens != 0 || o.Temperature != nil || o.ToolChoice != "" ||
		len(o.ResponseSchema) > 0 || o.Priority != 0 || o.AffinityKey != "" ||
		len(o.Extra) > 0
}

// mergeStaticOptions fills the assembled request's unset fields from the
// flow's static options; a field the assembler set wins.
func mergeStaticOptions(dst *types.ModelOptions, src types.ModelOptions) {
	if dst.MaxTokens == 0 {
		dst.MaxTokens = src.MaxTokens
	}
	if dst.Temperature == nil {
		dst.Temperature = src.Temperature
	}
	if dst.ToolChoice == "" {
		dst.ToolChoice = src.ToolChoice
	}
	if len(dst.ResponseSchema) == 0 {
		dst.ResponseSchema = src.ResponseSchema
	}
	if dst.Priority == 0 {
		dst.Priority = src.Priority
	}
	if dst.AffinityKey == "" {
		dst.AffinityKey = src.AffinityKey
	}
	for k, v := range src.Extra {
		if _, ok := dst.Extra[k]; !ok {
			if dst.Extra == nil {
				dst.Extra = make(map[string]any, len(src.Extra))
			}
			dst.Extra[k] = v
		}
	}
}

// modelChainWithMiddleware appends the stack middleware as named KindUser
// steps after the registered chain, in option order, so the first entry
// stays the outermost of the middleware.
func modelChainWithMiddleware(ch chains.ModelChain, mw []types.ModelMiddleware) chains.ModelChain {
	if len(mw) == 0 {
		return ch
	}
	out := make(chains.ModelChain, 0, len(ch)+len(mw))
	out = append(out, ch...)
	for i, m := range mw {
		out = append(out, chains.Step[types.ModelMiddleware]{
			Name: fmt.Sprintf("model-middleware-%d", i+1),
			Kind: chains.KindUser,
			Use:  m,
		})
	}
	return out
}

func modelForProfile(models []types.Model, profile string) (types.Model, bool) {
	for _, m := range models {
		if m.Profile().Name == profile {
			return m, true
		}
	}
	return nil, false
}

func toolSpecs(tools []types.Tool) []types.ToolSpec {
	specs := make([]types.ToolSpec, len(tools))
	for i, t := range tools {
		specs[i] = t.Spec()
	}
	return specs
}

func cloneBlocks(blocks []types.Block) []types.Block {
	if blocks == nil {
		return nil
	}
	out := make([]types.Block, len(blocks))
	copy(out, blocks)
	return out
}

// cloneTools, cloneToolChain, and cloneModelChain give the resolved
// configuration its own slice containers so caller-side element mutation
// after Build cannot alter execution or Explain.
func cloneTools(tools []types.Tool) []types.Tool {
	if tools == nil {
		return nil
	}
	out := make([]types.Tool, len(tools))
	copy(out, tools)
	return out
}

func cloneToolChain(ch chains.ToolChain) chains.ToolChain {
	if ch == nil {
		return nil
	}
	out := make(chains.ToolChain, len(ch))
	copy(out, ch)
	return out
}

func cloneModelChain(ch chains.ModelChain) chains.ModelChain {
	if ch == nil {
		return nil
	}
	out := make(chains.ModelChain, len(ch))
	copy(out, ch)
	return out
}

// cloneModelOptions copies the static option values the resolved
// configuration retains: the caller keeps owning the spec's pointer, byte
// slice and map and may change them after Build.
func cloneModelOptions(o types.ModelOptions) types.ModelOptions {
	clone := o
	if o.Temperature != nil {
		clone.Temperature = new(*o.Temperature)
	}
	clone.ResponseSchema = append(json.RawMessage(nil), o.ResponseSchema...)
	clone.Extra = maps.Clone(o.Extra)
	return clone
}

// clonePromptRef copies the reference into a fresh value so the resolved
// configuration never aliases the spec's pointer.
func clonePromptRef(r *PromptRef) *PromptRef {
	if r == nil {
		return nil
	}
	c := *r
	return &c
}

// cloneRedactionPolicy copies the policy's slices; detector values stay
// shared.
func cloneRedactionPolicy(p types.RedactionPolicy) types.RedactionPolicy {
	return types.RedactionPolicy{
		Detectors: slices.Clone(p.Detectors),
		Mode:      p.Mode,
		Preserve:  slices.Clone(p.Preserve),
	}
}

// cloneContextPolicy copies the projection list; projection values stay
// shared.
func cloneContextPolicy(p stores.ContextPolicy) stores.ContextPolicy {
	return stores.ContextPolicy{
		Projections: slices.Clone(p.Projections),
		Compactor:   p.Compactor,
	}
}
