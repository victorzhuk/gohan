# Design

Shared contract for the M4 milestone and its thirteen children. Every child copies the parts it touches verbatim; no child invents a shared shape.

## Context

M3 closed at `2026-11-16-m3` with a four-id blocked floor. M4 is authored behind that floor: the milestone delivers the skills package, the AG-UI transport, the generated HTTP API, the definition model with its two front-ends and expression languages, the remaining `std/flow` recipes, the prompt and dataset adapters, the flags bridge, the feedback import, the five remaining catalog examples and the scheduled live workflow.

Recon established the corrected scope:

- Shipped already, therefore not M4 work: `std/evals` shadow orchestration, datasets, gate, judges and the online slice (`production-online-evaluation`, 25 release ids green); `gohantest.Flaky` (`testkit/gohantest/faults.go:36`); `Stack.FlowAsTool` (`core/flow_tool.go:118`, 24 `subflows.*` ids); `std/context.NewSummarize` (`std/context/summarize.go:46`); the `std/telemetry.Langfuse()` preset (`std/telemetry/convention.go:117`); every `flags.*` id; `Stack.Health`/`HealthReport` (`core/health.go:23,55`).
- Missing and owned here: `std/skills`; `adapter/{agui,httpapi,langfuse,openfeature,jev,cel,lispico}`; `api/gohan.yaml`; `core/flowdef` and `std/flow.Compile`; the recipes `Route`, `Pipeline`, `RAG`, `Judge`, `Refine`; the `PromptSource` port declared at `openspec/specs/telemetry/spec.md:55-65` with no Go implementation; `ForkSession` (spec-named; the shipped seam is `stores.SessionForker.Fork` at `core/stores/session.go:39`); `types.AssistantMessage.MessageID` (`openspec/specs/agui/spec.md:16` requires it; `core/types/event.go:44-49` lacks it); the `gohan.ContextProvider` alias; `gohan.skill.*` metric constants; the examples `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review`, `catalog-enrichment`; a scheduled live workflow.

Forty-five registered ids carry `deferred_to: M4`: 12 `skills.*`, 14 `agui.*`, 8 `languages.*`, 4 `interop.http-*`, `identity.http-authenticator-required`, 2 `release.import-*`, 2 `telemetry.*`, 2 `engines.*`. Each is assigned to exactly one child below.

Spec text contradicts shipped code in six places; each contradiction is repaired by a delta carried by the child that owns the surface, never by a silent code change.

## Decisions

### Child table

| # | Child | Scope | ADR | Implementation dependency |
|---|---|---|---|---|
| 1 | `m4-flow-recipes` | Route, Pipeline, RAG, Judge, Refine; flow-spec reconciliation; Summarize policy surface | 0191 | — |
| 2 | `m4-skills` | `std/skills`, filesystem `SkillSource`, meta-tools, `gohan.skill.*` metrics, `ContextProvider` alias | 0192 | — |
| 3 | `m4-langfuse-prompts` | `PromptSource` port, resolver, `adapter/langfuse`, langfuse preset binding | 0193 | `m4-skills` |
| 4 | `m4-evals-import` | `FromFeedback`, `IncludeOperator`, eval metric labels, Import/Sink spec-text repair | 0194 | — |
| 5 | `m4-openfeature-flags` | `adapter/openfeature`, freshness exposure | 0195 | — |
| 6 | `m4-agui-transport` | `adapter/agui` SSE and WebSocket, `AssistantMessage.MessageID`, `ForkSession`, agui name repairs | 0196 | — |
| 7 | `m4-httpapi` | `api/gohan.yaml`, ogen `adapter/httpapi`, authenticator, `api:check` document clause, readyz bindings | 0197 | — |
| 8 | `m4-flowdef-core` | `core/flowdef`, `std/flowdef` JSON/YAML front-end, `std/flow.Compile`, Build admission | 0198 | `m4-flow-recipes` |
| 9 | `m4-cel-expressions` | `adapter/cel` `ExprLang`, expression scenarios, host-call rejection | 0199 | `m4-flowdef-core` |
| 10 | `m4-lispico-frontend` | `adapter/lispico` definition front-end and restricted `ExprLang`; closes Q22 | 0200 | `m4-flowdef-core` |
| 11 | `m4-jev-decider` | `adapter/jev` decider contract, transport blocked admission (Q1) | 0201 | — |
| 12 | `m4-example-processes` | Five catalog examples, scheduled live workflow, blocked-admission live legs, exit reconciliation | 0202 | 1, 2, 4, 5, 6, 7, 11 |
| 13 | `m4-spec-types-portcheck` | `spec:types` port-method-set clause over spec-declared and shipped method sets | 0203 | — |

