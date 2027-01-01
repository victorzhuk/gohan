# Grill 6 findings (2027-01-01)

Baseline: `8253a94` plus the std-security first round `fc9c371` (uncommitted at review start, committed during the run). Method: eight read-only lenses over the current tree; no runtime checks. Exclusions: rows already fixed in the Grill 5 ledger, admitted scope limits in archived Wave 1-3 tasks, and `core/stores` uncommitted `memory_schema.go`/`optional.go` (owned by the std-security lens). Backlog overlaps are tagged `[backlog]`; newly discovered defects `[new]`; missed task clauses `[task-gap]`.

Disposition summary:

| Lens | New findings | Task issues | Disposition |
|---|---|---|---|
| std-security (GrillStdSec) | 13 | 13 | Reopened tasks in `repair-std-security-and-governance`; Wave 5 closeout |
| core (GrillCore) | 7 | 0 | New change `repair-core-recovery-followups` |
| std policies (GrillStdPol) | 9 | 0 | New changes `repair-declarative-replay` (4), `repair-std-settlement-and-accounting` (5) |
| storage (GrillStorage) | 6 | 7 | Amended `repair-storage-and-postgres-qualification` tasks |
| provider/runtime (GrillProvLang) | 6 | 10 | Amended `repair-provider-adapters` and `repair-runtime-and-language-adapters` tasks |
| interop (GrillInterop) | 7 | 6 | Amended `repair-interop-and-transport-adapters` tasks |
| sandbox/examples (GrillSandbox) | 5 | 9 | Amended `repair-sandbox-adapters-and-examples` tasks and design |
| specs/tooling (GrillSpecs) | 5 | 3 | 1 into settlement change, 1 editorial via ADR-0261, 1 fixed (CHANGELOG), 1 doc fix (archive notes), 1 recorded correction |

GrillSpecs task issues duplicate GrillStorage 3.2 (cascade tracking), GrillProvLang runtime 2.2/2.3 (empty backend bytes) and provider 5.1 (root handoff); counted once.

## std-security follow-ups (Wave 5, in repair)

All 13 folded into reopened tasks 1.1, 2.1, 2.2, 3.2, 4.1-4.4, 5.1 of `repair-std-security-and-governance`; design addendum "Grill 6 follow-up decisions" records the fix shapes. Tasks 1.2, 1.3, 3.1 hold.

- **quality-1** (high, task-gap) — Explicit notice-lane client can be ignored. `std/notify/notify.go:165-174` rejects unbindable sinks only under `WithEgressPolicy`; a caller-supplied policy-resolved client with a non-binding Notifier or nil binder still delivers through original wiring at `:252`. Task 1.1.
- **quality-2** (high, task-gap) — Pinned skill validation does not cover executed bytes. `std/skills/scripts.go:53-69` hashes from Load then opens Resource separately; `fs.go:140-160,315-330` opens a new execution handle. Intermediate-directory symlink checks (`fs.go:176-192`) are separate from open. Task 2.1.
- **quality-3** (high, task-gap) — Custom detectors cannot redact nested content. `std/redact/redact.go:94-113` flattens only default-detector input; `:196-223` cannot translate child spans. Nested regression (`redact_test.go:237`) uses default detectors only. Task 3.2.
- **quality-4** (high, task-gap) — Memory redaction can persist invalid JSON and leaves `args.ID` unredacted. `std/notes/memory.go:167-185` writes RawMessage without validation; `core/stores/optional.go:121-125` accepts it; read fails at `:222-228`. Contrary to `redaction/spec.md:110`. Task 4.1.
- **quality-5** (med, task-gap) — Memory read replaces provenance and duplicates per origin. `memory.go:230-248` vs `working-state/spec.md:71` (`OriginTool{memory_read}` with attached sources). Consolidation keeps only top-level origins (`memory.go:63-74`, `consolidate.go:68`). Task 4.1.
- **quality-6** (med, task-gap) — Notice passes reserve unrelated notices before filtering. `notify.go:188-227` claims then filters; `core/stores/runs_notices.go:184-203` hides claims from other lanes for the lease interval. Task 1.1.
- **quality-7** (med, task-gap) — Taint index rebuilt per hook call; shared fragments rescan segments. `taint.go:52-78` vs `taint/spec.md:46` (once per turn); `:211-234` stores presence without positions. Task 2.2.
- **quality-8** (med, task-gap) — `Notes.Provide` byte cap recognizes only `<gohan:secret:`; redactor emits entity tokens (`redact.go:410-413`). `notes.go:224-242`. Task 4.1.
- **quality-9** (med, task-gap) — `read_output` caps unqualified reads and trims requested ranges, breaking `tools/spec.md:353,545` and `working-state/spec.md:161`. `read_output.go:84-107`; `examples/data-analyst/main_test.go:188-221` adapted to the broken cap. Task 4.2.
- **quality-10** (med, task-gap) — `read_file` uses the inline cap as hard bound; oversized files fail before spill-to-ref (`sandbox/spec.md:93`). `sandbox.go:231-242`, `output.go:37-40`. Task 4.3.
- **quality-11** (med, task-gap) — Release passes the original context to `CompleteWorkspaceCleanup`; cancellation can reject completion after Close. `handles.go:210-220` vs detached pattern at `:259-263`. Task 4.3.
- **quality-12** (med, task-gap) — `Spec.Timeout` advertises the original value for unset/negative inputs while running `defaultTimeout`. `exec.go:71-90`; test reads the private field (`exec_test.go:272-275`). Task 4.4.
- **quality-13** (low, task-gap) — Denial tests prove settlement by immediate re-claim, which cannot distinguish acknowledgement from a live claim. `dispatcher_test.go:279`, `egress_policy_test.go:108`. Task 1.1.

