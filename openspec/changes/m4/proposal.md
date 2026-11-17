# Proposal

## Why

M4 is the surface milestone behind the M3 backend floor: the skills package, the AG-UI transport, the generated HTTP API, the language front-ends, the remaining `std/flow` recipes, the prompt and dataset adapters, the flags bridge, the feedback import, the five remaining catalog examples and the scheduled live workflow.

The stub's scope is stale. Recon against the tree found five items already delivered: `std/evals` shadow orchestration with datasets, the gate and the judges (`production-online-evaluation`, 25 release ids green); `Stack.FlowAsTool` with 24 `subflows` ids; `std/context.NewSummarize`; `gohantest.Flaky`; the `std/telemetry.Langfuse()` preset with all `flags.*` ids. Those leave this milestone. What remains is the missing surface: no `std/skills`, no `adapter/{agui,httpapi,langfuse,openfeature,jev,cel,lispico}`, no `api/gohan.yaml`, no `core/flowdef` or `std/flow.Compile`, no `Route`/`Pipeline`/`RAG`/`Judge`/`Refine` recipe, a `PromptSource` port with no implementation, and no scheduled live workflow.

M4 is authored behind the M3 floor. `openspec/changes/archive/2026-11-16-m3` closed with a four-id blocked admission; M4 does not reopen it.

## What Changes

- `std/flow` gains `Route`, `Pipeline`, `RAG`, `Judge` and `Refine`; the `flow` spec's recipe surface and recipe table are corrected to match what ships.
- `std/skills` arrives with the filesystem source, the two meta-tools and the `gohan.skill.*` metrics; `core/aliases.go` gains the `ContextProvider` alias the spec names.
- `telemetry` gains the `PromptSource` port, the resolver with its required embedded fallback and sticky variant selection, and `adapter/langfuse` over the prompt-management, skill and dataset HTTP APIs.
- `release` gains the feedback import (`FromFeedback`, `IncludeOperator`) and corrected spec text for the shipped `Import` shape and the eval metric labels.
- `adapter/openfeature` implements the `Flags` port with provider-truth freshness.
- `adapter/agui` serves the AG-UI event catalog over SSE and WebSocket; `types.AssistantMessage` gains `MessageID` and `ForkSession` lands as the conversation seam.
- `api/gohan.yaml` plus the ogen-generated `adapter/httpapi` deliver the REST and SSE surface, with the authenticator, multitask header, problem+json errors and readyz bindings.
- `core/flowdef` plus `std/flowdef` and `std/flow.Compile` deliver the definition model, the JSON/YAML front-end and the Build admission; `adapter/cel` and `adapter/lispico` supply the two expression languages and the second definition front-end.
- `adapter/jev` freezes the decider contract; its transport is a recorded blocked admission because no official API is documented.
- Five catalog examples ship with offline acceptance and a README requirement map; `.github/workflows/live.yml` adds the scheduled live legs.
- `tools/gen_types_index.py` gains the port-method-set check so a spec-declared method set cannot drift from the shipped ports.

## Children

| Child | Scope | Governing ADR |
|---|---|---|
| `m4-flow-recipes` | `Route`, `Pipeline`, `RAG`, `Judge`, `Refine`; flow-spec reconciliation; Summarize policy surface | ADR-0191 |
| `m4-skills` | `std/skills`, filesystem `SkillSource`, meta-tools, `gohan.skill.*` metrics, `ContextProvider` alias | ADR-0192 |
| `m4-langfuse-prompts` | `PromptSource` port, resolver, `adapter/langfuse`, langfuse preset binding | ADR-0193 |
| `m4-evals-import` | `FromFeedback`, `IncludeOperator`, eval metric labels, Import and sink spec-text repair | ADR-0194 |
| `m4-openfeature-flags` | `adapter/openfeature`, freshness exposure | ADR-0195 |
| `m4-agui-transport` | `adapter/agui` SSE and WebSocket, `AssistantMessage.MessageID`, `ForkSession` | ADR-0196 |
| `m4-httpapi` | `api/gohan.yaml`, ogen `adapter/httpapi`, authenticator, `api:check` document clause | ADR-0197 |
| `m4-flowdef-core` | `core/flowdef`, `std/flowdef` front-end, `std/flow.Compile`, Build admission | ADR-0198 |
| `m4-cel-expressions` | `adapter/cel` `ExprLang`, expression scenarios | ADR-0199 |
| `m4-lispico-frontend` | `adapter/lispico` front-end and restricted `ExprLang`; closes Q22 | ADR-0200 |
| `m4-jev-decider` | `adapter/jev` decider contract, transport blocked admission | ADR-0201 |
| `m4-example-processes` | Five catalog examples, scheduled live workflow, live-leg blocked admission | ADR-0202 |
| `m4-spec-types-portcheck` | `spec:types` port-method-set clause | ADR-0203 |

Each child is an independently reviewed change with its own tasks, deltas and scenario ids. This umbrella tracks their M4 outcomes and the integration acceptance. ADR-0204 records the milestone's scope reconciliation and exit.

## Capabilities

### New Capabilities

None. M4 extends existing capabilities; the adapter modules implement frozen ports and the new packages sit behind ports the specs already declare.

### Modified Capabilities

- `flow`: the five composition recipes, the corrected recipe surface and table.
- `context`: the compaction prompt in `chains.PromptSet`, the summarize policy source.
- `skills`: the package, the frontmatter subset and the metric registrations.
- `telemetry`: the `PromptSource` port, the resolver and the prompt, skill and dataset adapters.
- `release`: the feedback import, the corrected `Import` shape, the eval metric labels.
- `flags`: the OpenFeature bridge and provider-truth freshness.
- `agui`: the SSE and WebSocket transports, the assistant message id, the fork seam.
- `streams`: the assistant message id where the event catalog names it.
- `interop`: the document-first generated HTTP server and its divergence check.
- `identity`: the required authenticator on the generated surface.
- `languages`: the definition model, the compiled build path, the two expression languages and the Lisp front-end.
- `engines`: the pinned definition and the expression boundary.
- `decider`: the Jev decider contract.
- `messages`: the error catalog row for a refused language.

## Impact

Implementation touches `core` (the additive `flowdef` tree, the `ContextProvider` alias, `AssistantMessage.MessageID`, the `ErrLangNotAdmitted` sentinel), `std` (five recipes, `skills`, `flowdef`, `yamlmini`, `flow.Compile`, the prompt resolver, the eval import, the metric registrations), seven new adapter modules, `api/gohan.yaml`, five examples, the Taskfile and the workspace manifests. No frozen port method changes; additions arrive as optional surfaces, struct fields or new modules with their own ADR and a regenerated types index.

The milestone exit is reconciled by ADR-0204: every catalog example green offline through `task examples:test`, the scheduled live workflow present with its legs marked as blocked admissions until infrastructure and credentials exist, and the gate floor equal to the recorded blocked set. No live leg is claimed as passing.