The umbrella's own scope reconciliation is ADR-0204, authored with the umbrella, not by a child.

ADR numbers are fixed in authoring order and do not move.

### Frozen scenario ownership

Every one of the 45 `deferred_to: M4` rows belongs to exactly one child.

- `m4-skills`: all 12 `skills.*`.
- `m4-agui-transport`: all 14 `agui.*`.
- `m4-httpapi`: `interop.http-openapi-matches-handlers`, `interop.http-send-stream-reattach`, `interop.http-multitask-header`, `interop.http-problem-json`, `identity.http-authenticator-required`. It also binds the two existing rows `runtime.readyz-false-on-schema-skew` and `runtime.readyz-false-during-shutdown` as subtests of `adapter/httpapi`; those two rows carry no deferral and need no registry change.
- `m4-langfuse-prompts`: `telemetry.langfuse-preset`, `telemetry.prompt-source-outage`.
- `m4-evals-import`: `release.import-from-feedback`, `release.import-skips-operator-turns`.
- `m4-flowdef-core`: `languages.unknown-call-rejected`, `languages.schema-mismatch-rejected`, `languages.language-admission`, `languages.unbounded-loop-rejected`, `languages.approval-on-a-definition-step`, `engines.definition-pinned-across-deploy`.
- `m4-cel-expressions`: `languages.expression-cannot-escape`, `languages.expression-budget`, `engines.expression-cannot-reach-a-host-call`.
- `m4-lispico-frontend`: `languages.same-definition-two-front-ends`. The scenario needs two front-ends, so it cannot belong to the front-end that ships first.
- `m4-flow-recipes`, `m4-openfeature-flags`, `m4-jev-decider`, `m4-example-processes`, `m4-spec-types-portcheck`: no existing deferred row; they propose new ids only.

### Frozen new scenario ids

Proposed in the owning child's `design.md`; registered in `openspec/scenarios.json` at that child's implementation task 1.1 with `origin` = child slug and `deferred_to: "M4"`. The capability prefix is the owning spec.

| Capability | Ids | Child |
|---|---|---|
| `flow` | `flow.route-selects-subflow`, `flow.pipeline-sequential-composition`, `flow.rag-retrieval-guarded`, `flow.judge-decider-score`, `flow.refine-iteration-cap`, `flow.quarantine-origins` (binds the shipped recipe, currently unbound) | `m4-flow-recipes` |
| `context` | `context.summarize-prompt-from-promptset`, `context.summarize-policy-source` | `m4-flow-recipes` |
| `skills` | `skills.frontmatter-inline-tools`, `skills.frontmatter-rejected`, `skills.metric-emission`, `skills.manifest-drift-metric` | `m4-skills` |
| `decider` | `decider.jev-schema-validated`, `decider.jev-failure-closed` | `m4-jev-decider` |
| `flags` | `flags.openfeature-freshness`, `flags.openfeature-default-suspends` | `m4-openfeature-flags` |
| `release` | none beyond the two existing ids | `m4-evals-import` |

Examples carry no registry ids: the catalog acceptance is `task examples:test` plus a README requirement map per example (`docs/design/scenarios.md:198`). The three `performance.live-*` rows keep their M3 deferral and blocked admission; `m4-example-processes` owns the live-workflow leg that keeps them blocked.

### Frozen contract decisions

Each child restates the decisions it touches.

**1. Recipes (`m4-flow-recipes`).**

