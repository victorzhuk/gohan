# gohan — overview

The capability specs under `openspec/specs/` each carry their own version — from the `v1.0 baseline` specs restructured from gohan-spec v0.13 on 2026-09-29 to `stores` at v1.11 — and evolve independently through their ADRs. This file is the map; it is not normative.

## 1. Purpose

gohan fixes the **structure and flow** of AI features in Go services — boundaries, governance, identity, durability, telemetry — and delegates **loop execution** and **capabilities** (models, tools, decisions, graphs) to adapters: a native runtime, cloudwego/eino, google adk-go, and others.

The design target is evolution without rewrites: a service starts as a small, clean-architecture Go service with mocks and a plain API call, grows into enterprise integrations and highload production, and later adopts eino graphs or adk-go workflows — while domain, use cases, tool implementations and transport stay untouched. Only infrastructure wiring changes.

### Goals

- G1. Business code depends on its own ports; gohan provides one stable seam behind them: `Flow[In, Out]` and `Conversation`.
- G2. Governance (permissions, scopes, guards, budgets, limits, journaling, telemetry) is a property of components and applies under any runtime or graph.
- G3. Mix components across adapters: e.g. eino graph + adk-go model + Jev decider in a guard.
- G4. Production semantics out of the box: exactly-once tool effects, single-use resume tokens, session concurrency safety, verified identity, fail-fast configuration.
- G5. Never defeat inference-layer optimizations (prefix caching, batching, constrained decoding); expose their knobs.
- G6. Deterministic testing: scripted models, conformance suites for runtimes, stores and chains.

### Non-goals

- Realtime bidirectional audio / voice (use adk-go live APIs directly).
- Document ingestion / indexing pipelines (retrieval is a Tool or a graph node).
- An ACL engine (gohan carries identity; downstream services enforce).
- A scheduler or queue (gohan exposes a `Waker` port).
- Inference engine features (gohan configures them, never implements them).
- Prompt management UI; agent-to-agent transfer-of-control handoffs (sub-flows are typed `FlowAsTool` calls, see `subflows`). Human operator control ships through `TakeOver`, `HandBack` and `OperatorSend`.


## 2. Principles

1. Domain and use cases never import gohan.
2. One seam (`Flow` / `Conversation`), many implementations.
3. Governed = passed through gohan. Governance travels with the component, not with the loop.
4. One middleware primitive per component, one canonical order.
5. Concurrency guarantees live in store port contracts, not in documentation.
6. Identity is ambient and verified; the model never supplies it.
7. Configuration is data (profiles) plus strategies at real variation points only; validated at startup.
8. Every seam that would be a breaking change later exists now, even with one implementation.
9. **No hidden behavior.** Core adds no middleware and no prompt text on its own. Every step in a chain is a named value you can print, remove or reorder; every harness-authored string is an exported value you can read and replace. `Explain` shows exactly what will run and what the model will see.
10. Presets are ordinary code. `std` ships the recommended chains as short functions meant to be read and copied, not trusted.
11. Pay only for what a call needs: `ReadOnly` tools skip journaling and shielding; a turn with no tools or only read-only tools makes one history write, a turn with idempotent or side-effect tools makes two, and each retry turn appends once more.


## Where things are

| Path | Holds |
|---|---|
| `openspec/specs/<capability>/spec.md` | Normative contract and requirements per capability (below) |
| `docs/adr/` | architecture decision records numbered consecutively from 0001 (D1–D89 from the monolith, 0090+ from later grill rounds) |
| `docs/design/types.md` | generated index of every normative type, function and sentinel error with its defining capability |
| `docs/design/` | Architecture, module layout, Go baseline, compatibility policy (normative), adapter mappings, inference layer, reference scenarios, testing, evidence, risks |
| `openspec/changes/` | Change proposals with task lists and design notes; completed changes are archived under `openspec/changes/archive/`, and `openspec/changes/IMPLEMENTATION_ORDER.md` records the integration order |
| `AGENTS.md`, `openspec/project.md` | Entry point and conventions for implementing agents: reading order, rules, commands, definition of done |
| `docs/archive/gohan-spec-v0.13.md` | The pre-split monolith, kept for history only |

