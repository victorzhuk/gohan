# Tasks

## 1. Child changes

Each child is an independently reviewed OpenSpec change in this directory with its own `tasks.md`, deltas and scenario ids. This umbrella tracks only the M4 outcomes below. The shared contract is `design.md`.

- [x] 1.1 `m4-flow-recipes` — `Route`, `Pipeline`, `RAG`, `Judge`, `Refine`, the corrected recipe surface and table, and the Summarize policy surface.
  - observed: archived at `openspec/changes/archive/2026-11-17-m4-flow-recipes`.
- [x] 1.2 `m4-skills` — `std/skills`, the filesystem source, the two meta-tools, the skill metrics and the `ContextProvider` alias.
  - observed: archived at `openspec/changes/archive/2026-11-17-m4-skills`.
- [x] 1.3 `m4-langfuse-prompts` — the `PromptSource` port, the resolver, `adapter/langfuse` and the preset binding.
  - observed: archived at `openspec/changes/archive/2026-11-18-m4-langfuse-prompts`.
- [x] 1.4 `m4-evals-import` — `FromFeedback`, `IncludeOperator`, the eval metric labels and the spec-text repairs.
  - observed: archived at `openspec/changes/archive/2026-11-17-m4-evals-import`.
- [x] 1.5 `m4-openfeature-flags` — `adapter/openfeature` and provider-truth freshness.
  - observed: archived at `openspec/changes/archive/2026-11-17-m4-openfeature-flags`.
- [x] 1.6 `m4-agui-transport` — the SSE and WebSocket transports, `AssistantMessage.MessageID` and `ForkSession`.
  - observed: archived at `openspec/changes/archive/2026-11-18-m4-agui-transport`.
- [x] 1.7 `m4-httpapi` — `api/gohan.yaml`, the ogen server, the authenticator and the divergence check.
  - observed: archived at `openspec/changes/archive/2026-11-18-m4-httpapi`.
- [x] 1.8 `m4-flowdef-core` — `core/flowdef`, the JSON/YAML front-end, `std/flow.Compile` and Build admission.
  - observed: archived at `openspec/changes/archive/2026-11-19-m4-flowdef-core`.
- [x] 1.9 `m4-cel-expressions` — the CEL expression language with cost and type checking.
- [x] 1.10 `m4-lispico-frontend` — the Lisp definition front-end and the restricted expression mode.
- [x] 1.11 `m4-jev-decider` — the decider contract and its blocked transport admission.
  - observed: archived at `openspec/changes/archive/2026-11-17-m4-jev-decider`; the live transport row stays unchecked there with its exact unblock condition.
- [x] 1.12 `m4-example-processes` — the five catalog examples and the scheduled live workflow. Archived at `openspec/changes/archive/2026-11-19-m4-example-processes`; the provider-live, load, Jev, `pool/day`, same-transaction and MCP legs stay unchecked there with their unblock conditions.
- [x] 1.13 `m4-spec-types-portcheck` — the port-method-set clause in `task spec:types`.
  - observed: archived at `openspec/changes/archive/2026-11-17-m4-spec-types-portcheck`.

## 2. Frozen contracts for the children

Fixed in `design.md` before authoring. They do not change without a new decision.

- Child table, ADR numbering 0191-0203 and administrative ADR-0204 are fixed in `design.md`. ADR numbers do not move.
- Scenario ownership: every one of the 45 `deferred_to: M4` rows belongs to exactly one child, per the ownership map in `design.md`. The new ids proposed by the children are listed there with their owning capability.
- Registration convention: ids are proposed in each child's `design.md` and registered in `openspec/scenarios.json` only at that child's implementation task 1.1, with `origin` = child slug and `deferred_to: "M4"`.
- Shared files serialize during implementation, one child at a time: `openspec/scenarios.json`, `docs/design/types.md`, `Taskfile.yml`, `CHANGELOG.md`, `go.work`, `core/aliases.go`, `core/types/event.go`, `std/telemetry/metrics.go`, `docs/overview.md`. Authoring runs in parallel because each child owns a disjoint change directory and a disjoint ADR file.
- No frozen port method changes. Every addition is an optional surface, a struct field or a new module.
- `m4-flowdef-core` restates the existing `languages` requirement verbatim, because a MODIFIED block replaces the whole requirement and may not drop a scenario. That restatement carries `languages.same-definition-two-front-ends`, which `m4-lispico-frontend` also states in its own ADDED requirement. Sync merges by requirement name, so both texts land; at closure the duplicate scenario block is collapsed so each id appears in exactly one requirement, and the asserting change stays `m4-lispico-frontend`.
- A blocked row stays unchecked and names its exact unblock condition. A blocked row is never ticked, skipped silently or counted as passing.

## 3. M4 integration acceptance