- `func Route[In, Out any](s *gohan.Stack, d types.Decider[In, string], routes map[string]gohan.Flow[In, Out]) gohan.Flow[In, Out]` — the decider value selects the route key; an unknown key fails with `Failed(Permanent)` naming the key; confidence reaches the `gohan.decide` span.
- `func Pipeline[A, B, C any](f gohan.Flow[A, B], g gohan.Flow[B, C]) gohan.Flow[A, C]` — plain composition, no stack.
- `func RAG[In, Out any](s *gohan.Stack, retriever types.Tool, answer gohan.Flow[[]types.Block, Out]) gohan.Flow[In, Out]` — the retriever runs as a governed `ReadOnly` tool, its blocks pass `StageToolResult` and enter assembly as a `ContextProvider`; `In` renders through the answer flow's input mapping. ADR-0191 fixes the table's loose `retriever` wording to `types.Tool`.
- `func Judge[In any](s *gohan.Stack, profile string, rubric string) types.Decider[In, float64]` — one `Extract`-style call returning a score in `[0,1]`; the rules decider's confidence semantics are unchanged; `std/evals` judges stay separate and are not imported.
- `func Refine[Out any](s *gohan.Stack, generate gohan.Flow[[]types.Block, Out], judge types.Decider[Out, float64], threshold float64, maxIterations int) gohan.Flow[[]types.Block, Out]` — the iteration cap is mandatory (`openspec/specs/subflows/spec.md:62`); a zero or negative cap is refused at construction.
- Spec repair: the requirement at `openspec/specs/flow/spec.md:130-131` becomes "the governed single-call recipes are `Extract`, `Classify` and `Quarantine`; the composition recipes (`Route`, `Pipeline`, `MapReduce`, `Fork`, `RAG`, `Judge`, `Refine`) compose them and the agent flow". The table at `:101` is corrected to the shipped `MapReduce[In, Mid, Out](child, reduce, opts...)` and gains a `Fork` row matching `std/flow/fork.go:57`. No shipped signature changes.

**2. Summarize policy surface (`m4-flow-recipes`, `context` delta).**

- `chains.PromptSet` (`core/chains/explain.go:12`) gains `Compaction string`; `PromptFields` reflection covers it automatically; `std.DefaultPrompts` gains the canonical compaction instruction.
- `std/context` ships the prompt-backed default source: `type SummaryModel func(context.Context, SummaryRequest) ([]types.Block, error)`, `SummaryRequest{Instruction string; History stores.History; Profile types.ModelProfile}` and `func PromptSummaries(set chains.PromptSet, call SummaryModel) SummarySource`. The instruction is `set.Compaction`; no literal summary instruction ships anywhere else.
- `type SummarizePolicy struct { TargetTokens int; KeepRecent int }` and `type SummarizePolicySource interface { SummarizePolicy(ctx context.Context, p types.ModelProfile) (SummarizePolicy, error) }` live in `std/context`, with the option `WithSummarizePolicySource(src)`.
- Shipped state this replaces: `Summarize` has no policy and a nil source is inert (`Compact` returns an error, `std/context/summarize.go:24,59`), so both the default source and the policy surface are new. A nil policy source keeps the caller-driven behavior. Guarded and audited behavior is unchanged.

**3. Skills (`m4-skills`).**

- `std/skills` implements the normative contract at `openspec/specs/skills/spec.md:13-46` unchanged: `SkillMeta`, `Skill`, `SkillSource`, `New`, the filesystem source and rules L1–L3, trust, required tools, manifest and prompt hygiene.
- `core/aliases.go` gains `type ContextProvider = types.ContextProvider`; the alias is additive and makes the spec name `gohan.ContextProvider` resolve.
- Frontmatter parsing uses a restricted YAML subset: flat `key: value` scalars plus one string-list key `required_tools`. ADR-0192 records the subset and its failure mode.
- `std/telemetry/metrics.go` gains `gohan.skill.loaded`, `gohan.skill.rejected` and `gohan.skill.resource_reads` beside the existing registrations. `gohan.tool.manifest_drift{source="skill"}` reuses the pinned-manifest surface in `std/manifest.go`.

**4. PromptSource (`m4-langfuse-prompts`).**

