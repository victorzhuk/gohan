# ADR-0204: M4 scope reconciliation

Date: 2026-11-17
Status: Proposed (`m4`)
Supersedes: none

## Context

The M4 stub was written before M3 closed and before `production-online-evaluation` pulled the minimum online slice forward. Recon against the tree on 2026-11-17 found the stub naming work that already ships and omitting work that does not exist yet:

- Shipped: `std/evals` shadow orchestration with datasets, the gate and the judges (`production-online-evaluation`, 25 release ids green); `Stack.FlowAsTool` (`core/flow_tool.go:118`, 24 `subflows` ids); `std/context.NewSummarize` (`std/context/summarize.go:46`); `gohantest.Flaky` (`testkit/gohantest/faults.go:36`); the `std/telemetry.Langfuse()` preset (`std/telemetry/convention.go:117`); all `flags.*` ids; `Stack.Health`/`HealthReport` (`core/health.go:23,55`).
- Missing: `std/skills`; seven adapters (`agui`, `httpapi`, `langfuse`, `openfeature`, `jev`, `cel`, `lispico`); `api/gohan.yaml`; `core/flowdef` with `std/flow.Compile`; the `Route`/`Pipeline`/`RAG`/`Judge`/`Refine` recipes; the `PromptSource` port with no implementation; the five remaining catalog examples; a scheduled live workflow.

The stub's exit line also overstated what the milestone can prove. It asked for the examples "green offline from cassettes and once live in the scheduled workflow" while naming eight examples, where the catalog at `docs/design/scenarios.md:180-194` holds twelve, and while no scheduled workflow exists in `.github/workflows/`. Three `performance.live-*` rows are already a recorded M3 blocked admission: their Kafka, Temporal and Camunda/Zeebe infrastructure exists neither in the repository nor in CI.

## Decision

1. The milestone scope is the corrected set above. Shipped items leave M4 and are not authored again.
2. The exit is the offline floor plus a named live path: every catalog example green through `task examples:test`, the scheduled workflow present with `schedule:` and `workflow_dispatch` triggers and no pull-request trigger, and every live leg that cannot run carrying a blocked-admission marker that names its external prerequisite. No live leg is claimed as passing.
3. `adapter/jev` ships its decider contract and its wire fixtures; the transport is a blocked admission because no official API documentation, endpoint or client exists (Q1). `support-triage` uses the LLM decider path meanwhile, which the catalog permits at `docs/design/scenarios.md:184`.
4. Q22 closes positively: `github.com/victorzhuk/go-lispico v0.18.0` offers a fail-closed empty-base dialect plus `core.WithEvalResourceLimits(ctx, maxReductions, maxAllocBytes)`, so `adapter/lispico` ships a definition front-end and a restricted `ExprLang` (ADR-0200).
5. Q16 closes: `gohantest.Flaky` ships, and the shadow runner is resolved by ADR-0096.
6. The three `performance.live-*` rows keep their M3 deferral and their blocked admission. The stub's M4 line double-claimed them; the live-workflow leg belongs to `m4-example-processes`, the assertions stay with the M3 record.

## Consequences

- The M4 gate target is a floor, not zero: the three live legs, `subflows.child-events` and whatever a child records as blocked. `tools/spec_coverage.py` exits 1 on any nonzero in-scope count, so the floor is written into the umbrella acceptance and read at closure from the admission records.
- Twelve examples, not eight, define the offline exit. The four examples the catalog places in M2 (`quickstart`, `excursions`, `research-report`, `data-analyst`) are already green; the five M4 rows plus `kafka-refunds`, `temporal-travel` and `camunda-invoice` complete the set.
- A live leg without infrastructure or credentials stays unproven. The milestone cannot be described as "live green" until the workflow runs against real providers.
- Five child changes lose scope they would otherwise have duplicated, and `m4-example-processes` carries the live-workflow leg alone.

## References

- `openspec/changes/archive/2026-11-20-m4/design.md` — the frozen child contract and the 45-id ownership map.
- `openspec/changes/archive/2026-11-16-m3/tasks.md` — the blocked-floor acceptance pattern this milestone copies.
- `openspec/changes/archive/2026-11-16-m3-s3-loadtest/lane-report.md` — the live-engine admissions.
- `docs/design/scenarios.md:180-194` — the example catalog.
- ADR-0200 — the Q22 closure.