Non-std edits reviewed: `core/stores` `ValidateMemoryValue` export justified (std/notes schema check at the store boundary); `docs/design/types.md` `ClientBinder` row is generated from an exported interface not declared in a normative spec (see corrections); data-analyst page-cap adaptation reconciled under task 4.2.

## Core recovery seams (new change `repair-core-recovery-followups`)

- **core-1** (high, new) — Consumed-checkpoint recovery can resume under human control. `core/recover.go:134-169` acquires the resume lease without the session gate or a control read; `session_takeover.go:217-233` cancels only a run live at takeover. Distinct from the fenced preempted pass (`recover_preempted.go:80-105`).
- **core-2** (high, new) — Approval argument edits save unredacted checkpoint data. `core/resume.go:589-598,1050-1067` encodes edited args without redaction; the original suspension redacts both representations (`lifecycle_suspend.go:169-174`).
- **core-3** (high, new) — A batch with two suspending children loses one continuation. `runtime/runtime_schedule.go:50-59,78-99` returns one error; `runtime_batch.go:128-142` settles the other slot as `not_executed`; `drive_turn.go:1287-1325,1374-1398` persists the placeholder though the child parked under a real token.
- **core-4** (high, new) — Sibling history write failure publishes an unusable parent suspension. `drive_turn.go:1333-1352` joins the append failure with `SuspendError` before installing the pending queue/slot binding (`:1374-1398`); `drive_lifecycle.go:395-414` saves the incomplete state; `resume.go:1006-1024` cannot select the child slot.
- **core-5** (med, new) — Recovery can acquire a lease after shutdown drained. `recover.go:134-169,271-289` checks shutdown before the gate wait; `recover_preempted.go:70-105` consumes a token and acquires a lease without a shutdown check; registration at `recover.go:343-348` happens later.
- **core-6** (med, new) — Nested resume counts restored child cost twice in ancestor rows. `chains/limits.go:135-152,214-234` adopts the full child cost seed though the parent row already includes it; token lineage subtracts restored seeds, cost lineage adds the whole total; `:314-324` + `resume.go:860-871` persist the inflated lineage.
- **core-7** (med, new) — Preempted recovery reports success after store errors. `recover_preempted.go:42-58,99-103` treats every `PendingInput`/`SuspensionToken`/`ConsumeIf` error as absence/contention; lease acquisition at `:105-114` already distinguishes them.

## Std policy seams (new changes)

`repair-declarative-replay` owns std-1..4 (`std/flow/defrun.go`, `core/definition_options.go`); `repair-std-settlement-and-accounting` owns std-5..9 plus specs-tooling-1/2.