- The port lands in `core/types` exactly as `openspec/specs/telemetry/spec.md:55-65` declares it: `PromptSource interface { Prompt(ctx context.Context, name, label string) (Prompt, error) }` and `Prompt{Name, Label, Version, Text string}`.
- The resolver (TTL cache, required embedded fallback, sticky session-hash variant selection) lives in `std/telemetry`.
- `gohan.PromptRef{Name, Label}` plus the Build option `WithPromptSource(src)`; `AgentSpec.Instruction` accepts a literal or a `PromptRef`.
- `adapter/langfuse` implements `PromptSource` over the prompt-management HTTP API, a `SkillSource` returning `Untrusted` skills (`openspec/specs/skills/spec.md:41`), eval export through the shipped `types.RecordSink` (`core/types/telemetry_export.go:281`) and a dataset provider returning `[]evals.Case`. ADR-0193 amends ADR-0067's `evals.Sink` name to `types.RecordSink`; no new sink type is introduced. ADR-0066 stands: there is no Langfuse Go SDK, so the client is stdlib `net/http` and telemetry stays OTLP in `adapter/otel`.

**5. Evals import (`m4-evals-import`).**

- `func FromFeedback(store stores.FeedbackStore, sessionID, name string) ImportOption` and `func IncludeOperator() ImportOption` in `std/evals/record.go`, extending the shipped `Import(ctx, stores.History, ...ImportOption) ([]Case, error)` (`std/evals/record.go:36`). `stores.History` carries no session identity, so the option carries the store, the session and the entry name explicitly.
- Feedback reads through the shipped `stores.FeedbackStore` (`core/stores/feedback.go:30`: `Feedback(ctx, sessionID) ([]Feedback, error)`); operator turns are identified by `types.OriginOperator` (`core/types/message.go:35`) and are skipped unless `IncludeOperator()` is set.
- Spec repair: `openspec/specs/release/spec.md:58-59` is corrected to the shipped `Import` shape; `gohan.eval.score` labels are reconciled to `{flow, variant, judge}` so `std/evals/record.go:87` carries `variant`.

**6. OpenFeature (`m4-openfeature-flags`).**

`adapter/openfeature` implements `types.Flags` over `github.com/open-feature/go-sdk v1.20.0`. The SDK's `ProviderResolutionDetail` carries `Reason`, `Variant` and `FlagMetadata` and no evaluation instant; `FromDefault` derives from the reason and `EvaluatedAt` is the adapter's own observation instant for a successful evaluation and the zero time otherwise, so `types.Freshness{EvaluatedAt, FromDefault}` never presents a silent SDK default (`openspec/specs/flags/spec.md:44`). Tests use the SDK memory provider. No `core` or `std` change.

**7. AG-UI (`m4-agui-transport`).**

- `types.AssistantMessage` (`core/types/event.go:44`) gains `MessageID string`, populated by the assistant-message producers themselves — `core/drive_model_journal.go:88`, `core/drive_turn.go:720`, `core/flow.go:93` and `core/session_takeover.go:143` — so the value is the id `SessionLog.Append` assigned, not an adapter-side guess.
- `ForkSession` lands as the spec-named conversation seam: it wraps the shipped `stores.SessionForker.Fork` with `Continue` (regenerate) and `Send` (edit), the semantics `openspec/specs/flow/spec.md:113` already describes. The name stays as `openspec/specs/agui/spec.md:135` uses it.
- The adapter implements the full event catalog and rules at `openspec/specs/agui/spec.md:35-60` over `net/http` SSE and WebSocket. No third-party AG-UI Go package is pinned; the wire types are adapter-owned and ADR-0196 records them.

**8. HTTP API (`m4-httpapi`).**

- `api/gohan.yaml` is OpenAPI 3.1 and enumerates exactly the resources listed at `openspec/specs/interop/spec.md:46`.
- `adapter/httpapi` is generated with ogen v1.25.0 (`//go:generate go run github.com/ogen-go/ogen/cmd/ogen ...`), generated code committed.
- `NewHandler(stack *gohan.Stack, auth Authenticator) http.Handler` panics without an authenticator (rule 4).
- `task api:check` gains the document-versus-generated-server divergence check (ADR-0197), closing the gap at `docs/design/compatibility.md:59,69`.
- Multitask header, `Idempotency-Key`, problem+json, webhook egress and healthz/readyz follow rules 1–5.

**9. flowdef (`m4-flowdef-core`).**

