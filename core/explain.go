package gohan

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// explainHandle is the identity a native handle carries into Explain: the
// flow name of the resolved configuration it was constructed from.
type explainHandle interface{ explainFlow() string }

// explainFlow identifies the conversation by the definition Build resolved
// for it, so Explain reads the configuration execution reads.
func (c *conversation) explainFlow() string { return c.spec }

// Explain projects the resolved configuration of one native flow: the
// selected model profile, the strategy plan, the named chain steps, the
// tools, the final prompt set, and the limits. It resolves exactly the
// configuration execution resolves, invokes no provider, and spends no
// run budget.
func (s *Stack) Explain(f any) chains.Explanation {
	flow, ok := explainFlowName(f)
	if !ok {
		return chains.Explanation{}
	}
	cfg, ok := s.resolvedNative(flow)
	if !ok {
		return chains.Explanation{}
	}
	granularity := "effect"
	// The counts are the native driver's; a foreign runtime owns its own
	// persistence, so its projection stays zero.
	persistence := chains.PersistenceInfo{TurnEnd: 1, BeforeBatch: 2, RetryTurn: 1}
	if newRT, foreign := s.resolvedForeign(flow); foreign {
		// A foreign flow reports its runtime's step granularity, not the
		// native effect boundary.
		persistence = chains.PersistenceInfo{}
		if newRT().Granularity() == runtime.GranularityTurn {
			granularity = "turn"
		}
	}
	ex := chains.Explanation{
		Flow:      cfg.flow,
		Profile:   cfg.profile.Name,
		Steps:     stepInfos(cfg.modelChain, cfg.specs),
		ToolSteps: stepInfos(cfg.toolChain, cfg.specs),
		Strategies: chains.StrategyInfo{
			Structured:       entryName(cfg.plan.Structured),
			ParallelTools:    cfg.plan.ParallelTools,
			MaxParallelTools: cfg.plan.MaxParallelTools,
		},
		Fallback: cfg.request.Fallback,
		Limits:   cfg.limits,
		// The native runtime steps at effect boundaries.
		Granularity: granularity,
		Prompts:     chains.PromptFields(s.prompts),
		Skills:      s.skillHashes(),
		Release:     s.manifest.ID(),
		Persistence: persistence,
	}
	if resolved, ok := s.definitions[flow]; ok {
		if v, ok := resolved.versions[resolved.current]; ok {
			ex.Definition = slices.Clone(v.canonical)
			ex.DefinitionVersion = resolved.current
		}
	}
	if step, ok := cacheStep(cfg.modelChain); ok && s.allowCache {
		ex.Warnings = append(ex.Warnings,
			fmt.Sprintf("flow %q: cache step %q runs under AllowCache: the conversation and read-only refusals are waived", cfg.flow, step))
	}
	ex.Tools = toolInfos(cfg.specs)
	if cfg.preview == nil {
		ex.SampleUnavailable = "the flow declares no safe preview"
		return ex
	}
	if names := projectionNames(cfg.contextPolicy.Projections); len(names) > 0 {
		ex.SampleUnavailable = fmt.Sprintf("the flow declares context projections %s; Explain renders no sample through them", strings.Join(names, ", "))
		return ex
	}
	if cfg.promptRef != nil {
		ex.SampleUnavailable = fmt.Sprintf("the flow binds the prompt %q (label %q); Explain renders no sample from a prompt source", cfg.promptRef.Name, cfg.promptRef.Label)
		return ex
	}
	in := cloneAssembleInput(types.AssembleInput{
		Profile: cfg.profile,
		System:  cfg.instruction,
		Tools:   cfg.specs,
	})
	req, err := previewAssemble(cfg.preview, context.Background(), in, s.prompts)
	if err != nil {
		ex.SampleUnavailable = "the safe preview failed"
		return ex
	}
	ex.Sample = req
	return ex
}

func explainFlowName(f any) (string, bool) {
	switch h := f.(type) {
	case string:
		return h, true
	case explainHandle:
		return h.explainFlow(), true
	}
	return "", false
}

// toolInfos projects the registered specs onto Explain's tool list,
// ordered by name so the projection is deterministic.
func toolInfos(specs []types.ToolSpec) []chains.ToolInfo {
	out := make([]chains.ToolInfo, 0, len(specs))
	for _, spec := range specs {
		info := chains.ToolInfo{Name: spec.Name, Executor: spec.Executor}
		if spec.Egress != nil {
			info.Egress = &types.EgressPolicy{
				Allow:   slices.Clone(spec.Egress.Allow),
				Schemes: slices.Clone(spec.Egress.Schemes),
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func stepInfos[M any](ch []chains.Step[M], specs []types.ToolSpec) []chains.StepInfo {
	out := make([]chains.StepInfo, 0, len(ch))
	for _, st := range ch {
		out = append(out, chains.StepInfo{
			Name:    st.Name,
			Kind:    st.Kind,
			Applies: appliesNames(st.Applies, specs),
		})
	}
	return out
}

// appliesNames evaluates one step's Applies predicate against the
// registered tools. A nil predicate governs every registered tool.
func appliesNames(applies func(types.ToolSpec) bool, specs []types.ToolSpec) []string {
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		if applies == nil || applies(spec) {
			names = append(names, spec.Name)
		}
	}
	sort.Strings(names)
	return names
}

// projectionNames types each declared projection so the unavailable sample
// names what it omits.
func projectionNames(ps []stores.Projection) []string {
	if len(ps) == 0 {
		return nil
	}
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, fmt.Sprintf("%T", p))
	}
	return out
}