- **std-1** (high, new) — Declarative listen drops external delivery on Resume/Recover. `std/flow/defrun.go:630-637` reads satisfaction only from `AgentRun.Input`; resume/recover pass nil (`core/resume.go:787`, `core/recover.go:491`); `applyResume` routes only to pending tool calls (`resume.go:1296-1314`) and listen leaves that list empty (`defrun.go:639-658`).
- **std-2** (high, new) — Declarative journal call IDs collide across runs and try branches. `defrun.go:387-392,417-422` uses definition+path without run identity; catch discriminates only the suspension path (`:90-92,176-185`); journal keys by session+ID (`std/journal.go:141-143,187-195`).
- **std-3** (high, new) — Nested definition cannot call a child-declared tool. `core/definition_options.go:326-355,384-420` binds only own-step tools; child resolves from the parent run (`defrun.go:310-322,400-409`).
- **std-4** (high, new) — Recursive declarative calls bypass workflow bounds. Admission checks target existence, not cycles (`definition_options.go:466-517`); `defrun.go:101-116,310-322` invokes without depth/cancellation checks.
- **std-5** (high, new) — One inconclusive Verify blocks later authoritative checks. `std/verify.go:48-61` persists Unknown as completed and skips later reads; recovery/terminal reconciliation reuse the key (`core/recover.go:321-326`, `drive_turn.go:1910-1925`); the Unknown entry appears in the uncertainty scan (`core/stores/journal_memory.go:237-256`). Existing witness checks one inconclusive call only (`std/journal_shield_repair_test.go:235-264`).
- **std-6** (med, new) — Prefix cache charges uncached suffix at cache rates. `std/assembly.go:495-514` places history/turn/new input after the final `CacheBreak`; `:274` estimates the whole request; without provider cache counters the full estimate becomes cached/write tokens (`core/chains/limits.go:653-666`), crossing `cache/spec.md:48,70`.
- **std-7** (med, new) — Spool drain omits retained destination records. `BacklogRetain` keeps the stream but removes the registration (`std/telemetry/spool_delivery.go:1057-1060`); Flush/Shutdown count only registered workers (`:660-680,853-887`); the retained-backlog test discards the Shutdown count (`spool_regression_test.go:391-413`).
- **std-8** (med, new) — Online judge retries do not charge usage on terminal errors. `std/evals/online.go:686-701` retries; `callJudge` returns before reading usage from an error chunk (`:717-738`).
- **std-9** (med, new) — Structured validation rounds large integers across bounds. `std/structured/validate.go:193-221` converts int64 values and bounds to float64; 9007199254740993 passes `max:"9007199254740992"`; `Partial` decodes exactly then accepts (`partial.go:19-31`).

## Wave 4 task amendments (folded into active tasks)

### Storage (`repair-storage-and-postgres-qualification`)

Findings storage-1..6 and seven task issues folded into tasks 2.1, 2.2, 3.2-3.5, 4.1, 4.2, 5.2, 6.1:

- **storage-1** (high, new) — PG session cursors return another owner's metadata after ID reuse. Cursor items store only `session_id` (`migrations/00005_output_claims.sql:42-48`); continuation reloads by ID alone (`session.go:1535-1537,1589-1623`). Task 3.4.
- **storage-2** (high, new) — Subject erasure deletes outputs of held sessions. Both output stores remove claims without excluding held IDs (`adapter/postgres/outputs.go:112-125`, `core/stores/outputs.go:142-158`) vs `redaction/spec.md:155-159`. Tasks 2.2, 3.2.
- **storage-3** (high, new) — PG session removal can exhaust its own pool. `EraseSessions` probes a live lease on a second connection while the tx and query are open (`erasure.go:140-189`, `runs.go:664-671`). Task 3.2.
- **storage-4** (med, new) — Memory removal reports success after dependent failure. `removeLocked` discards cascade errors; `Delete` returns nil unconditionally (`session_memory.go:646-678,742-746`). Task 2.1.
- **storage-5** (med, new) — Time-based expiry can leave an interior replay gap all three backends serve silently. Caller timestamps expire interior sequences; reads compare only cursor vs oldest (`core/stores/events.go:267-322`, `adapter/postgres/events.go:233-264,313-319`, `adapter/redis/events.go:93-130,224-247`); shared fixture uses chronological batches (`testkit/storetest/event_log.go:188-245`). Tasks 2.2, 3.3, 5.2, 6.1.
- **storage-6** (med, new) — Redis expiry keeps events strictly before a sub-millisecond cutoff. Index timestamp and cutoff truncate to ms (`adapter/redis/events.go:64-83,185-193,233-243`). Task 5.2.
- Task issues: 2.1 context anchor is `core/stores/erasure.go:334,398` (not session_memory) + sentinel parity; 3.2 cascade tracking into durable retry records + memory `checkSubtreeLocked`; 3.5 rollback count is 26 (not 18) + `reapGrace` vs retention horizon (`reap.go:38-53`); 4.1 snapshot wraps shared `reconcileHistoryAll` (CutoverHistory path) + `WorkspaceMeta` anchor; 4.2 fresh-session admission for fenced `Runs.Start` + migration version coexistence with staged 00013; 6.1 replace the existing PG `CheckpointsLifetime` witness (already bound) + retarget output fork witness to last-claim subject erasure.