- `core/flowdef` holds the definition model plus the `Lang`, `ExprLang`, `Program` and `DefinitionParser` ports exactly as `openspec/specs/languages/spec.md:24-82` declares them. `Definition` stays illustrative-tier in the spec; ADR-0198 fixes the concrete step struct shape.
- `std/flowdef` ships the JSON/YAML front-end on the standard library only.
- One restricted-YAML parser serves both `std/skills` and `std/flowdef` from `std/internal/yamlmini`; ADR-0192 and ADR-0198 both record it.
- `std/flow.Compile(def flowdef.Definition, opts ...CompileOption) (gohan.Flow[flowdef.Data, flowdef.Data], error)` maps steps onto the shipped recipes.
- Build-time validation replaces the spec's non-existent `stack.RegisterFlow` with the shipped definition registry (`WithNativeAgent` plus flows and tools resolved by name); ADR-0198 amends `openspec/specs/languages/spec.md:86`.
- `ErrLangNotAdmitted` is added to `core/types` with a `messages` error-catalog row; `tools/gen_types_index.py:50-63` fails the index otherwise.
- `ScriptLang` is refused in v1.

**10. CEL (`m4-cel-expressions`).** `adapter/cel` over `github.com/cel-expr/cel-go v0.33.2`. It declares `Deterministic|StepLimit|TypeCheck`; `Cost()` derives from the compiled program's AST size, the runtime budget is enforced through CEL cost limits, and a reference to a host call is rejected at `Compile`.

**11. Lispico (`m4-lispico-frontend`).** `adapter/lispico` over `github.com/victorzhuk/go-lispico v0.18.0`. The definition front-end parses Lisp s-expressions into the identical canonical `flowdef.Definition`, which is what the two-front-ends scenario asserts. The `ExprLang` is admitted with the fail-closed dialect `core.NewDialect(core.DialectSpec{Base: core.BaseEmpty, Vocab: map[string]string{}})` with nil `Adapters`: the non-nil empty `Vocab` is what admits no builtin, because a nil vocabulary leaves every registered builtin callable. The engine's default dialect is Common Lisp, so the restricted dialect is passed explicitly with `runtime.WithDialect`. `core.WithEvalResourceLimits(ctx context.Context, maxReductions, maxAllocBytes int) context.Context` maps `ExprBudget.Steps` to reductions and `Bytes` to allocations; both are `int`, so no conversion is needed. It declares `Deterministic|StepLimit`. ADR-0200 closes Q22 positively.

**12. Jev (`m4-jev-decider`).** The contract is frozen: `Decider[S, D]`, schema-typed output, probability to `Confidence`, fail-closed on error, `gohan.decide` span. The transport is a blocked admission: no official API documentation or endpoint exists (Q1). Tasks author the contract and cassette-shaped wire fixtures; the live rows stay unchecked with the unblock condition "official Jev API documentation and endpoint supplied", following `2026-11-16-m2-e2b-sandbox`. `support-triage` uses the LLM decider path meanwhile, which the catalog permits (`docs/design/scenarios.md:184`).

**13. Examples (`m4-example-processes`).** Five new directories per the catalog rows at `docs/design/scenarios.md:184-194`: `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review`, `catalog-enrichment`. Each has a runnable service, fixtures, a scripted-model offline acceptance test, a README requirement map and the depguard rule the existing examples carry. `Taskfile.yml` `examples:run` gains them. `.github/workflows/live.yml` adds a `schedule:` trigger plus `workflow_dispatch`, never pull requests, with provider-secret jobs and the live-engine legs. Blocked admission is recorded for the three `performance.live-*` legs (infrastructure absent), the provider-live legs of every example (no credentials in the repository or in CI) and the Jev live leg. ADR-0204 reconciles the milestone exit: the offline floor is every catalog example green through `task examples:test`; live legs are gated by the scheduled workflow and carry blocked-admission markers until infrastructure and credentials exist.

**14. Port check (`m4-spec-types-portcheck`).** `tools/gen_types_index.py` gains a port-method-set table emitted from the spec interface blocks and diffed against shipped method sets extracted through the existing `tools/apicheck` symbol machinery (the D1 precedent in `openspec/changes/m2-api-freeze/design.md:24-26`). `task spec:types` fails on drift. ADR-0203 records it and closes the gap at `docs/design/compatibility.md:60`. No frozen port changes.

