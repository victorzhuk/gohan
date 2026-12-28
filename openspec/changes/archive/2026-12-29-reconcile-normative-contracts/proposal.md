# Proposal

## Why

Baseline `4356bc5` has contract drift across capability specs, `docs/design/types.md`, `docs/design/architecture.md` §4.2a, and shipped Go code. Frozen v1 ports sit inside `(illustrative)` blocks (blinding `gen_types_index.py`), several shipped types/ports required by recovery and eval export are absent from their normative specs, eight scenarios lack `ID:` lines, nine active tests rely on `openspec/scenario_exceptions.json`, and depguard permits a transitive `core -> internal -> std/testkit` import path.

Findings owned here: `arch5-6`, `arch5-7`, `arch5-8`, `arch5-9`, `arch5-10`, `arch5-11`, `arch5-12`, `arch5-13`, `arch5-14`, `arch5-15`, `arch5-16`, `adp5-49`, `spec5-6`, `spec5-7`, `spec5-8`, `spec5-10`, `spec5-11` (`tools` `post-v1` notes), `spec5-12` (spec waiver/fence side), `spec5-19` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

## What Changes

- Split stale `// (illustrative)` markers out of normative port code blocks in `tools`, `runtime`, `flags`, `permission`, `languages`, and `redaction` specs so `gen_types_index.py` actively checks drift on all 12 frozen ports (`Tool`, `Runtime`, `Stepper`, `Flags`, `GrantStore`, `Redactor`, `RedactionMaps`, `Detector`, `Lang`, `ExprLang`, `Program`, `DefinitionParser`).
- Reconcile normative contracts with shipped Go interfaces and types:
  - `stores`: declare `RunSpendRecorder.RecordSpend`, `Run.Tokens`, `Checkpoint.RunID`, and discovery-only `Checkpoint.Token`; promote `stores.run-for-session-expired`.
  - `runtime`: declare `State.Foreign` (`*ForeignProgress`), `AgentRun.ModelEffect`, and `AgentRun.BatchEffect`; remove the 3 misplaced `v0.2.0` release/apicheck requirements and 6 ID-less scenarios; promote `runtime.no-goroutine-leak`.
  - `release`: absorb the updated release/API-check requirements from `runtime`; move `ShadowSuppressed` inside its normative Go block.
  - `telemetry` and `chains`: declare `SignalEval` and `ExportRecord.Eval` under schema version `1` with mixed-version rules; align `successor` and hedge metric labels (`gohan.hedge.fired`, `gohan.hedge.won`, `gohan.model.failover`) across `chains`, `lifecycle`, and `telemetry`.
  - `model`: resolve the HTTP 429 retry contradiction (`model/spec.md:387` vs `:960`) and clarify `EmbedFunc`/`TranscribeFunc` ownership (`core/chains` types, `std` middleware constructors).
  - `flow`, `suspension`, and `identity`: unify handoff on `*types.HandoffError`, add `...FlowOption` to `FlowFunc`, align `Approval` vs `ResumeInput` (`Verdict`, `ScopeTTL`) ownership, and separate internal context state from transport trust-boundary claims.
  - `assembly`: adopt the shipped function seam instead of unshipped `type Assembler interface`.
  - `flags`: fix `FlagSnapshot` type to `map[string]any`.
  - `subflows`: include `MaxTotalTokens` in per-tree limits.
  - `context` and `streams`: promote the 6 `context.compaction-*` exceptions into explicit scenario blocks; rehome `smoke.send-through-each-constructor` as `streams.send-through-each-constructor` and resolve the 2 ID-less scenarios in `streams/spec.md:327-345`.
  - `tools`: annotate `tools.activation-persists-across-resume` and `tools.governed-while-deferred` as `post-v1` deferred (matching `openspec/scenarios.json`).
- Apply editorial, typo, and waiver alignment edits across `messages`, `lifecycle`, `taint`, `languages`, and `routing` (documented in `design.md` and `tasks.md` under ADR-0252).
- Close the transitive `core -> internal -> std/testkit` import hole in `.golangci.yml` and `tools/lintbudget/`, and record `permission` default `MinConfidence = 1` and the temporary deprecated `ClassifyProviderError` exception in `docs/design/architecture.md` §4.2a.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `assembly`: adopt the shipped assembler function signature.
- `chains`: align hedge and failover metric declarations with the telemetry allow-list.
- `context`: promote the 6 `context.compaction-*` exception scenarios into normative blocks.
- `flags`: align `FlagSnapshot` value type with `runtime.FlagSnapshot` (`map[string]any`).
- `flow`: unify human handoff on `*types.HandoffError` and include `...FlowOption` on `FlowFunc`.
- `identity`: align `Approval.Verdict` ownership and distinguish trusted in-process setters from untrusted input.
- `model`: reconcile HTTP 429 opt-in retry wording and `EmbedFunc`/`TranscribeFunc` package ownership.
- `permission`: move `GrantStore` out of `(illustrative)` fences and align policy default notes.
- `release`: absorb updated API-check/release verification requirements from `runtime` and fence `ShadowSuppressed`.
- `runtime`: declare `State.Foreign`, `AgentRun` effect callbacks, `runtime.no-goroutine-leak`, and unfenced `Runtime`/`Stepper`.
- `stores`: declare `RunSpendRecorder`, `Run.Tokens`, `Checkpoint.RunID`/`Token`, and `stores.run-for-session-expired`.
- `streams`: resolve the 2 ID-less scenarios and rehome `smoke.send-through-each-constructor`.
- `subflows`: include `MaxTotalTokens` in per-tree limit accounting.
- `suspension`: align `ResumeInput` (`ScopeTTL`) and `*types.HandoffError` handoff contract.
- `telemetry`: declare `SignalEval`/`ExportRecord.Eval` and align `successor`/hedge label allow-lists.
- `tools`: unfence `Tool` and related frozen types, and mark the two `post-v1` deferred scenarios.

## Impact

- Reserves **ADR-0252** (one cross-cutting contract reconciliation ADR covering all main-spec edits and regenerated `docs/design/types.md`).
- Editorial/typo/block-split edits (no behavioral requirement changes) also touch `openspec/specs/messages/spec.md` (align error waivers at `:235` with `gen_types_index.py` and fix `ClassContentPolicy`), `openspec/specs/lifecycle/spec.md` (`ClassDeprecated`), `openspec/specs/taint/spec.md` (remove dead `openspec/changes/m1/design.md:239` link), `openspec/specs/languages/spec.md` (`cel.dev/cel-go` and split `(illustrative)` block), `openspec/specs/redaction/spec.md` (split `(illustrative)` block), and `openspec/specs/routing/spec.md` (title case heading).
- Touches `.golangci.yml`, `tools/lintbudget/`, and `docs/design/architecture.md` §4.2a.
- Empties `openspec/scenario_exceptions.json` once the 9 scenarios land in main specs.
- Zero runtime behavior changes; no Go production files edited except `tools/lintbudget/` fixtures if needed.