## Capabilities

<!-- scenario-counts:begin -->
| Capability | Title | Scenarios |
|---|---|---|
| `agui` | Client transport: AG-UI | 18 |
| `assembly` | Context assembly | 3 |
| `build` | Strategies and Build | 9 |
| `cache` | Cache contract | 9 |
| `chains` | Chains, prompts and Explain | 35 |
| `context` | Context management | 49 |
| `decider` | Decider | 6 |
| `engines` | External engines, dedup and run states | 18 |
| `flags` | Feature flags | 7 |
| `flow` | Flow and Conversation | 62 |
| `guards` | Guards and provenance | 11 |
| `identity` | Identity, approval and run trees | 32 |
| `interop` | Interop: MCP client and server | 23 |
| `languages` | Embedded languages and definitions | 10 |
| `lifecycle` | Retirement, schema evolution and cost | 7 |
| `limits` | Run limits and uncertainty | 30 |
| `messages` | Messages and blocks | 18 |
| `model` | Model and profiles | 113 |
| `performance` | Harness performance budgets | 9 |
| `permission` | Permission gate and approvals | 27 |
| `recovery` | Crash recovery | 26 |
| `redaction` | Redaction, erasure and residency | 20 |
| `release` | Release safety: shadow runs, release identity, evals | 41 |
| `routing` | routing | 9 |
| `runtime` | Runtimes and stepper | 82 |
| `sandbox` | Sandboxed execution | 64 |
| `skills` | Skills | 18 |
| `smoke` | No spec dir: send through each constructor | 1 |
| `stores` | Store ports | 136 |
| `streams` | Events, cancellation and streams | 30 |
| `structured-output` | Structured output | 23 |
| `subflows` | Sub-flows | 31 |
| `suspension` | Suspension and resume | 9 |
| `taint` | Information-flow control (taint) | 21 |
| `telemetry` | Telemetry and prompt sources | 27 |
| `tools` | Tools | 65 |
| `working-state` | Durable working state | 15 |
<!-- scenario-counts:end -->

Counts group every entry in `openspec/scenarios.json` by its `capability` field.

New capability specs require an approved proposal. Record candidates in the [backlog](backlog.md). The temporary ADR-0098 freeze ended at M4 ([ADR-0244](adr/0244-embedding-port.md)).

<!-- scenario-exceptions:begin -->
Total: 1114 scenarios in `openspec/scenarios.json`.

9 registered IDs have no scenario block in their owning capability spec; each carries a reviewed exception in `openspec/scenario_exceptions.json`:

- `context.compaction-fallback-oversized`: fallback added by a later change without a spec edit
- `context.compaction-fallback-required-nil-estimator`: fallback added by a later change without a spec edit
- `context.compaction-fallback-required-no-budget`: fallback added by a later change without a spec edit
- `context.compaction-measure-mismatch-failclosed`: fallback added by a later change without a spec edit
- `context.compaction-publication-survives-crash`: fallback added by a later change without a spec edit
- `context.compaction-stage-publishes`: fallback added by a later change without a spec edit
- `runtime.no-goroutine-leak`: conformance leak check bound to the runtime spec's leak requirement prose, not a Scenario: block
- `smoke.send-through-each-constructor`: constructor smoke check, never specified
- `stores.run-for-session-expired`: added by a later change without a spec edit
<!-- scenario-exceptions:end -->

<!-- scenario-deferred:begin -->
- `performance.live-camunda-invoice-under-load` deferred to `M3`
- `performance.live-kafka-refunds-under-load` deferred to `M3`
- `performance.live-temporal-travel-under-load` deferred to `M3`
- `tools.activation-persists-across-resume` deferred to `post-v1`
- `tools.governed-while-deferred` deferred to `post-v1`
<!-- scenario-deferred:end -->

