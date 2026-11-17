# Design

## Context

The flow spec's implementation table lists composition recipes, while its `Flow contract` requirement restricts the surface to single-call recipes. The shipped `MapReduce` accepts a child flow and a reducer. The shipped `Fork` accepts a child flow and fan-out options. `Summarize` accepts a caller-supplied `SummarySource`; without one it returns an error. The context spec already names `PromptSet.Compaction`, but that field is absent.

## Goals

- Supply five typed recipes and retain existing fan-out constructors.
- Specify governed retrieval, decider confidence and bounded refinement.
- Supply compaction prompt and policy configuration without changing guard or audit rules.

## Decisions

**1. Recipes (`m4-flow-recipes`).**

- `func Route[In, Out any](s *gohan.Stack, d types.Decider[In, string], routes map[string]gohan.Flow[In, Out]) gohan.Flow[In, Out]` — the decider value selects the route key; an unknown key fails with `Failed(Permanent)` naming the key; confidence reaches the `gohan.decide` span.
- `func Pipeline[A, B, C any](f gohan.Flow[A, B], g gohan.Flow[B, C]) gohan.Flow[A, C]` — plain composition, no stack.
- `func RAG[In, Out any](s *gohan.Stack, retriever types.Tool, answer gohan.Flow[[]types.Block, Out]) gohan.Flow[In, Out]` — the retriever runs as a governed `ReadOnly` tool, its blocks pass `StageToolResult` and enter assembly as a `ContextProvider`; `In` renders through the answer flow's input mapping. ADR-0191 fixes the table's loose `retriever` wording to `types.Tool`.
- `func Judge[In any](s *gohan.Stack, profile string, rubric string) types.Decider[In, float64]` — one `Extract`-style call returning a score in `[0,1]`; the rules decider's confidence semantics are unchanged; `std/evals` judges stay separate and are not imported.
- `func Refine[Out any](s *gohan.Stack, generate gohan.Flow[[]types.Block, Out], judge types.Decider[Out, float64], threshold float64, maxIterations int) gohan.Flow[[]types.Block, Out]` — the iteration cap is mandatory (`openspec/specs/subflows/spec.md:62`); a zero or negative cap is refused at construction.
- Spec repair: the requirement at `openspec/specs/flow/spec.md:130-131` becomes "the governed single-call recipes are `Extract`, `Classify` and `Quarantine`; the composition recipes (`Route`, `Pipeline`, `MapReduce`, `Fork`, `RAG`, `Judge`, `Refine`) compose them and the agent flow". The table at `:101` is corrected to the shipped `MapReduce[In, Mid, Out](child, reduce, opts...)` and gains a `Fork` row matching `std/flow/fork.go:57`. No shipped signature changes.

**2. Summarize policy surface (`m4-flow-recipes`, `context` delta).**

- `chains.PromptSet` gains `Compaction string` (`core/chains/explain.go:12`); `PromptFields` reflection covers it; `std.DefaultPrompts` gains the canonical compaction instruction.
- `std/context` ships the prompt-backed default source: `type SummaryModel func(context.Context, SummaryRequest) ([]types.Block, error)`, `SummaryRequest{Instruction string; History stores.History; Profile types.ModelProfile}`, and `func PromptSummaries(set chains.PromptSet, call SummaryModel) SummarySource`. The instruction is `set.Compaction`.
- `type SummarizePolicy struct { TargetTokens int; KeepRecent int }` and `type SummarizePolicySource interface { SummarizePolicy(ctx context.Context, p types.ModelProfile) (SummarizePolicy, error) }` in `std/context`, with `WithSummarizePolicySource(src)`.
- Shipped state: `Summarize` has no policy, and a nil source is inert (`Compact` returns an error at `std/context/summarize.go:24,59`). A nil policy source keeps caller-driven behavior; guarded and audited behavior is unchanged.

### Proposed scenarios

- `flow.route-selects-subflow`: WHEN the decider chooses a route, THEN only that route runs and confidence reaches the span. An unknown key fails permanently and names the key.
- `flow.pipeline-sequential-composition`: WHEN the first flow succeeds, THEN its output becomes the second flow's input. A first-flow error prevents the second invocation.
- `flow.rag-retrieval-guarded`: WHEN retrieval returns blocks, THEN the governed ReadOnly call passes them through `StageToolResult` before assembly.
- `flow.judge-decider-score`: WHEN the judge evaluates input, THEN one Extract-style call returns a score in `[0,1]`.
- `flow.refine-iteration-cap`: WHEN refinement reaches its cap, THEN it makes no further iteration. A nonpositive cap is refused at construction.
- `flow.quarantine-origins`: WHEN quarantine extracts from blocks with distinct origins, THEN the result and recorded result blocks retain those origins.
- `context.summarize-prompt-from-promptset`: WHEN `PromptSummaries` invokes its model callback, THEN its request instruction is `set.Compaction`.
- `context.summarize-policy-source`: WHEN a policy source returns a policy for a profile, THEN summarization uses its token target and recent-message retention. A nil policy source preserves caller-driven behavior.

## Frozen contracts

The recipe signatures and summarization shapes above are fixed. `PromptSummaries` supplies the new prompt-backed source through `SummaryModel` and `SummaryRequest`. A nil summary source remains inert and returns an error from `Compact`. A nil policy source retains caller-driven behavior. `Fork` and `MapReduce` retain their shipped signatures. Existing compaction guard, audit, persistence and safe-boundary rules remain in force. No existing required port method changes.

## Risks

- A retrieval result that bypasses the tool-result guard can introduce untrusted material into assembly.
- A changed summary policy must preserve safe boundaries and existing audit behavior.
- The current summary compactor has no default source, so implementation must not assume one already exists.

## Migration Plan

Register the proposed scenarios and sync both deltas before implementation. Add the recipes and summary configuration without changing shipped fan-out signatures. Existing callers that omit a policy source retain caller-driven behavior.