### Registry drift

Rows whose exact-id subtest already passes must lose `deferred_to`, per the convention recorded in `archive/2026-11-16-m3-deferred-assertions/tasks.md` 1.2. The reconciliation is an umbrella implementation task, verified against `task spec:coverage` output and never against a remembered list:

- 8 ADR-0184 `release` rows (`openspec/scenarios.json:1770-1816`);
- 5 `flags` rows (`:1935-1963`);
- 19 `interop` MCP rows (`:1368-1466,2700-2710`);
- every `subflows` row with a passing subtest.

The three `performance.live-*` rows (`:1110-1126`) keep their M3 deferral and blocked admission: external Kafka, Temporal and Camunda/Zeebe infrastructure exists neither in the repository nor in CI (`archive/2026-11-16-m3-s3-loadtest/lane-report.md`). `subflows.child-events` keeps its recorded blocked state; the remedy is backlog-tracked (`docs/backlog.md:16`).

### Shared-file serialization

Authoring is parallel because each child owns a disjoint change directory and a disjoint ADR file. Implementation serializes these files, one child at a time: `openspec/scenarios.json`, `docs/design/types.md`, `Taskfile.yml`, `CHANGELOG.md`, `go.work`, `core/aliases.go`, `core/types/event.go`, `std/telemetry/metrics.go`, `docs/overview.md`.

## Frozen contracts

These are the edges the children must not move.

1. **Scenario registration.** Ids are proposed in `design.md` only. `openspec/scenarios.json` is written by the child's implementation task 1.1 with `origin` = child slug and `deferred_to: "M4"`. Authoring never touches the registry.
2. **ADR ownership.** Child N owns `docs/adr/0NNN-*.md` and the `Amended by` pointer in the ADR it amends: 0191 amends 0070, 0193 amends 0067, 0198 amends 0084, 0200 amends 0085. The pointer edit belongs to the child owning the amending ADR. No child touches ADR-0204.
3. **No frozen port method changes.** Every addition is an optional surface, a new adapter or a struct field. A required port addition needs a new decision before authoring.
4. **Spec deltas only.** A child amends `openspec/specs/**` through its `specs/<capability>/spec.md` delta, never by editing the live spec. Main specs sync at admission.
5. **Blocked admission.** A row that cannot be evidenced stays unchecked and names its exact unblock condition. A blocked row is never ticked, never skipped silently and never counted as passing.
6. **External pins.** Verified on 2026-11-17: `github.com/cel-expr/cel-go v0.33.2`, `github.com/open-feature/go-sdk v1.20.0`, `github.com/ogen-go/ogen v1.25.0`, `github.com/victorzhuk/go-lispico v0.18.0`. Re-verify against the module proxy at implementation admission and record the actual pin; no silent upgrade. The four pins were re-verified against the module proxy and the tagged sources on 2026-11-17: `cel-go v0.33.2`, `go-sdk v1.20.0`, `ogen v1.25.0` and `go-lispico v0.18.0` are all published.
7. **English and clean output.** Artifacts, comments and commit messages carry no tooling or process references.

## Risks

- **Definition model saturation.** `core/flowdef` is the only new core package; if its step vocabulary grows past the spec's ten verbs, stop and amend the languages spec instead of widening the struct.
- **Adapter count.** Seven new modules multiply the workspace pin matrix. `task adapters:verify` and `go.work` serialization are the guard.
- **Generated code.** ogen output is committed; a regenerated diff that touches unrelated handlers means the document drifted and must be fixed at `api/gohan.yaml`.
- **Examples and credentials.** Live legs cannot run in the repository. Treating a cassette pass as a live pass is the failure mode ADR-0204 exists to prevent.
- **Restricted YAML.** A hand-rolled subset parser rejects inputs a full parser accepts. The failure must be loud and named, never a silently dropped key.

## Migration Plan

No migration: every change is additive until its own admission. The milestone closes when the umbrella's integration acceptance is met at the recorded blocked floor (ADR-0204).