Every ID is the name of the subtest covering it; `task spec:coverage` reports scenarios without tests and tests without scenarios. A row leaves the exception list when its block lands.

Each scenario also carries an `origin` label: a requirement heading of the archived v0.13 monolith (`R1`–`R14`, `R5a`–`R5y` — the archive is the only place those are written down), the ADR that added the scenario (`ADR-NNNN`), or the slug of the change that added it. Labels from later review rounds (`R35`–`R60`, `R52`, `RPERF`) name no written requirement list and are provenance only. A slug without a live change directory remains historic provenance. Acceptance is `deferred_to` plus `task spec:coverage`; never the label (ADR-0189).

## 12. Milestones

| M | Scope | Exit |
|---|---|---|
| M0 | **core**: types incl. `Origin`, `Seq`, error classes, `PromptSet`, chain-as-data + ordering validation, `Explain`, `StepError`, Flow/Conversation, native runtime, NewTool, scopes, Principal, run trees, suspension + Replay resume, `Runs` + `Recover` + `Inspect`, RunLimits, uncertainty surfacing, memory stores + EventLog, Build + profiles + fallback validation + manifest + tool policy, `ToolFilter`, OTel, scripted model, conformance (incl. leak checks) + storetest. **std**: canonical chains with `Applies` gating, gate, journal, shield, guards, StablePrefix + fencing + Truncate, ToolSchema + ValidateRepair, DefaultPrompts, presets | `task spec:coverage` clean at M0 — every scenario without a test carries `deferred_to` a later milestone; S1 green on the native runtime; performance baselines frozen (ADR-0135) |
| M0.5 | stability review gated by the three acceptance processes' offline scenarios against memory stores (ADR-0083, ADR-0136): core types/ports declared v1-candidate; ports and handles tagged; `task api:check` in CI; root `v0.2.0` published and local `v1.0.0` drafts retired (ADR-0173; `docs/design/compatibility.md` retains the historical plan) | API review doc merged; `kafka-refunds`, `temporal-travel`, `camunda-invoice` offline green |
| M1 | `taint` (`Capabilities`, `std/taint`, trifecta check) and `Verify`; `quickstart` and `excursions` S1–S2 examples; `std/redact` rules + HMAC `Redactor` + `EraseSubject`; sunset/successor validation; schema versions + upcaster registry + `storetest.Schemas`; cost tags; `std/cache` key builder + exact-match cache; structured-output hardening; adapter/openai (+vLLM), adapter/anthropic with error-class normalization and version reporting, adapter/postgres (all ports incl. AuditLog) + CompleteTx, limit.Local + breaker, class-based retry/fallback, router Static/ByLatencyClass, guards (all four stages) + output modes + fallback, tool/exec, Notes, OutputStore, Waker port, `Detached` + Attach, `std.ExplainHandler` | `tool/exec` and `std/redact` scenarios green; `conformance.Model` green for both provider adapters; S2 green incl. pod-kill test |
| M2 | adapter/eino: runtime, bridges, graph flow, Native resume; `sandbox` (port, `std/sandbox`, adapter/docker; `adapter/e2b` deferred past M2 — no credential, API URL or domain exists in-repo); `context` (projections, persisted compaction); `research-report` and `data-analyst` examples | `task spec:gate GATE=M2` reports `missing_in_scope=0`; `conformance.*` green on eino; S4 (graph) green; `research-report` done — `TestResearchReportOffline` green on its eleven non-skip subtests, with `tools.activation-persists-across-resume` and `tools.governed-while-deferred` skipped by their named unmet prerequisites (no native resume restores a per-run deferred-tool selection; no permission lookup is scoped to the assembled set), offline via `timeout 2m go -C examples run ./research-report` (`task examples:run`) and, as its own evidence, `timeout 2m go -C examples test -json -short -timeout 2m ./research-report/... -run '^TestResearchReportOffline$'`; the suite proves discovery, the two-source fan-out, the persisted compaction and the discovered definitions plus the note in the final assembled request, a projection that leaves the history version untouched, a detached run reattaching from a `Seq` cursor and a declared `types.RunLimits` ceiling refused over the wider fan-out, while the suspended `Replay` resume (the resumed leg reconstructs the persisted history and calls `Continue`), the harness-side accumulation of the per-source child costs into the parent total, the gap-free event delivery and its `MapReduce`, `RAG`, `Judge` and `subflows.collect-partials` prerequisites stay unasserted or unmet (M4, M4, M4, M3); both example lanes are done — `data-analyst` archived 2026-11-08 with its offline run and test suite green, its strict check superseded by the archive, and `research-report` strict-validated exit 0 with both offline runs green; `task api:check` clean against the frozen ports at `v1.0.0` (root and the landed `adapter/*` modules tagged, release order root then adapters) |
| M3 | `subflows`; `interop` (adapter/mcp client + server on 2026-07-28); `release` (shadow mode, `ReleaseManifest`); adapter/adkgo: runtime, bridges, workflow flows; postgres partitioning + lint + `storetest.Bloat`; adapter/redis (quota pools, admission, EventLog); Constrained structured output; S3 load test incl. disconnect storm and noisy-neighbor test | `conformance.*` green on all three backends; S3 green |
| M4 | `skills` (`std/skills`, the filesystem source, the meta-tools, adapter/langfuse `SkillSource`); `agui` (adapter/agui, SSE + WebSocket); the HTTP API (`api/gohan.yaml` with the ogen-generated adapter/httpapi); `release` feedback import; adapter/jev decider; adapter/openfeature; adapter/langfuse prompt source, skill source and datasets; `core/flowdef` + `std/flow.Compile` + the JSON/YAML front-end; adapter/cel; adapter/lispico (front-end + restricted ExprLang); `std/flow` recipes (`Route`, `Pipeline`, `RAG`, `Judge`, `Refine`) beside the shipped `Extract`/`Classify`/`Quarantine`/`MapReduce`/`Fork`; the summarize policy surface; the remaining examples (`support-triage`, `invoice-extraction`, `ops-agent`, `pr-review`, `catalog-enrichment`) | every catalog example green offline through `task examples:test` — twelve rows in the example catalog of `docs/design/scenarios.md`; `.github/workflows/live.yml` scheduled with `schedule:` and `workflow_dispatch`; every live leg that cannot run carries a blocked admission naming its infrastructure or credential prerequisite; no live leg claimed as passing (ADR-0204) |