- [x] 3.1 Run `task spec:gate GATE=M4` across all modules.
  Acceptance: `missing_in_scope` equals the recorded blocked floor — the three `performance.live-*` legs, `subflows.child-events` and whatever the children record as blocked — and each blocked id carries a recorded admission state.
  - baseline: before implementation, `task spec:gate GATE=M4` reports `summary registered=820 subtests=2989 covered=771 missing=49 missing_in_scope=49 unregistered=0 failed_legs=0` and exits 1. The 49 are the 45 `deferred_to: M4` rows the children own plus the three `performance.live-*` legs and `subflows.child-events`. The command exits 1 on any nonzero in-scope count, so the closure target is the admitted floor, not zero.
  - observed: `task spec:gate GATE=M4` reports `summary registered=836 subtests=3390 covered=832 missing=4 missing_in_scope=4 unregistered=0 failed_legs=0`, naming exactly `performance.live-camunda-invoice-under-load`, `performance.live-kafka-refunds-under-load`, `performance.live-temporal-travel-under-load` and `subflows.child-events`. Every gate leg is green (`failed_legs=0`) and no unregistered id is reported. The command exits 1 because `tools/spec_coverage.py` fails any nonzero in-scope count; four is the admitted floor, and none of the four is reported passing.
  - rationale: ADR-0204 sets the M4 exit target to the recorded blocked floor rather than zero, because the gate exits 1 on any nonzero in-scope count.
  - evidence: the three `performance.live-*` legs stay blocked on external Kafka, Temporal and Camunda/Zeebe infrastructure (`openspec/changes/archive/2026-11-16-m3-s3-loadtest/lane-report.md`, "Live-engine legs — blocked admission"); `subflows.child-events` stays blocked on run-adoption of child events (`docs/backlog.md`). The child-level blocked live rows that the offline legs cover by registered id — the e2b sandbox credential rows, the Jev live transport row and the provider-live example rows — remain recorded in their own archives with their unblock conditions.
- [x] 3.2 Verify every catalog example green offline.
  Acceptance: `task examples:test` passes across all twelve catalog examples at `docs/design/scenarios.md:180-194`, including the five this milestone adds, with no example skipped.
  - evidence: `task examples:test` reports twelve packages ok, and `task examples:run` exercises all twelve mains offline through the extended `DIRS` list.
- [x] 3.3 Verify the scheduled live workflow exists and its live legs are admitted as blocked.
  Acceptance: `.github/workflows/live.yml` carries a `schedule:` trigger and `workflow_dispatch`, never a pull-request trigger, and every live leg that cannot run names its external prerequisite instead of claiming a pass.
  - evidence: `.github/workflows/live.yml` triggers on `schedule` (cron `17 3 * * *`) and `workflow_dispatch` only; the nine provider-live steps guard on the mapped `PROVIDER_API_KEY_SET` flag, the four live-engine steps guard on `!cancelled() && vars.<ENGINE>`, and each prints its unblock condition and exits nonzero if enabled without a real leg.
- [x] 3.4 Reconcile the scenario registry drift.
  Acceptance: every row whose exact-id subtest passes has lost `deferred_to`, verified against `task spec:coverage` output rather than a remembered list; the three `performance.live-*` rows keep their M3 deferral and blocked admission, and `subflows.child-events` keeps its recorded blocked state.
  - observed: `openspec/scenarios.json` holds 836 rows; of the 297 rows that carried `deferred_to`, 293 lost it — M0.5 9, M1 105, M2 57, M3 80, M4 42 — because each id's exact subtest passed in the gate run (`covered=832`); the four missing ids keep `deferred_to: "M3"`. Beyond the removed deferral keys the document is unchanged: every other value and the key order compare equal to the previous revision.
  - observed: `task spec:coverage` exits 0 with `summary registered=836 subtests=3304 covered=791 missing=45 missing_in_scope=0 unregistered=0 failed_legs=0`. Its 45 missing rows are the four floor ids plus 41 postgres and redis ids that only the `-tags full` gate legs exercise, because `spec:coverage` runs those two modules without `-tags full` (`Taskfile.yml:35-36`); `task spec:gate GATE=M4` covers all 41 through the full legs.
  - evidence: the drift named in `design.md` (the reconciliation rule and its per-milestone counts); the two command results.
- [x] 3.5 Run `task spec`, `task lint`, `task test` and `task api:check` on the merged tree.
  Acceptance: all four exit 0, the types index is regenerated without unrelated churn, and `[Unreleased]` covers every shipped behavior.
  - observed: `task spec` exits 0 with an unchanged types index and the default M0.5 gate at `missing_in_scope=0` (`registered=836 subtests=3390 covered=832 missing=4 unregistered=0 failed_legs=0`); `task lint` reports `0 issues.` on all four legs with golangci-lint v2.14.0, the version CI pins (`.github/workflows/ci.yml:42`); `task test` is green across 82 packages including `examples`; `task api:check` exits 0 with the root compatible with `v0.3.0`, `adapter/otel` compatible with `adapter/otel/v0.1.0`, and every untagged module skipped as having no baseline. `[Unreleased]` already covers every shipped M4 surface: the recipes, `std/skills`, prompt resolution and Langfuse, eval import, OpenFeature, AG-UI, the HTTP API, flow definitions, CEL, Lispico, the Jev decider, Redis, MCP and the five examples.
  - evidence: the four command results; `.github/workflows/ci.yml:42`; `CHANGELOG.md` `[Unreleased]`.
