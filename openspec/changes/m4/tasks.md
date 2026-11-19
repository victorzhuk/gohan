# Tasks

## 1. Child changes

Each child is an independently reviewed OpenSpec change in this directory with its own `tasks.md`, deltas and scenario ids. This umbrella tracks only the M4 outcomes below. The shared contract is `design.md`.

- [ ] 1.1 `m4-flow-recipes` — `Route`, `Pipeline`, `RAG`, `Judge`, `Refine`, the corrected recipe surface and table, and the Summarize policy surface.
- [ ] 1.2 `m4-skills` — `std/skills`, the filesystem source, the two meta-tools, the skill metrics and the `ContextProvider` alias.
- [ ] 1.3 `m4-langfuse-prompts` — the `PromptSource` port, the resolver, `adapter/langfuse` and the preset binding.
- [ ] 1.4 `m4-evals-import` — `FromFeedback`, `IncludeOperator`, the eval metric labels and the spec-text repairs.
- [ ] 1.5 `m4-openfeature-flags` — `adapter/openfeature` and provider-truth freshness.
- [ ] 1.6 `m4-agui-transport` — the SSE and WebSocket transports, `AssistantMessage.MessageID` and `ForkSession`.
- [ ] 1.7 `m4-httpapi` — `api/gohan.yaml`, the ogen server, the authenticator and the divergence check.
- [ ] 1.8 `m4-flowdef-core` — `core/flowdef`, the JSON/YAML front-end, `std/flow.Compile` and Build admission.
- [x] 1.9 `m4-cel-expressions` — the CEL expression language with cost and type checking.
- [x] 1.10 `m4-lispico-frontend` — the Lisp definition front-end and the restricted expression mode.
- [ ] 1.11 `m4-jev-decider` — the decider contract and its blocked transport admission.
- [x] 1.12 `m4-example-processes` — the five catalog examples and the scheduled live workflow. Archived at `openspec/changes/archive/2026-11-19-m4-example-processes`; the provider-live, load, Jev, `pool/day`, same-transaction and MCP legs stay unchecked there with their unblock conditions.
- [ ] 1.13 `m4-spec-types-portcheck` — the port-method-set clause in `task spec:types`.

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

- [ ] 3.1 Run `task spec:gate GATE=M4` across all modules.
  Acceptance: `missing_in_scope` equals the recorded blocked floor — the three `performance.live-*` legs, `subflows.child-events` and whatever the children record as blocked — and each blocked id carries a recorded admission state.
  - baseline: before implementation, `task spec:gate GATE=M4` reports `summary registered=820 subtests=2989 covered=771 missing=49 missing_in_scope=49 unregistered=0 failed_legs=0` and exits 1. The 49 are the 45 `deferred_to: M4` rows the children own plus the three `performance.live-*` legs and `subflows.child-events`. The command exits 1 on any nonzero in-scope count, so the closure target is the admitted floor, not zero.
- [x] 3.2 Verify every catalog example green offline.
  Acceptance: `task examples:test` passes across all twelve catalog examples at `docs/design/scenarios.md:180-194`, including the five this milestone adds, with no example skipped.
  - evidence: `task examples:test` reports twelve packages ok, and `task examples:run` exercises all twelve mains offline through the extended `DIRS` list.
- [x] 3.3 Verify the scheduled live workflow exists and its live legs are admitted as blocked.
  Acceptance: `.github/workflows/live.yml` carries a `schedule:` trigger and `workflow_dispatch`, never a pull-request trigger, and every live leg that cannot run names its external prerequisite instead of claiming a pass.
  - evidence: `.github/workflows/live.yml` triggers on `schedule` (cron `17 3 * * *`) and `workflow_dispatch` only; the nine provider-live steps guard on the mapped `PROVIDER_API_KEY_SET` flag, the four live-engine steps guard on `!cancelled() && vars.<ENGINE>`, and each prints its unblock condition and exits nonzero if enabled without a real leg.
- [ ] 3.4 Reconcile the scenario registry drift.
  Acceptance: every row whose exact-id subtest passes has lost `deferred_to`, verified against `task spec:coverage` output rather than a remembered list; the three `performance.live-*` rows keep their M3 deferral and blocked admission, and `subflows.child-events` keeps its recorded blocked state.
- [ ] 3.5 Run `task spec`, `task lint`, `task test` and `task api:check` on the merged tree.
  Acceptance: all four exit 0, the types index is regenerated without unrelated churn, and `[Unreleased]` covers every shipped behavior.