## 13. Open questions

| Q | Question | Default |
|---|---|---|
| Q1 | Jev transport: official API vs OpenAI-compatible surface | official API once documented; until then `adapter/jev` ships its decider contract and wire fixtures with the transport as a blocked admission (ADR-0201) |
| Q2 | JSON schema derivation library for `NewTool` | resolved by ADR-0106: reflection walker in `core`, tag vocabulary `json`/`desc`/`enum`/`min`/`max`/`pattern`, no third-party library |
| Q3 | adk-go v2: exact constructor/config names, graph API, pause/resume payloads, session service and tool interfaces (source fetches disagree on the current v1 tag; the v2 module path and feature set are consistent) | target v2; `Replay` fallback; verify against the v2 tag pinned in `adapter/adkgo/go.mod` |
| Q4 | eino v0.9: adapter targets the `TypedChatModelAgent[*schema.AgenticMessage]` path (block-ordered, matches D57), not legacy `schema.Message`; calling `StatefulInterrupt` from inside a tool; `CheckPointStore` methods; graph introspection for `Check` | AgenticMessage path; Replay fallback; node builders without `Check` |
| Q5 | vLLM priority parameter and affinity header conventions in the target gateway | configurable per profile |
| Q6 | Default output guard window size and latency budget per class | 64 tokens; measure in S3 |
| Q7 | Parallel tool execution in native runtime | resolved by ADR-0114: batch protocol — gate all first, `ReadOnly` concurrent under `MaxParallelTools`, effects sequential, asks last, one result per call |
| Q8 | Session history retention defaults and purge scheduling | caller-driven `Purge` |
| Q9 | `PromptSource` selector for A/B: sticky by session hash vs per-request random; where the variant weight lives | sticky by session; weights in the source's label config |
| Q10 | Agent-to-agent handoff semantics beyond `FlowAsTool` | none planned; `FlowAsTool` is the surviving pattern upstream. Human operator control ships through `TakeOver`, `HandBack` and `OperatorSend` |
| Q26 | CaMeL-style planner: privileged model emits programs run by the `flowdef`/`ExprLang` runtime with variable-level capabilities | after the script tier (Q21); taint policy covers the agent loop until then |
| Q25 | Detached children with push-based completion (parent suspends `AwaitingExternal` keyed by child `RunID`; child outlives parent's request) | after v1; synchronous children only until then |
| Q19 | Whether `examples/` should be one module or one per example (build time vs isolation) | one module until CI time forces a split |
| Q20 | Engine-driven loops (engine calls `Step` inside activities): which engine first, and whether `State.Backend` bytes are acceptable in workflow history | later; Temporal first; keep `State` small, history in `SessionLog` |
| Q21 | Script tier: which route per language — deterministic replay (needs `Hermetic + Deterministic`), VM snapshot (`Snapshot`; WASM engines are adding host-driven suspension), or serializable continuations (`Continuations`; natural for a Lisp) — and which go-lispico changes each needs | later; declare capabilities honestly, admit nothing to `ScriptLang` until conformance exists |
| Q23 | NER/LLM detectors for the `Redactor`: which to ship as reference `Decider`s and their latency budget on the `Interactive` path | rules only in std; NER via adapter; measure in S3 |
| Q24 | Deprecation signal sources per provider (headers vs error bodies vs published schedules) | normalize per adapter; fixtures in conformance |
| Q22 | Whether go-lispico can expose a restricted evaluation mode with a step limit and no host bindings (needed for `ExprLang` admission) | Resolved: go-lispico v0.18.0 offers a fail-closed empty-base dialect plus `core.WithEvalResourceLimits`, so `adapter/lispico` ships the definition front-end and a restricted `ExprLang` (ADR-0200) |
| Q11 | Module path and license | resolved by ADR-0101: `github.com/victorzhuk/gohan`, Apache-2.0 |
| Q12 | Fingerprint canonicalization: which arg fields are "intent" (e.g. exclude free-text comments)? | full canonical JSON; `WithFingerprintFields` opt-in to narrow; the same fields define grant scope |
| Q13 | Attached-mode reconnect while the original run is alive: which pod serves `Attach` (affinity vs shared EventLog)? | shared `EventLog` (Redis) in S3; affinity optional |
| Q17 | Fencing format per provider (XML tags vs markdown) and its effect on prefix caching | XML-style tags; fence markers are static so the prefix stays stable |
| Q18 | Description guard: rules only or LLM/Jev decider at build time? | rules in core; decider optional; both logged in manifest |
| Q14 | Lease TTL and reaper cadence defaults | resolved by ADR-0102: constants in `stores` (30 s / 10 s / 60 s) |
| Q15 | Policy manifest export (`Stack.Manifest()`) for diff-able review in CI | resolved by ADR-0096: `ReleaseManifest` |
| Q16 | Fault-injecting test wrappers (`gohantest.Flaky`) | Resolved: `gohantest.Flaky` ships (`testkit/gohantest/faults.go`); the shadow runner is resolved by ADR-0096 |