### Provider/runtime (`repair-provider-adapters`, `repair-runtime-and-language-adapters`)

- **prl-1** (high, new) — Anthropic commits completed siblings from a truncated batch. `adapter/anthropic/stream.go:159-195` emits completed blocks before resolving truncation; `core/drive_turn.go:609-625,646-655` can queue them without a retry. Provider task 4.2.
- **prl-2** (high, new) — ADK replay strips the live context imported tools require. `adapter/adkgo/runtime.go:286,412-418,558-570` wraps with plain `types.WithToolUse`; `tool_bridge.go:150-154` refuses; fresh dispatch preserves it (`runtime.go:520`). Runtime task 2.2.
- **prl-3** (med, new) — Eino usage can reduce settled totals. Negative completion/cached counts accepted (`foreign_model.go:427-428,540-547`); `core/chains/limits.go:464-484,491-501` sums without validation. Runtime task 2.3.
- **prl-4** (med, new) — Eino retains all streamed text; no aggregate staging cap. `foreign_model.go:410,437-491,558-564`. Runtime task 2.3.
- **prl-5** (med, new) — Langfuse forwards raw ingestion errors into diagnostics. `client.go:126` Basic Auth credential; `export.go:159-172` returns server messages unchanged; `std/telemetry/spool_delivery.go:283-287` uses permanent messages. Runtime task 3.4.
- **prl-6** (med, new) — OpenAI cache subcounts can exceed `PromptTokens`. `stream.go:48-55,550-572` clamps ordinary input but keeps oversized cache categories. Provider task 3.2.
- Task issues: ADR-0257/0258 unwritten (tasks 1.1 gate); unary error envelope redaction (`unary.go:66-68`) and single-choice validation (`unary.go:70-74`); Anthropic endpoint helper anchors `compact.go:72,79`; provider 5.1 root publication/pin bumps/isolated `adapters-verify`; Eino runtime bridge identity (`runtime.go:479-494,512-524`); empty required backend bytes for ADK (`runtime.go:164-166,180-182`) and Eino (`runtime.go:108-110,124-126`); jev emitted keyword names + `minItems`/`maxItems`/`minProperties`/`maxProperties` + numeric enum `json.Number` matching.

### Interop (`repair-interop-and-transport-adapters`)

- **interop-1** (high, new) — AG-UI resume not bound to the host-authorized thread. `server.go:242-267` vs `agui/spec.md:61`; affects SSE independently of WebSocket authorization. Task 3.1.
- **interop-2** (high, new) — Operation keys alias across threads. Unescaped delimiter join (`input.go:25`, `server.go:284-286`, `sse.go:80-99`); start/reconnect trust the match without lineage verification. Task 3.2.
- **interop-3** (med, new) — Detached MCP tasks outlive leases and stay working. No lease renewal (`tasksserver.go:103-123,155-163,197`); completion after expiry cannot finish the row. Task 2.3.
- **interop-4** (med, new) — MCP task lookup not owner-bound. Empty tenant namespace, no owner check (`server.go:185-199`, `tasksserver.go:59-67,103-111,186-207`). Task 2.3.
- **interop-5** (med, new) — HTTP ContinueSession can acknowledge another session's run. Tenant-wide match before admission, no session check (`runs.go:66-76,125-131,441-459`). Task 4.1.
- **interop-6** (med, new) — One failed catalog fetch latches the catalog empty. `catalog.go:45-60,94-100` marks started before first success. Task 2.1.
- **interop-7** (low, new) — `/healthz` 503 problem response absent from OpenAPI. Auth before routing (`handler.go:61-68`, `problem.go:81-90`, `api/gohan.yaml:975-991`). Task 4.2.
- Task issues: remove empty-`accept` approval fallback + propagate launch errors (`server.go:298-314,413-422`); narrow body-size clause to `MaxBytesError` classification (oversize 413 already witnessed); refresh `tasksclient.go:94-109,149` and `catalog.go:65` anchors; cursor must replay mapper state (not only frame index) + SSE size-error clause + `ws.go:45` decoder; SSE stops on first write error; task-lifecycle delta missing for the proposal's MCP cancellation/result parity claim.

### Sandbox/examples (`repair-sandbox-adapters-and-examples`)

- **sbx-1** (high, new) — E2B Exec can hang before its deadline starts. `workspace.go:63-85` removes caller cancellation from Start; `envd.go:61,218-239` has no client timeout; blocked stdin delays timeout handling without signaling the started process (`workspace.go:113-118,226-237`). Task 1.2.
- **sbx-2** (med, new) — Docker request timeout can override `MaxExecTime`. Applied only when request timeout is zero (`workspace.go:203-213`) vs `sandbox/spec.md:96`. Task 2.2.
- **sbx-3** (med, new) — Anchor timeout cleanup targets the workload container. `killGroup` always uses `w.containerID` (`workspace.go:175-179,297,335-350`) vs the 10s administration bound (`sandbox/spec.md:532`). Task 2.2.
- **sbx-4** (med, new) — Docker can return partial output as complete. Attach-copy error dropped (`workspace.go:248-252,272-281,320-325`). Task 2.2.
- **sbx-5** (med, task-gap) — Proposed adapter caps lose overflow before sandbox routing. Design specified cap+`Truncated`; `std/sandbox/sandbox.go:194-198` consumes the flag for stdout only and `output.go:41-53` stores only returned bytes vs `sandbox/spec.md:227`. Design amended: spill sanitized overflow, per-stream `Truncated`. Tasks 1.2, 2.2.
- Task issues: `DeniedAddress` parity semantics (`core/types/tool_egress.go:51-67,73-82`); same-host TLS-downgrade refusal + `Factory.Recorder` wiring (`factory_test.go:26-39`); Start/stdin deadlines; shared timeout kill leg needs probe control + independent deadline (`testkit/sandboxtest/egress.go:86-95`); remove stale data-analyst binding (`scenario_bindings.json:1473-1484`); Camunda global anchor is `fixtures.go:108-119`; ops-agent catalog row (`docs/design/scenarios.md:135`) vs README/test reality.

## Specs, tooling, docs (GrillSpecs)

- **specs-tooling-1** (med, new) — Cache hit `version` cannot reach sinks. `cache/spec.md:81` requires it; `std/assembly.go:413` emits it; telemetry allow-list (`telemetry/spec.md:87`) and registration (`std/telemetry/metrics.go:86-93,196-197,269-270`) reject it. Owner: `repair-std-settlement-and-accounting` via ADR-0261 + telemetry delta.
- **specs-tooling-2** (low, new) — Chains failover parenthetical omits `class` and misnames the endpoint key. `chains/spec.md:453` vs `telemetry/spec.md:87,133`; code already matches telemetry (`metrics.go:70-72`, `std/route/fallback.go:304-306`). Editorial alignment under ADR-0261.
- **specs-tooling-3** (low, new) — Unreleased notes omitted Wave 3 runtime fixes (RAG stack governance, lossless numeric patches). Fixed: CHANGELOG `[Unreleased]` now covers them.
- **specs-tooling-4** (low, new) — Grill 5 order lacked archive handoff. Fixed: archive notes added to `IMPLEMENTATION_ORDER.md`.
- **specs-tooling-5** (low, new) — Archived recipes evidence says one post-v1 deferral; two existed at `dd71d3a` (`scenarios.json:646,652`; `docs/overview.md:111-112` correct). Recorded correction below; frozen archive unchanged. Coverage is computed independently of the milestone filter (`tools/spec_coverage.py:437-446`); the recorded zero missing-in-scope stands.

Cross-checks passed: ADR-0256..0259 free (highest existing 0260); Wave 4 backlog counts match (storage 7, runtime/language 5, interop 2, sandbox 1, provider 0; 15 promoted remain, 5 retained); all 11 Wave 4 delta IDs unique and unregistered; `stores.bloat-bound` and six `engines.*` IDs already exist; exceptions empty; overview counts match (1,176 total, two post-v1); all seven cited recipes exist; `Continue` discriminator, erasure scope, checkpoint fields match specs and code.

## Corrections to frozen records

- Grill 5 ledger `docs/design/review-2026-12-28-grill5-findings.md:298` says 15 legacy `errors.As` calls; the verified count is 16 (12 in `examples/`, 4 in `tools/`), matching commit `117e960` and sandbox task 3.3.
- Archived `2027-01-01-repair-std-runtime-policies-and-recipes/tasks.md:47` says one scenario deferred; two entries carried `deferred_to: post-v1` at `dd71d3a`.
- `docs/design/types.md:967` lists `ClientBinder` (exported `BindClient` interface) with no normative spec declaration. The generated row alone does not contradict `skip_specs: true`; a future spec declaration should name it when the egress contract next changes. `[backlog]` candidate, low.
