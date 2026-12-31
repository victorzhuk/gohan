# Grill 5 findings, 2026-12-28

Baseline: `master` `4356bc50b82d96156496f6841abf18f0f7747821`. Seven review lenses audited the repository across architecture/contracts, `core/`, `std/` governance and telemetry, `std/` policies and recipes, provider/runtime/interop/language/transport adapters, storage/sandbox/conformance suites, and specs/tooling/CI/examples. Items already marked fixed in [review-2026-11-30-final-grill-findings.md](review-2026-11-30-final-grill-findings.md) are excluded.

Source column tags findings as `new` or `backlog` (cross-referenced against [backlog.md](../backlog.md)). Every finding is assigned to one or more of 12 OpenSpec changes under `openspec/changes/` (see [IMPLEMENTATION_ORDER.md](../../openspec/changes/IMPLEMENTATION_ORDER.md#grill-5-implementation-order)).

## Totals

| Lens | Crit | High | Med | Low | Total |
|---|---:|---:|---:|---:|---:|
| Architecture and contracts | 0 | 3 | 10 | 4 | 17 |
| Core driver and runtime | 0 | 16 | 16 | 2 | 34 |
| `std/` governance, security, telemetry, evals | 6 | 22 | 12 | 6 | 46 |
| `std/` policies, routing, recipes, context, flowdef | 4 | 11 | 10 | 6 | 31 |
| Provider, runtime, interop, language, transport adapters | 0 | 10 | 36 | 7 | 53 |
| Storage, sandbox, conformance suites | 5 | 14 | 14 | 8 | 41 |
| Specs, tooling, CI, examples | 0 | 8 | 10 | 4 | 22 |
| **Total (pre-dedup across lenses)** | **15** | **84** | **108** | **37** | **244** |

## Architecture and contracts

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| high | `arch5-1`: invalid `Decision.Confidence` (`NaN`, `±Inf`, `<0`, `>1`) can authorize a tool call because `< minConfidence` and `<= 0` are false for `NaN`. | new | `core/types/decider.go:6-9`, `core/permission/gate.go:21-24,190-192,284-299`, `openspec/specs/permission/spec.md:27` | `repair-permission-authority-and-erasure` |
| high | `arch5-2`: `EraseSubject` accepts `ScopeSessionRead` for cross-subject destructive erasure. | backlog | `core/erasure.go:30-46,60`, `openspec/specs/identity/spec.md:97` | `repair-permission-authority-and-erasure` |
| high | `arch5-3`: `EraseSubject` silently skips unsupported non-session/grant erasers and clears pending records while data remains. | backlog | `core/erasure.go:46-60,68-97,104-118,125-151`, `openspec/specs/redaction/spec.md:103-105` | `repair-permission-authority-and-erasure` |
| med | `arch5-4`: `CompleteErasure` cannot distinguish recreated session generations for the same session ID. | backlog | `core/stores/erasure.go:31-36`, `core/erasure.go:142-148`, `openspec/specs/redaction/spec.md:103` | `repair-permission-authority-and-erasure` |
| med | `arch5-5`: PostgreSQL checks `session:read` in `Control` and `Load`, rejecting non-owner `Send` callers carrying `session:write`. | backlog | `openspec/specs/identity/spec.md:97`, `core/conversation.go:49-54,306-314,843-853`, `adapter/postgres/session.go:184-190,242,265-269,309,401-407` | `repair-storage-and-postgres-qualification` |
| med | `arch5-6`: `RunSpendRecorder` and `Run.Tokens` are undeclared in `openspec/specs/stores/spec.md` despite recovery relying on them. | new | `openspec/specs/limits/spec.md:53,240`, `openspec/specs/stores/spec.md:201-221,1400-1407`, `core/stores/runs.go:74-78`, `core/stores/runs_cost.go:13-22`, `docs/design/types.md:982,989` | `reconcile-normative-contracts` |
| med | `arch5-7`: normative `Checkpoint` omits `RunID` and discovery-only `Token`. | new | `openspec/specs/stores/spec.md:95-109`, `core/stores/checkpoint.go:53-59,74-76`, `core/recover.go:129,145`, `core/resume.go:520-526` | `reconcile-normative-contracts` |
| med | `arch5-8`: normative `runtime.State` omits `Foreign *ForeignProgress` and `AgentRun` omits `ModelEffect`/`BatchEffect`. | new | `openspec/specs/runtime/spec.md:33-42,65-76`, `core/runtime/runtime.go:28-50,83-93`, `docs/design/compatibility.md:114` | `reconcile-normative-contracts` |
| med | `arch5-9`: `telemetry/spec.md` omits `SignalEval` and `ExportRecord.Eval` required by `release/spec.md` while keeping schema version `1`. | new | `openspec/specs/telemetry/spec.md:150-155,240-253`, `openspec/specs/release/spec.md:188`, `core/types/telemetry_export.go:14-19,28-30,131-140`, `core/types/eval.go:97-113` | `reconcile-normative-contracts` |
| med | `arch5-10`: `identity/spec.md` puts `Verdict` on `types.Approval`; shipped code puts `Verdict` and `ScopeTTL` on `stores.ResumeInput`. | new | `openspec/specs/identity/spec.md:37-41,72,94-96`, `core/types/identity.go:94-100,175-179`, `openspec/specs/suspension/spec.md:40-46`, `core/stores/checkpoint.go:33-43` | `reconcile-normative-contracts` |
| med | `arch5-11`: `identity/spec.md` promises closed context isolation while setters are public and `std` installs principal/idempotency values. | new | `openspec/specs/identity/spec.md:99`, `core/types/identity.go:119-145`, `core/chains/limits_context.go:11-16,28-43`, `internal/tokenbound/tokenbound.go:11-20`, `std/assembly.go:336-337`, `std/journal.go:184-187` | `reconcile-normative-contracts` |
| med | `arch5-12`: normative `Assembler` interface does not exist; shipped surfaces accept function values. | new | `openspec/specs/assembly/spec.md:30-44`, `docs/design/types.md:20,805,895,901`, `core/native_options.go:27,101`, `core/runtime/runtime.go:86` | `reconcile-normative-contracts` |
| med | `arch5-13`: depguard permits `core -> internal -> std/testkit` transitive imports. | new | `docs/design/architecture.md:51,317`, `.golangci.yml:11-20,54-69`, `tools/lintbudget/testdata/module/internal/attemptkey/imports.go:3-12` | `reconcile-normative-contracts` |
| low | `arch5-14`: permission default `MinConfidence = 1` is missing from architecture §4.2a exceptions. | new | `core/permission/gate.go:82-85,157-163`, `docs/design/architecture.md:51-80` | `reconcile-normative-contracts` |
| low | `arch5-15`: deprecated `ClassifyProviderError` exception is omitted from §4.2a. | new | `core/types/model_profile.go:141-184`, `docs/design/architecture.md:51`, `docs/adr/0220-core-budget-exceptions-and-ownership.md:17` | `reconcile-normative-contracts` |
| low | `arch5-16`: normative `FlowFunc` omits variadic `...FlowOption`. | new | `openspec/specs/flow/spec.md:39`, `core/flow.go:23-26`, `docs/design/types.md:417` | `reconcile-normative-contracts` |
| low | `arch5-17`: local lightweight tag `adapter/postgres/v0.1.0` conflicts with `statusPending` in verifier and README. | new | `.git/refs/tags/adapter/postgres/v0.1.0`, `adapter/postgres/go.mod:8`, `tools/adapterverify/main.go:87,161`, `README.md:99` | `repair-gates-and-tooling` |

## Core driver and runtime

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| high | `core5-1`: idempotency replay (`Send`/`Continue`) skips session ownership check before `reattach`. | new | `core/conversation.go:350,827`, `core/conversation_continue.go:56`, `core/conversation_stream.go:80`, `openspec/specs/stores/spec.md:483` | `repair-permission-authority-and-erasure` |
| high | `core5-2`: duplicate added tool names in `NewNativeConversationWithTools` authorize the last registration and execute the first. | new | `core/native_conversation.go:40,316`, `core/native_effects.go:719,733` | `repair-permission-authority-and-erasure` |
| high | `core5-3`: native history appends and suspension checkpoints bypass configured redaction. | new | `core/stream_lifetime.go:97`, `core/drive_turn.go:652,1170`, `core/lifecycle_suspend.go:118`, `core/lifecycle_redaction.go:34` | `repair-permission-authority-and-erasure` |
| high | `core5-4`: full `streamHandoff` buffer blocks worker on `q.space.Wait()` when `StallGuard` fires. | new | `core/stream_stall.go:182,194`, `core/stream_lifetime.go:435,459`, `core/native_stall_test.go:97,166` | `repair-core-lifecycle-and-recovery` |
| high | `core5-5`: caller cancellation leaves shielded tool results out of history and fails terminal `Finish`/event appends. | new | `core/drive_turn.go:1170`, `core/drive_lifecycle.go:285,349`, `core/stream_lifetime.go:176` | `repair-core-lifecycle-and-recovery` |
| high | `core5-6`: native preemption checkpoints `batch` phase without `env.calls` / `Pending`, losing completed model tool calls. | new | `core/drive_turn.go:627,899`, `core/runtime/native.go:88`, `core/preemption.go:130`, `core/native_effects.go:131` | `repair-core-lifecycle-and-recovery` |
| high | `core5-7`: child suspension in a multi-call batch discards settled siblings and fails `chainResumeHead`. | new | `core/drive_turn.go:982,1007`, `core/resume.go:530,693,869` | `repair-core-lifecycle-and-recovery` |
| high | `core5-8`: chained resume substitutes originator principal for approver before calling `ResumeChild`. | new | `core/resume.go:140,475,715`, `core/flow_tool.go:174`, `core/recover.go:908` | `repair-permission-authority-and-erasure` |
| high | `core5-9`: `Continue()` equals `Approve()` (`VerdictApprove == 0`) and can approve a `HumanApproval` token. | new | `core/suspension.go:14,46`, `core/stores/checkpoint.go:24`, `core/resume.go:140,175` | `repair-permission-authority-and-erasure` |
| high | `core5-10`: decider error returns `Ask`, which a standing grant converts to `Allow`. | new | `core/permission/gate.go:247,284`, `openspec/specs/permission/spec.md:271` | `repair-permission-authority-and-erasure` |
| high | `core5-11`: crash recovery resets live-run turn, cost, and token budgets because progress is not persisted on ordinary turns. | new | `core/conversation.go:352`, `core/drive_turn.go:399`, `core/native_effects.go:234`, `core/lifecycle_suspend.go:159`, `core/recover.go:434,828` | `repair-core-lifecycle-and-recovery` |
| high | `core5-12`: `reconstructNativeRunning` counts prior-run and pending tool calls, then reserves the recovered batch again. | new | `core/recover.go:989`, `core/drive_turn.go:966`, `core/native_effects.go:169` | `repair-core-lifecycle-and-recovery` |
| high | `core5-13`: `LimitsState.ResumeBranch` omits the shared parent cost tree, dropping resumed child spend from parent `MaxCost`. | new | `core/chains/limits.go:225,501`, `core/lifecycle_suspend.go:162`, `core/resume.go:727` | `repair-core-lifecycle-and-recovery` |
| high | `core5-14`: concurrent recovery sweeps share a single `WithRecoveryRuntime` instance. | new | `core/build_options.go:284`, `core/recover.go:189,480`, `core/runtime/native.go:48,77` | `repair-core-lifecycle-and-recovery` |
| high | `core5-15`: takeover does not fence lease admission or conditionalize competing model handoff writes. | backlog | `core/conversation.go:306`, `core/resume.go:418,552`, `core/session_takeover.go:111`, `core/stream_lifetime.go:158` | `repair-permission-authority-and-erasure` |
| high | `core5-16`: `EraseSubject` silently skips unsupported non-session/grant erasers (overlaps `arch5-3`). | backlog | `core/erasure.go:60,68,125,146` | `repair-permission-authority-and-erasure` |
| med | `core5-17`: automatic preempted recovery resumes runs under `ControlHuman`. | new | `core/session_takeover.go:111`, `core/recover_preempted.go:57,67`, `core/resume.go:415` | `repair-permission-authority-and-erasure` |
| med | `core5-18`: recovery reapplies an already-persisted resume decision and hits `ErrVersionConflict`. | new | `core/resume.go:614,1020`, `core/recover.go:235,785,807` | `repair-core-lifecycle-and-recovery` |
| med | `core5-19`: `Recover` dereferences nil `Checkpoints` on preempted or stale `Resuming` candidates. | new | `core/recover.go:55,282,783`, `core/recover_preempted.go:38` | `repair-core-lifecycle-and-recovery` |
| med | `core5-20`: `Stack.runByID` swallows `ByID` errors as not-found. | new | `core/recover.go:128,665,677` | `repair-core-lifecycle-and-recovery` |
| med | `core5-21`: reaching `MaxToolCalls` permits another model call before stopping. | new | `core/drive_turn.go:374,1207`, `openspec/specs/limits/spec.md:76` | `repair-core-lifecycle-and-recovery` |
| med | `core5-22`: `ShareFixed` child cost cap is unenforced when parent `MaxCost == 0`. | new | `core/flow_tool.go:260,282,345,365,418` | `repair-core-lifecycle-and-recovery` |
| med | `core5-23`: pending cancel persisted as `StopCancelled` can be overwritten by runtime `StopLimit` in streamed `Done`. | new | `core/lifecycle_terminal.go:163`, `core/lifecycle_history.go:161`, `core/drive_lifecycle.go:394,452` | `repair-core-lifecycle-and-recovery` |
| med | `core5-24`: native `ControlWait` maps to `BatchAsk` and emits `HumanApproval` without a wake deadline. | new | `core/native_conversation.go:300`, `core/runtime/runtime_batch.go:101`, `core/drive_turn.go:1208` | `repair-core-lifecycle-and-recovery` |
| med | `core5-25`: `Cancel` and `Steer` prefer stale local run tracking over `SessionRunFinder`. | new | `core/conversation.go:619,727,856`, `core/conversation_steer.go:25` | `repair-core-lifecycle-and-recovery` |
| med | `core5-26`: remote `AttachStream` never refreshes durable run row after empty catch-up and can poll forever. | new | `core/conversation_stream.go:29,41`, `core/conversation.go:788` | `repair-core-lifecycle-and-recovery` |
| med | `core5-27`: preparation failure before `runPrepared` leaks shutdown tracking entry. | new | `core/conversation.go:345`, `core/stream_lifetime.go:213,244,315`, `core/shutdown.go:223` | `repair-core-lifecycle-and-recovery` |
| med | `core5-28`: repeated `Shutdown` returns `nil` before draining finishes or after incomplete shutdown. | new | `core/shutdown.go:129,146,186`, `openspec/specs/runtime/spec.md:182` | `repair-core-lifecycle-and-recovery` |
| med | `core5-29`: detached credential resolution runs synchronously on `context.Background()` outside wall-clock bound. | new | `core/conversation.go:371,380`, `core/stream_lifetime.go:54` | `repair-core-lifecycle-and-recovery` |
| med | `core5-30`: recipe deprecation redirects run inside `endpointTerminal` and skip per-attempt middleware. | new | `core/recipe_flow.go:17`, `core/native_flow.go:88,104`, `core/deprecated.go:145` | `repair-core-lifecycle-and-recovery` |
| med | `core5-31`: `checkResidency` omits `EventLog`, `OutputStore`, `Notes`, `Feedback`, `Audit`, and conversation overrides. | new | `core/build.go:482`, `core/conversation.go:788`, `openspec/specs/redaction/spec.md:115` | `repair-permission-authority-and-erasure` |
| med | `core5-32`: `Maintain` pending run-eviction cleanup IDs live only in memory and are lost on stack restart. | new | `core/stack_maintain.go:139,305`, `core/stores/retention.go:89`, `core/stack_maintain_test.go:823` | `repair-core-lifecycle-and-recovery` |
| low | `core5-33`: `Explain` preview can expose mutable stack-owned instruction/tool backing slices. | new | `core/explain.go:92`, `core/native_preview.go:20,31`, `core/native_effects.go:437` | `repair-core-lifecycle-and-recovery` |
| low | `core5-34`: `Stack.Close` retains package-level health probe registrations. | new | `core/health.go:28,36`, `core/shutdown.go:213` | `repair-core-lifecycle-and-recovery` |

## `std/` governance, security, telemetry, and evals

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| crit | `stdg5-1`: `WithEgressPolicy` and `notify.New`'s `client` param are dead code; notice lane bypasses egress policy. | new | `std/notify/notify.go:61,112-145,194-212` | `repair-std-security-and-governance` |
| crit | `stdg5-2`: `TenantKey` mode leaks platform API key when principal is missing or `Tenant == ""`. | new | `std/keys/keys.go:46-80,151-190` | `repair-std-security-and-governance` |
| crit | `stdg5-3`: unquoted shell command injection and subdir collisions in `run_skill_script`. | new | `std/skills/scripts.go:68-82`, `std/sandbox/sandbox.go:190` | `repair-std-security-and-governance` |
| crit | `stdg5-4`: spool `writeRecords`/`rollback` corrupts segments on partial write/rollback (no `O_APPEND`/seek, skips truncate) and resurrects pre-roll records. | new | `std/telemetry/spool.go:520-585,610-630` | `repair-std-telemetry-and-evals` |
| crit | `stdg5-5`: AB-BA lock-ordering deadlock in `Spool.compactErasure` (`st.mu -> dd.mu -> s.mu` vs `s.mu -> dd.mu -> st.mu`). | new | `std/telemetry/spool_erasure.go:154-195`, `std/telemetry/spool.go:445,520`, `std/telemetry/spool_delivery.go:142,337,517` | `repair-std-telemetry-and-evals` |
| crit | `stdg5-6`: `scanSegment` allocates untrusted 32-bit `bodyLen` before checking file size (startup OOM). | new | `std/telemetry/spool.go:804-818` | `repair-std-telemetry-and-evals` |
| high | `stdg5-7`: multi-hop redirects leak `Authorization`/`Cookie` across subdomains, ports, and HTTPS->HTTP downgrades. | new | `std/egress/client.go:53-76` | `repair-std-security-and-governance` |
| high | `stdg5-8`: `truncateWindow` evicts entire window to `[]` for oversized single block and counts `OriginSystem`. | new | `std/taint/taint.go:62-70,125-141` | `repair-std-security-and-governance` |
| high | `stdg5-9`: `secretOccurs` runs O(\|text\|*\|value\|) scan without rolling-hash index and denies empty strings. | new | `std/taint/taint.go:100-113` | `repair-std-security-and-governance` |
| high | `stdg5-10`: guards skip `Document`/`Reasoning`, ignore nested origins, and treat `Rule.Contains` case-sensitively. | new | `std/guard/rules.go:39-66`, `std/guard/origin.go:52-64`, `std/guard/context.go:56-69` | `repair-std-security-and-governance` |
| high | `stdg5-11`: `Windowed.GuardStream` panics on non-Text fallback/rewrite, corrupts pseudonyms with spaces, and leaks partial `<gohan:` prefixes. | new | `std/guard/output.go:116-178` | `repair-std-security-and-governance` |
| high | `stdg5-12`: `std/redact` skips `ToolResult`/`Document`/`Reasoning`, loses bytes on overlapping spans, and rehydrates non-deterministically. | new | `std/redact/redact.go:106-114,144-235,258-281` | `repair-std-security-and-governance` |
| high | `stdg5-13`: empty `RedactionPolicy.Detectors` silently disables redaction in `notes_write` and `RedactionGuard`. | new | `std/notes/notes.go:79`, `std/guard/redaction.go:22`, `std/redact/redact.go:90-92` | `repair-std-security-and-governance` |
| high | `stdg5-14`: `notes_write` skips `StageContext` guard, ignores missing `RunInfo`, and panics on empty/non-Text redacted blocks. | new | `std/notes/notes.go:62-112`, `openspec/specs/guards/spec.md:62,107-111` | `repair-std-security-and-governance` |
| high | `stdg5-15`: `Online` workers omit `RunInfo` from `jobCtx`, breaking `std/redact.Redactor` on every job. | new | `std/evals/online.go:274,530,569-578`, `std/redact/redact.go:71-75` | `repair-std-telemetry-and-evals` |
| high | `stdg5-16`: `Spool.EraseSubjects` leaves parked/expired IDs behind, races `Append`/concurrent erasures, ignores `SignalEval`, and skips acked on-disk segments. | new | `std/telemetry/spool_erasure.go:46-54,205-266`, `std/telemetry/spool.go:440-463` | `repair-std-telemetry-and-evals` |
| high | `stdg5-17`: `read_output` panics on `int64` overflow in `Range.Limit` and ignores `MaxOutput`. | new | `std/outputs/read_output.go:79-93` | `repair-std-security-and-governance` |
| high | `stdg5-18`: `read_file` runs unbounded `io.ReadAll(r)` into host RAM. | new | `std/sandbox/sandbox.go:228-238` | `repair-std-security-and-governance` |
| high | `stdg5-19`: `w.Close(ctx)` runs with canceled/expired `ctx` in `percall.go` and `handles.go`. | new | `std/sandbox/percall.go:28-30`, `std/sandbox/handles.go:103-107` | `repair-std-security-and-governance` |
| high | `stdg5-20`: prefix-overlapping secrets leak suffixes via random map order; `perSession` skips `redactSecrets` on `Publish` error. | new | `std/sandbox/secrets.go:39-48,89-95`, `std/sandbox/persession.go:41-46` | `repair-std-security-and-governance` |
| high | `stdg5-21`: `Evaluator.check` ignores `SeparateFromOriginator` outside `RiskHigh` and matches empty subject to empty owner. | new | `std/permission/policy.go:108-123` | `repair-permission-authority-and-erasure` |
| high | `stdg5-22`: `ExpiryQueue.Expire` reschedules at expired `ExpiresAt`, lacks mutex, and leaks resolved tokens. | new | `std/permission/expiry.go:62-70` | `repair-permission-authority-and-erasure` |
| high | `stdg5-23`: `Pipeline` omits `d.inflight` from `UnresolvedWork`, skips `MaxInstruments`, and skips redaction on `SignalEval`. | new | `std/telemetry/export.go:270-303,329-374,505` | `repair-std-telemetry-and-evals` |
| high | `stdg5-24`: `Metrics.Gauge` emits unregistered metrics and reports `DiagGaugeUnsupported` for them. | new | `std/telemetry/metrics.go:219-226` | `repair-std-telemetry-and-evals` |
| high | `stdg5-25`: `memory_write` ignores `policy`, `WithRedaction`, `args.ID` guard, and `Rewrite`; `memory_read`/`Consolidation` drop `Origins`. | new | `std/notes/memory.go:88-181`, `std/notes/consolidate.go:38-86` | `repair-std-security-and-governance` |
| high | `stdg5-26`: `rollWindowLocked` resets `Rates.Unknown = 0` with jobs in flight, driving `Unknown` negative and disabling overshoot protection. | new | `std/evals/online.go:397-401,474-480,793,844` | `repair-std-telemetry-and-evals` |
| high | `stdg5-27`: `calibration.go` inverts `1e-9` tolerance, rejecting exact boundary and zero-error judges. | new | `std/evals/calibration.go:95-98` | `repair-std-telemetry-and-evals` |
| high | `stdg5-28`: repeated `Spool.Shutdown` unlocks closed fd & leaks segment fds; `RemoveDestination` races `s.dds`; `recoverStream` causes `EEXIST` on gapped segments. | new | `std/telemetry/spool_delivery.go:644-649,753-789`, `std/telemetry/spool.go:689` | `repair-std-telemetry-and-evals` |
| med | `stdg5-29`: `hostAllowed`/`literalAllowed` fail on IPv6 literals and explicit default-port entries. | new | `std/egress/client.go:274-281,315-343` | `repair-std-security-and-governance` |
| med | `stdg5-30`: egress policy timeout resets per redirect hop instead of bounding whole request/response. | new | `std/egress/client.go:53,126-129` | `repair-std-security-and-governance` |
| med | `stdg5-31`: outbox 16-item head-of-line starvation, nil-client panic in `webhook.New`, and 72h retry on disallowed URL schemes. | new | `std/notify/notify.go:159-174,205-212`, `std/notify/webhook/webhook.go:68-74,83-94` | `repair-std-security-and-governance` |
| med | `stdg5-32`: `run_skill_script` skips pin re-check and bounds; `fsSource` follows intermediate symlink dirs; `scriptRel` and `WithTrust` bugs. | new | `std/skills/scripts.go:42-65,108-127`, `std/skills/fs.go:142-158,468-503` | `repair-std-security-and-governance` |
| med | `stdg5-33`: `WithTimeout` leaves stale `r.spec.Timeout`; `runProcess` reports concurrent clean exit 0 as timeout. | new | `std/tool/exec/exec.go:84-103`, `std/tool/exec/process.go:73-84` | `repair-std-security-and-governance` |
| med | `stdg5-34`: `Shadow` zero `Done` breaks `Safety()` and ignores `ctx`; `Gate.Decide(NaN)` passes; `supported` empty keywords & `safetyEval` args gaps. | new | `std/evals/shadow.go:465-492`, `std/evals/release_checks.go:216-226`, `std/evals/evaluators.go:95-103,196-229` | `repair-std-telemetry-and-evals` |
| med | `stdg5-35`: `parseScore` fails on JSON/markdown/`key=val`/sentence-ending `0.`/`1.`; `Online.export` drops sync `Ingest` errors; lazy `Evaluate` skips calibration. | new | `std/evals/online.go:420-422,714-749,810-838` | `repair-std-telemetry-and-evals` |
| med | `stdg5-36`: `EnvSource.ProviderKey` leaves `ProviderCredential.ID` empty. | new | `std/keys/keys.go:59` | `repair-std-security-and-governance` |
| med | `stdg5-37`: `Handles` holds global `h.mu` across I/O; `Release` drops `h.live` early and calls unclaimed `AbortWorkspaceCleanup`. | new | `std/sandbox/handles.go:75-177` | `repair-std-security-and-governance` |
| med | `stdg5-38`: sandbox spills omit `Tool`/`Tel`, keep `OriginSystem` on inline blocks, and `StoreOutput` slices mid-UTF-8/marker. | new | `std/sandbox/output.go:46-70`, `std/outputs/store_output.go:90` | `repair-std-security-and-governance` |
| med | `stdg5-39`: `toolsearch` `Save` overwrites all `cp.Data`, `Load` false-positives on empty JSON, `search_tools` uncapped & nil-registry panic. | new | `std/toolsearch/activation.go:38-58`, `std/toolsearch/search.go:30-42` | `repair-std-security-and-governance` |
| med | `stdg5-40`: spool holds `s.mu` across caller redaction, diagnostics callbacks, and fsync. | backlog | `std/telemetry/spool.go:445-496` | `repair-std-telemetry-and-evals` |
| low | `stdg5-41`: `Notes.Provide` panics on negative cap and slices mid-UTF-8/pseudonym. | new | `std/notes/notes.go:151-153` | `repair-std-security-and-governance` |
| low | `stdg5-42`: `PendingLimiter.Release` leaks zero-count map entries. | new | `std/permission/pending.go:40-47` | `repair-permission-authority-and-erasure` |
| low | `stdg5-43`: `splitFrontmatter` rejects CRLF `SKILL.md` files. | new | `std/skills/fs.go:315-327` | `repair-std-security-and-governance` |
| low | `stdg5-44`: idle timer skipped on whitespace/carry-only buffers; unknown `GuardAction`/`ContentMapping` enums fail open. | new | `std/guard/output.go:181-190,229-239`, `std/telemetry/convention.go:73-81` | `repair-std-security-and-governance`, `repair-std-telemetry-and-evals` |
| low | `stdg5-45`: `collectSegments` ignores nested `BlockOrigin()`; `argStrings` fails open on malformed JSON. | new | `std/taint/taint.go:166-171,195-202` | `repair-std-security-and-governance` |
| low | `stdg5-46`: nil `cmd.Argv` panics at `Call`; provider tool accessors expose internal slices. | new | `std/tool/exec/exec.go:118`, `std/tool/provider/provider.go:72,119` | `repair-std-security-and-governance` |

## `std/` policies, routing, recipes, context, and flowdef

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| crit | `stdp5-1`: `Truncate` splits `ToolUse`/`ToolResult` pairs on `RoleUser` tool results and cannot drop single-tool turns. | new | `std/context/truncate.go:126-153` | `repair-std-runtime-policies-and-recipes` |
| crit | `stdp5-2`: `cache.Key` fails on every tool-bearing request (`time.Duration` in `jsonv2.Marshal`), hashes maps non-deterministically, and ignores invalid scopes. | new | `std/cache/cache.go:70-80,106-113`, `core/types/model_request.go:101,144-150`, `std/assembly.go:213` | `repair-std-runtime-policies-and-recipes` |
| crit | `stdp5-3`: `defRuntime` crashes on every `listen` step and infinitely re-suspends nested/sequential `wait`/`listen` steps. | new | `std/flow/defrun.go:130-176,200-285,568-606` | `repair-std-runtime-policies-and-recipes` |
| crit | `stdp5-4`: package-global `prefixLast` memo breaks store/scope/version isolation and serves failed/unkeyable requests as cache hits. | new | `std/assembly.go:93-155,180-217,286-339` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-5`: missing `defer lease.Release()` permanently deadlocks half-open circuit breaker on panic. | new | `std/route/breaker.go:120-131`, `std/endpoint_pipeline.go:177-218`, `std/route/fallback.go:185-275` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-6`: canonical `Journal -> Shield` drops completed `SideEffect` journal writes on disconnect; `Shield` clobbers `DeadlineExceeded`/inner errors. | new | `std/shield.go:27-32`, `std/journal.go:181-190`, `openspec/specs/chains/spec.md:79-83` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-7`: `UncertainKeys` drops all `stores.Reserved` entries; `Journal` fails open on `ByFingerprint` errors and stops early on legacy collisions. | new | `std/uncertainty.go:17-24`, `std/journal.go:142-167` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-8`: `Verifier.Reconcile` completes original journal entry before `audit.Append` and treats `Verify -> Unknown` as settled. | new | `std/verify.go:28-74` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-9`: fallback repair puts invalid JSON in `ToolUse.Args`; constrained repair omits error text; `Judge`/`Classify` skip strict schema checks. | new | `std/flow/extract.go:108-130,240-266`, `std/flow/judge.go:41-52` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-10`: `PartialView` (`closePartial`) parses braces/brackets inside string literals and trims inside open strings. | new | `std/structured/partial.go:53-97` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-11`: omitted pointer fields fail `Validate`, `WithSchema` ignores all bounds, and float enums fail. | new | `std/structured/validate.go:110-167,230-237`, `std/flow/schema_check.go:93-98,195-210,258-262` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-12`: hedge spends budget before timer fires, overwrites clean non-body primary with secondary error, skips `ineligible` on secondary, misidentifies HalfOpen primary. | new | `std/hedge/hedge.go:154-174,200-245,481-525` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-13`: multi-key stale short-circuit masks kill switches; `Watcher` never wakes on deny/expiry; `c.mu` held across remote flag calls; `WakeAt` drift. | new | `std/flags/flags.go:125-168,191-199,220-237` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-14`: `StepTry` `isControl` absorbs `GuardBlockedError`, `LimitExceededError`, `AbortError`, and `HandoffError`. | new | `std/flow/defrun.go:154-160,426-435` | `repair-std-runtime-policies-and-recipes` |
| high | `stdp5-15`: `yamlmini` misparses colon-bearing list scalars and CRLF; `normalizeApproval` corrupts nested schemas while skipping JSON. | new | `std/internal/yamlmini/decode.go:155-165,201-214`, `std/internal/yamlmini/yamlmini.go:42-96`, `std/flowdef/frontend.go:88-137` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-16`: `flow.RAG` ignores `*gohan.Stack` governance and `PrincipalFrom`, aliases `res.Content`. | new | `std/flow/rag.go:42-109` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-17`: non-idempotent bulkhead `release()` corrupts/deadlocks slots; `Acquire` races `ctx.Done()`. | new | `std/limit/model.go:24-53`, `std/limit/bulkhead.go:50-75,115-130`, `std/endpoint_pipeline.go:93-107` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-18`: mid-backoff breaker open masks `ClassTransient` as `ErrAdmissionDenied`. | new | `std/retry/retry.go:110-165`, `std/route/fallback.go:254-264` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-19`: `fanWave` clamps `MaxParallelChildren > 8`, deadlocks on zero-cap `TreeGate`, launches after `FailFast`. | new | `std/flow/fork.go:80-130` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-20`: `std/state/patch.go` emits invalid RFC 6902 `add` on nested `null -> object` and rounds 64-bit ints via `float64`. | new | `std/state/patch.go:25-56` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-21`: `Summarize` drops history behind `CompactionOpaque`, breaks ties with `>`, and `KeepRecent` splits tool pairs. | new | `std/context/summarize.go:74-165` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-22`: shallow `cloneData` race in `StepFork`, colliding child-flow `toolID`s, unvalidated `switch.Classify`. | new | `std/flow/defrun.go:200-217,275-290,355-395`, `std/flow/defcompile.go:154-166` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-23`: `Partial[Out]` skips strict schema checks; `DecideTruncated` hardcodes `8192`. | new | `std/structured/partial.go:19-30`, `std/structured/truncated.go:47-63` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-24`: `ClearToolResults` clears unmatched `ToolResult` blocks even if excluded. | new | `std/context/clear_tool_results.go:130-143` | `repair-std-runtime-policies-and-recipes` |
| med | `stdp5-25`: missing `Version` on `gohan.cache.hit`, missing `gohan.hedge.fired`/`won` and `gohan.model.failover`, `MaxExtra > 1` ignored. | new | `std/assembly.go:341-351`, `std/hedge/hedge.go:29-33,47`, `std/route/fallback.go` | `repair-std-runtime-policies-and-recipes` |
| low | `stdp5-26`: `ExplainHandler` mislabels 405/500 as `input_invalid`, omits `Allow`, writes body on `HEAD`, leaks raw error, nil stack panic. | new | `std/explain_handler.go:20-32,81-108` | `repair-std-runtime-policies-and-recipes` |
| low | `stdp5-27`: `std/retry` shift overflow, `backoff == 0` jump to `maxBackoff`, uncapped `retryAfterDelay`, zero jitter. | new | `std/retry/retry.go:196-221` | `repair-std-runtime-policies-and-recipes` |
| low | `stdp5-28`: `cache.Store` grows without bound. | new | `std/cache/store.go:13-35` | `repair-std-runtime-policies-and-recipes` |
| low | `stdp5-29`: in-place `Preset.Limits` edits drift from `Preset.ToolChain`; manual `KindLimit` removal omits `WithTokenBoundary(false)`. | new | `std/presets.go:75-169` | `repair-std-runtime-policies-and-recipes` |
| low | `stdp5-30`: `ParseManifest` accepts duplicates/empties; `NarrowTools` exposes `base` and errors non-deterministically. | new | `std/manifest.go:56-71`, `std/tool_filter.go:22-43` | `repair-std-runtime-policies-and-recipes` |
| low | `stdp5-31`: `ToolLimits` wall-clock check skipped when `err == nil`; `flow.Route` nil panic/map alias; `flags.Provider` non-zero freshness on parse error. | new | `std/limit/run.go:240-248`, `std/flow/route.go:38-45`, `std/flags/flags.go:47-70` | `repair-std-runtime-policies-and-recipes` |

## Provider, runtime, interop, language, and transport adapters

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| high | `adp5-1`: OpenAI and Anthropic error paths copy provider-controlled strings without redacting credentials. | new | `adapter/openai/errors.go:50`, `adapter/openai/stream.go:256`, `adapter/anthropic/errors.go:117`, `adapter/anthropic/stream.go:543` | `repair-provider-adapters` |
| high | `adp5-2`: chat `TenantKey` can fall back to platform credentials; Anthropic static key ignores tenant. | new | `adapter/openai/openai.go:284`, `adapter/anthropic/anthropic.go:76,127,137` | `repair-provider-adapters` |
| high | `adp5-3`: OpenAI `NewProviderCompact` bypasses redirect policy and credential validation/selection. | new | `adapter/openai/compact.go:39,84,119`, `adapter/openai/openai.go:137` | `repair-provider-adapters` |
| high | `adp5-4`: MCP client ignores `WithCredentials` and omits required `_meta` run attribution. | new | `adapter/mcp/client.go:71,121,178` | `repair-interop-and-transport-adapters` |
| high | `adp5-5`: MCP manifest drift leaves previously issued tool handles callable. | new | `adapter/mcp/catalog.go:45,132`, `adapter/mcp/client.go:178`, `adapter/mcp/mrtr.go:131` | `repair-interop-and-transport-adapters` |
| high | `adp5-6`: MCP `PollResult` and task resume reissue `tools/call` instead of polling `tasks/get`. | new | `adapter/mcp/tasksclient.go:126`, `adapter/mcp/mrtr.go:131` | `repair-interop-and-transport-adapters` |
| high | `adp5-7`: AG-UI `guardClientState` discards `guards.Rewrite` output and persists raw client state. | new | `adapter/agui/state.go:15`, `adapter/agui/server.go:173` | `repair-interop-and-transport-adapters` |
| high | `adp5-8`: AG-UI WebSocket authorizes upgrade before `ThreadID`/run is known, allowing cross-thread steering. | new | `adapter/agui/ws.go:29,126`, `adapter/agui/server.go:371` | `repair-interop-and-transport-adapters` |
| high | `adp5-9`: Jev `schemaMatch` ignores numeric bounds, lengths, and patterns. | new | `adapter/jev/jev.go:105,157`, `adapter/jev/schema.go:9` | `repair-runtime-and-language-adapters` |
| high | `adp5-10`: Langfuse `207` acknowledges an entire eval record when only one of multiple score events succeeded. | new | `adapter/langfuse/export.go:93,151` | `repair-runtime-and-language-adapters` |
| med | `adp5-11`: MCP `PollResult` panics writing nil `l.results` map; package-global wake/pending maps leak. | new | `adapter/mcp/tasksclient.go:42,93,147`, `adapter/mcp/catalog.go:65` | `repair-interop-and-transport-adapters` |
| med | `adp5-12`: MCP `taskResult` reads unwired `h.cfg.launcher` instead of `handler.launcher`. | new | `adapter/mcp/server.go:123,353,413`, `adapter/mcp/tasksserver.go:186` | `repair-interop-and-transport-adapters` |
| med | `adp5-13`: MCP loses output of detached tasks completing past request budget. | new | `adapter/mcp/server.go:370`, `adapter/mcp/tasksserver.go:151,178` | `repair-interop-and-transport-adapters` |
| med | `adp5-14`: MCP task lifecycle omits wire cancellation and ordered updates. | new | `adapter/mcp/server.go:123,377`, `adapter/mcp/tasksserver.go:166` | `repair-interop-and-transport-adapters` |
| med | `adp5-15`: MCP validates resume data against original tool schema and assumes empty content is approval. | new | `adapter/mcp/server.go:286,432` | `repair-interop-and-transport-adapters` |
| med | `adp5-16`: MCP admits empty principals, leaks resolver errors, reads body on auth denial, mis-maps `MaxBytesError`. | new | `adapter/mcp/server.go:185,206,231` | `repair-interop-and-transport-adapters` |
| med | `adp5-17`: AG-UI SSE emits multiple frames with the same ID, losing frames on mid-event reconnect. | new | `adapter/agui/map.go:176`, `adapter/agui/sse.go:44,151` | `repair-interop-and-transport-adapters` |
| med | `adp5-18`: AG-UI and HTTP API SSE writes lack deadlines and ignore write/flush errors. | new | `adapter/agui/sse.go:104`, `adapter/httpapi/runs.go:276` | `repair-interop-and-transport-adapters` |
| med | `adp5-19`: AG-UI `DecodeRunAgentInput` accepts trailing bytes after a valid JSON prefix. | new | `adapter/agui/wire.go:240`, `adapter/agui/sse.go:29`, `adapter/agui/ws.go:35` | `repair-interop-and-transport-adapters` |
| med | `adp5-20`: AG-UI `resumeDecision` cannot express `EditArgs` and maps unknown statuses to `Reject`. | new | `adapter/agui/input.go:12`, `adapter/agui/server.go:233` | `repair-interop-and-transport-adapters` |
| med | `adp5-21`: pre-admission resume errors disappear in AG-UI and HTTP wait/stream modes. | new | `adapter/agui/server.go:242`, `adapter/httpapi/runs.go:487,503` | `repair-interop-and-transport-adapters` |
| med | `adp5-22`: HTTP `CancelRun` checks URL `runID` then cancels by session, racing successor runs. | new | `adapter/httpapi/runs.go:584` | `repair-interop-and-transport-adapters` |
| med | `adp5-23`: HTTP `EraseReport` omits `grants` (`adapter/httpapi` pins root `v0.4.1`). | backlog | `adapter/httpapi/subjects.go:11`, `adapter/httpapi/go.mod:9`, `api/gohan.yaml:1212` | `repair-interop-and-transport-adapters` |
| med | `adp5-24`: OpenAPI omits `413` on `sendRun` and `503 application/problem+json` on `/readyz`. | new | `adapter/httpapi/problem.go:29,81`, `api/gohan.yaml:46,1003` | `repair-interop-and-transport-adapters` |
| med | `adp5-25`: OpenAI and Anthropic native compaction adapters use incompatible wire shapes. | new | `adapter/openai/compact.go:79`, `adapter/openai/request.go:113`, `adapter/anthropic/compact.go:70` | `repair-provider-adapters` |
| med | `adp5-26`: OpenAI inline audio sends `data:` URI or provider ID instead of plain base64 and arbitrary MIME subtypes. | new | `adapter/openai/request.go:294,330` | `repair-provider-adapters` |
| med | `adp5-27`: OpenAI forwards `Extra["n"]` and mixes multiple completion choices into one stream. | new | `adapter/openai/request.go:234`, `adapter/openai/stream.go:58,263,334` | `repair-provider-adapters` |
| med | `adp5-28`: unbounded embedding response body and unbounded aggregate staged tool accumulators (OpenAI & Anthropic). | new | `adapter/openai/embed.go:337`, `adapter/openai/stream.go:334,372`, `adapter/anthropic/stream.go:319` | `repair-provider-adapters` |
| med | `adp5-29`: OpenAI turns cancellation into provider failure or discards completed embedding usage. | new | `adapter/openai/openai.go:255`, `adapter/openai/transcribe.go:148,321`, `adapter/openai/embed.go:130` | `repair-provider-adapters` |
| med | `adp5-30`: embedding validation accepts absent `index` and zero-width vectors. | new | `adapter/openai/embed.go:188,374` | `repair-provider-adapters` |
| med | `adp5-31`: transcription accepts invalid duration and incomplete/oversized JSON envelopes. | new | `adapter/openai/transcribe.go:333,349,376` | `repair-provider-adapters` |
| med | `adp5-32`: Anthropic drops `message_delta` input/cache-read usage and can keep negative counts. | new | `adapter/anthropic/stream.go:296,439` | `repair-provider-adapters` |
| med | `adp5-33`: Anthropic rejects parameterless tools, accepts empty ID/name, emits calls before refusal check. | new | `adapter/anthropic/stream.go:159,222,319,411` | `repair-provider-adapters` |
| med | `adp5-34`: Anthropic emits opaque reasoning signatures over `DeltaReasoning` text channel. | new | `adapter/anthropic/stream.go:374`, `adapter/anthropic/send_test.go:306` | `repair-provider-adapters` |
| med | `adp5-35`: `einoflow` and `adkflow` tool builders omit full governed call identity / target name check. | new | `adapter/eino/einoflow/graph.go:112`, `adapter/eino/runtime.go:512`, `adapter/adkgo/adkflow/graph.go:162` | `repair-runtime-and-language-adapters` |
| med | `adp5-36`: ADK checkpoint duplicates the pending assistant turn. | new | `adapter/adkgo/runtime.go:144,188,510` | `repair-runtime-and-language-adapters` |
| med | `adp5-37`: ADK tool and message bridges round exact integers through `float64`. | new | `adapter/adkgo/tool_bridge.go:150`, `adapter/adkgo/bridge.go:109` | `repair-runtime-and-language-adapters` |
| med | `adp5-38`: Eino `NewForeignModel` emits staged calls on truncation/refusal and omits previews. | new | `adapter/eino/foreign_model.go:144,437,502` | `repair-runtime-and-language-adapters` |
| med | `adp5-39`: Eino consumer early exit does not cancel the foreign stream's child context. | new | `adapter/eino/foreign_model.go:106,154` | `repair-runtime-and-language-adapters` |
| med | `adp5-40`: `FromWorkflow`/`FromRunnable` skip `Check`; Eino skips tool nodes; ADK uses global name registry. | backlog | `adapter/eino/einoflow/graph.go:215,331`, `adapter/adkgo/adkflow/graph.go:37,214` | `repair-runtime-and-language-adapters` |
| med | `adp5-41`: both `withCheckpoint` paths discard marshal errors and accept empty bytes. | backlog | `adapter/eino/runtime.go:93`, `adapter/adkgo/runtime.go:144` | `repair-runtime-and-language-adapters` |
| med | `adp5-42`: Eino runtime drops multimodal blocks and diverges live vs replay tool result shape. | backlog | `adapter/eino/runtime.go:254,354,479,528` | `repair-runtime-and-language-adapters` |
| med | `adp5-43`: Langfuse skill pins hash version labels instead of content bytes; `List` ignores custom label. | new | `adapter/langfuse/skills.go:70,157,171` | `repair-runtime-and-language-adapters` |
| med | `adp5-44`: Langfuse default client follows redirects with replayable ingestion body. | new | `adapter/langfuse/client.go:95,113`, `adapter/langfuse/export.go:132` | `repair-runtime-and-language-adapters` |
| med | `adp5-45`: OTel `claimName` races `MaxInstruments` and leaks slots on invalid names. | new | `adapter/otel/export.go:126,303`, `adapter/otel/otel.go:167` | `repair-runtime-and-language-adapters` |
| med | `adp5-46`: Lispico and CEL exclude adapter-owned conversion/materialization work from `ExprBudget`. | new | `adapter/lispico/expression.go:161`, `adapter/cel/cel.go:175,240` | `repair-runtime-and-language-adapters` |
| low | `adp5-47`: shared SSE parser mishandles CR-only line endings. | new | `adapter/internal/sse/sse.go:111` | `repair-provider-adapters` |
| low | `adp5-48`: Anthropic ignores `x-ratelimit-reset-*` headers. | new | `adapter/anthropic/errors.go:14` | `repair-provider-adapters` |
| low | `adp5-49`: `model/spec.md` lines 387 and 960 contradict each other on HTTP 429 retry. | new | `openspec/specs/model/spec.md:387,960`, `openspec/specs/chains/spec.md:174` | `reconcile-normative-contracts` |
| low | `adp5-50`: OpenAPI declares no security scheme while handler requires `Authenticator`. | backlog | `adapter/httpapi/handler.go:41,61`, `api/gohan.yaml:1015` | `repair-interop-and-transport-adapters` |
| low | `adp5-51`: ADK can pair a stale `suspendPayload` with a new pause event. | backlog | `adapter/adkgo/runtime.go:439,461` | `repair-runtime-and-language-adapters` |
| low | `adp5-52`: Jev `decodeAnswer` accepts trailing bytes after a valid JSON envelope. | new | `adapter/jev/jev.go:190` | `repair-runtime-and-language-adapters` |
| low | `adp5-53`: OpenFeature returns provider value on `ERROR`/empty reason when SDK error is nil. | new | `adapter/openfeature/flags.go:80,99` | `repair-runtime-and-language-adapters` |

## Storage, sandbox, and conformance suites

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| crit | `st5-1`: PostgreSQL `SetGeneratedTitle` crashes (`bytea -> unknown`) and skips principal auth. | new | `adapter/postgres/session.go:1731-1777`, `adapter/postgres/migrations/00001_baseline.sql:25` | `repair-storage-and-postgres-qualification` |
| crit | `st5-2`: `postgres.Build` wires `SessionLog` with no principals, dependents, or lease holder. | new | `adapter/postgres/stack.go:24-35`, `adapter/postgres/session.go:173-180` | `repair-storage-and-postgres-qualification` |
| crit | `st5-3`: PostgreSQL `Outputs.EraseSubject` leaks shared content-addressed blobs permanently and races claims. | new | `adapter/postgres/outputs.go:95-134` | `repair-storage-and-postgres-qualification` |
| crit | `st5-4`: E2B `entryPrefixes` bypassed by `ip:port`/`[ipv6]:port`, omits `DeniedAddress` ranges, and `AllowPrivate` blocks private ranges. | new | `adapter/e2b/egress.go:9-26,53-122`, `core/types/tool_egress.go:51-67` | `repair-sandbox-adapters-and-examples` |
| crit | `st5-5`: `MemorySessionLog.subtreeLocked`/`checkSubtreeLocked` panics on deleted linked child; `Link` allows cycles. | new | `core/stores/session_memory.go:535-555,591-598,676-711` | `repair-storage-and-postgres-qualification` |
| high | `st5-6`: hosted `TestMigrations` 10m timeout comes from nested 1M `stores.bloat-bound` soak; `deadTupleBound` (`2*cycles+64`) is vacuous. | new | `adapter/postgres/migrate_bloat_test.go:19-32,142-218`, `adapter/postgres/journal.go:47-66`, `tools/adapterverify/main.go:87,538` | `repair-storage-and-postgres-qualification` |
| high | `st5-7`: PostgreSQL `auditHash` omits `ReleaseID`, `Variant`, `PromptName`, `PromptVersion`, breaking `stores.Reconstruct`. | new | `adapter/postgres/audit.go:227-238,355-367`, `core/stores/audit.go:219-231,386-407` | `repair-storage-and-postgres-qualification` |
| high | `st5-8`: `MemoryAuditLog.resealLocked` breaks interleaved chains; PostgreSQL `AuditLog.Purge`/`reseal` races `Append`. | new | `core/stores/audit.go:363-381`, `adapter/postgres/audit.go:130-222` | `repair-storage-and-postgres-qualification` |
| high | `st5-9`: PostgreSQL `Runs.Signal` lacks `FOR UPDATE` (cap bypass and lost steer); `Drain` lacks `ORDER BY seq`. | new | `adapter/postgres/runs.go:692-767`, `adapter/postgres/runs_notices.go:63-112` | `repair-storage-and-postgres-qualification` |
| high | `st5-10`: PostgreSQL `FinishWithReason`/`FinishWithEndpoint` drop `StopLimit`/`StopHandedOff` and stamp `time.Now()`. | new | `adapter/postgres/runs_notices.go:45-59,224-235` | `repair-storage-and-postgres-qualification` |
| high | `st5-11`: PostgreSQL `AppendCompaction` omits derived `PublicationID` in stored metadata. | new | `adapter/postgres/session.go:561,574,603,707-711` | `repair-storage-and-postgres-qualification` |
| high | `st5-12`: staged `00013_session_history_retire.sql` breaks `rowsOnly` new-session `Append` and `SessionWorkspaceMeta`. | new | `adapter/postgres/session.go:494-499`, `adapter/postgres/session_workspace.go:43,100,155`, `adapter/postgres/migrations-retire/00013_session_history_retire.sql:3` | `repair-storage-and-postgres-qualification` |
| high | `st5-13`: `ReconstructLegacyHistory` with default `Verify: false` wipes unbackfilled `session_record.history`. | new | `adapter/postgres/backfill.go:592-667`, `adapter/postgres/internal/historycmd/historycmd.go:167` | `repair-storage-and-postgres-qualification` |
| high | `st5-14`: PostgreSQL `EraseSubject` leaks held sessions' blob refs; `EraseSessions` lacks `FOR UPDATE` and leaks `pgx.Rows`. | new | `adapter/postgres/erasure.go:42-46,168-235,588-608` | `repair-storage-and-postgres-qualification` |
| high | `st5-15`: `session_workspace` rows orphaned on delete/erase; `SetWorkspaceMeta`/`ImportWorkspaceMeta` omit `lockSession`. | new | `adapter/postgres/migrations/00007_session_workspace.sql:2-8`, `adapter/postgres/session.go:1084-1161`, `adapter/postgres/session_workspace.go:82-182` | `repair-storage-and-postgres-qualification` |
| high | `st5-16`: PostgreSQL `Sessions` with `Control: &ControlAgent` returns empty (`omitempty` vs `'0'`) and skips principal check. | new | `adapter/postgres/session.go:88,1426-1491` | `repair-storage-and-postgres-qualification` |
| high | `st5-17`: `Journal.Unknown` misses `Completed`+`Unknown`; `Reserve`/`ByFingerprint` TTL drift; Memory double-`Complete` overwrites; missing `mapPartitionErr`. | new | `adapter/postgres/journal.go:118-139,251-358`, `core/stores/journal_memory.go:149-256` | `repair-storage-and-postgres-qualification` |
| high | `st5-18`: Redis `Pool.Spend` uses 48h `PEXPIRE` on 7d baseline; Redis Cluster `CROSSSLOT` on `EventLog` and `Pool.baseline`. | new | `adapter/redis/budget.go:33,62-71`, `adapter/redis/events.go:79,142,281`, `adapter/redis/scripts.go:25-97` | `repair-storage-and-postgres-qualification` |
| high | `st5-19`: E2B `Close` sets `w.dead = true` before `kill`; `X-API-Key`/`X-Access-Token` leak on redirects; `RecordDenial` never called. | new | `adapter/e2b/workspace.go:278-293`, `adapter/e2b/client.go:93,145`, `adapter/e2b/envd.go:53,59`, `adapter/e2b/recorder.go` | `repair-sandbox-adapters-and-examples` |
| med | `st5-20`: unquoted `schema.table` passed to `to_regclass`/`::regclass` breaks mixed-case/hyphenated schemas. | new | `adapter/postgres/partition.go:70-85,111`, `adapter/postgres/maintain.go:149` | `repair-storage-and-postgres-qualification` |
| med | `st5-21`: 18 tx paths pass raw `ctx` to `tx.Rollback`, breaking `pg_advisory_unlock` in `Maintain`. | new | `adapter/postgres/maintain.go:53-84`, `adapter/postgres/reap.go:59-84`, `adapter/postgres/session.go` | `repair-storage-and-postgres-qualification` |
| med | `st5-22`: `reapDeadRuns` hard-deletes crashed non-terminal runs after 60s ignoring `Retention`. | new | `adapter/postgres/reap.go:16,39,46-52,81-86` | `repair-storage-and-postgres-qualification` |
| med | `st5-23`: sentinel parity gaps (`ErrNoPrincipal`, `ErrRunIDExists`, `ErrGenerationExhausted`, `ErrInputInvalid`). | new | `adapter/postgres/session.go:173-180`, `adapter/postgres/runs.go:294-300`, `core/stores/checkpoint_memory.go:167` | `repair-storage-and-postgres-qualification` |
| med | `st5-24`: `Notes` trigger `stamp_notes_write()` and `Notes.Write` ignore `postgres.WithClock`. | new | `adapter/postgres/migrations/00012_notes_written_at.sql:7-15`, `adapter/postgres/notes.go:93-122` | `repair-storage-and-postgres-qualification` |
| med | `st5-25`: PostgreSQL `UpdateSession` skips hold audit; stores except `RedactionMaps` lack `RegionProvider`. | new | `adapter/postgres/session.go:1691-1701`, `adapter/postgres/redaction.go:38` | `repair-storage-and-postgres-qualification` |
| med | `st5-26`: `MemoryOutputs.EraseSubject` over-counts retained refs; `MemorySessionLog.Sessions` emits spurious terminal cursor and mismatches Postgres tie-break/sentinel. | new | `core/stores/outputs.go:142-158`, `core/stores/session_memory.go:960-1015`, `adapter/postgres/session.go:1402,1508` | `repair-storage-and-postgres-qualification` |
| med | `st5-27`: Redis `Pool` `bucketScript` ignores `WithClock`, `waitSeq` collides across pods, zero-cap class livelocks. | new | `adapter/redis/pool.go:72-97,126,147-159,220-222,304-327` | `repair-storage-and-postgres-qualification` |
| med | `st5-28`: Redis `EventLog` `Expire` vs `Append` race, `afterSeq < 0` error on empty stream, missing `EventEraser`/`RunEventExpirer`. | new | `adapter/redis/events.go:88-130,179-250`, `adapter/redis/scripts.go:25-97` | `repair-storage-and-postgres-qualification` |
| med | `st5-29`: Docker egress IPv6/port allowlist broken, global ICMPv6 NDP bypass, stopped-container `resolv.conf`, false `"connection refused"` denials. | new | `adapter/docker/egress.go:127-436`, `adapter/docker/sandbox.go:155-166` | `repair-sandbox-adapters-and-examples` |
| med | `st5-30`: unbounded `Exec` buffering (Docker & E2B), Docker synchronous `Stdin` hang, E2B unbounded `uint32` frame allocation. | new | `adapter/docker/workspace.go:242-255`, `adapter/e2b/workspace.go:88,117-118`, `adapter/e2b/envd.go:258-262` | `repair-sandbox-adapters-and-examples` |
| med | `st5-31`: `storetest` and `sandboxtest` miss critical invariants; `CheckpointsLifetime` unbound in `adapter/postgres`. | new | `testkit/storetest/`, `testkit/sandboxtest/`, `adapter/postgres/storetest_bind_test.go:167-174` | `repair-storage-and-postgres-qualification`, `repair-sandbox-adapters-and-examples` |
| med | `st5-32`: PostgreSQL `Stores.EraseSubject` discards checkpoint blob refs; `EraseSessions` skips descendant refusal checks / cascade tracking. | backlog | `adapter/postgres/erasure.go:82-89,223-231` | `repair-storage-and-postgres-qualification` |
| med | `st5-33`: PostgreSQL lacks `RunEvictionCompleter` and run-ID reuse guard; `Runs.Start` unfenced against delete/erase. | backlog | `adapter/postgres/runs.go:240-303,948-1081`, `adapter/postgres/session.go:930-965` | `repair-storage-and-postgres-qualification` |
| low | `st5-34`: `ReconcileHistory` lacks snapshot tx; `historyCopyStep` lacks `COALESCE` on `payload.ID`. | new | `adapter/postgres/backfill.go:286,403-485` | `repair-storage-and-postgres-qualification` |
| low | `st5-35`: PostgreSQL `Preempted`, `Stale`, `ResumeReady` lack tie-breakers and `limit < 0` clamps. | new | `adapter/postgres/runs.go:549,574`, `adapter/postgres/checkpoint.go:346` | `repair-storage-and-postgres-qualification` |
| low | `st5-36`: `Journal.Reserve` reads `now` before lock; compaction inserts omit `mapPartitionErr`. | new | `adapter/postgres/journal.go:48-56`, `adapter/postgres/events.go:211-215`, `adapter/postgres/audit.go:322-327` | `repair-storage-and-postgres-qualification` |
| low | `st5-37`: Docker `createAnchor` omits `no-new-privileges`, unchecked `containerID[:12]`, `killGroup` misses `env -i`. | new | `adapter/docker/sandbox.go:191-197`, `adapter/docker/workspace.go:218,350-360` | `repair-sandbox-adapters-and-examples` |
| low | `st5-38`: E2B ignores `CPU`/`Memory`/`Disk`, raw URL `id` interpolation, `Enumerate` loop guard, un-drained error bodies. | new | `adapter/e2b/sandbox.go:34-70`, `adapter/e2b/client.go:188-219`, `adapter/e2b/resources.go:20-55` | `repair-sandbox-adapters-and-examples` |
| low | `st5-39`: Redis `Spend` fires `CostAnomaly` repeatedly; `EventLog.Append` double-marshals zero `Meta.Time`. | new | `adapter/redis/budget.go:46-55`, `adapter/redis/events.go:64-78` | `repair-storage-and-postgres-qualification` |
| low | `st5-40`: PostgreSQL lacks durable implementations of optional interfaces shipped in Memory (`SessionWorkspaceCleanup`, `RunCostRecorder`, `RunSpendRecorder`, etc.). | new | `adapter/postgres/{session,runs,notes}.go` | `repair-storage-and-postgres-qualification` |
| low | `st5-41`: PostgreSQL `Meta`, `WorkspaceMeta`, and legacy `Load` run `FOR UPDATE` outside a transaction. | backlog | `adapter/postgres/session.go:193-211,269,344`, `adapter/postgres/session_workspace.go:43` | `repair-storage-and-postgres-qualification` |

Note: `backlog` row "Reconcile labelled Docker resources after ambiguous create errors" is promoted into `repair-sandbox-adapters-and-examples`, and "Propagate context to memory cascade dependents" is promoted into `repair-storage-and-postgres-qualification`.

## Specs, tooling, CI, and examples

| Sev | Finding | Source | Evidence | Change |
|---|---|---|---|---|
| high | `spec5-1`: sole owners of four `engines.*` scenarios bypass gohan's flag, scope, `Explain`, and dedup paths. | new | `examples/camunda-invoice/main.go:153-165,240-254`, `examples/temporal-travel/main.go:30-56,134-157,196`, `examples/kafka-refunds/fixtures.go:160-200`, `examples/kafka-refunds/main.go:108-112` | `repair-sandbox-adapters-and-examples` |
| high | `spec5-2`: `tools/apicheck` ignores `sig.Variadic()`, type-param constraints, and `//go:build` tags. | new | `tools/apicheck/main.go:456-475,544-570,862-900` | `repair-gates-and-tooling` |
| high | `spec5-3`: `tools/live_engines.py` truncates `$GITHUB_ENV` (`"w"`) instead of appending. | new | `tools/live_engines.py:229`, `.github/workflows/ci.yml:32`, `.github/workflows/live.yml:251` | `repair-gates-and-tooling` |
| high | `spec5-4`: `examples` `-tags full` tests never run; `spec:gate` shrinks `stores.bloat-bound` 1000x via `-short -tags full`. | new | `Taskfile.yml:102,136-140`, `tools/spec_legs.py:53-57`, `adapter/postgres/migrate_bloat_test.go:25-30` | `repair-gates-and-tooling`, `repair-storage-and-postgres-qualification` |
| high | `spec5-5`: local lightweight tag `adapter/postgres/v0.1.0` conflicts with `statusPending` and unpushed `HEAD`. | new | `refs/tags/adapter/postgres/v0.1.0`, `tools/adapterverify/main.go:87` | `repair-gates-and-tooling` |
| high | `spec5-6`: frozen v1 ports live inside `(illustrative)` blocks, blinding `gen_types_index.py` drift checks. | new | `openspec/specs/{tools,runtime,flags,permission,languages,redaction}/spec.md`, `tools/gen_types_index.py:67` | `reconcile-normative-contracts` |
| high | `spec5-7`: stale `v0.2.0` release/apicheck requirements and 6 ID-less scenarios sit in `runtime/spec.md` (+ 2 in `streams/spec.md`). | new | `openspec/specs/runtime/spec.md:735-787`, `openspec/specs/streams/spec.md:327-345` | `reconcile-normative-contracts` |
| high | `spec5-8`: cross-spec contradictions (`HandoffError` vs `SuspendTool`, `SignalEval`, hedge metrics/`successor`, `EmbedFunc`/`TranscribeFunc` owner, `MaxTotalTokens`, `FlagSnapshot`, `Assembler`). | new | `openspec/specs/{flow,suspension,telemetry,chains,lifecycle,model,subflows,flags,assembly}/spec.md` | `reconcile-normative-contracts` |
| med | `spec5-9`: `spec_coverage.py` drops ID-less scenarios, skips cross-spec dupes, ignores unknown binding keys and 31 single-entry bindings. | new | `tools/spec_coverage.py:139-242`, `openspec/scenario_bindings.json` | `repair-gates-and-tooling` |
| med | `spec5-10`: all 9 entries in `openspec/scenario_exceptions.json` should be promoted or retired. | new | `openspec/scenario_exceptions.json`, `docs/overview.md:98` | `reconcile-normative-contracts` |
| med | `spec5-11`: stale `deferred_to: "M3"` on 3 passing `performance.live-*` rows; unmarked `post-v1` deferrals in `tools/spec.md`. | new | `openspec/scenarios.json`, `openspec/specs/tools/spec.md:445-453` | `repair-gates-and-tooling`, `reconcile-normative-contracts` |
| med | `spec5-12`: `gen_types_index.py` bogus func rows, narrow sig-drift trigger, grouped-param parse bug, waiver mismatch, `Emit\|\|Invoke` typo, stale `package_map.json`. | new | `tools/gen_types_index.py:59,144,195-197,322-327,362-363`, `openspec/specs/messages/spec.md:235`, `openspec/specs/release/spec.md:24`, `tools/package_map.json` | `repair-gates-and-tooling`, `reconcile-normative-contracts` |
| med | `spec5-13`: `adapterverify` dead `// indirect` check, hardcoded 10m timeout, missing `TestMigrations`/`TestRetention` witnesses. | new | `tools/adapterverify/main.go:87,93-120,535,682-689` | `repair-gates-and-tooling` |
| med | `spec5-14`: `apicheck/adapter_requirements_test.go` checks only 7 of 17 adapters. | new | `tools/apicheck/adapter_requirements_test.go:15-31` | `repair-gates-and-tooling` |
| med | `spec5-15`: `performance_gate.go` leaks git worktrees, breaks on `GOMAXPROCS=1`/custom metrics, hashes ephemeral `RUNNER_NAME`, compares moving `master` tip in `ci.yml`. | new | `tools/performance_gate.go:212-216,268,353-355,384`, `.github/workflows/ci.yml:159-165` | `repair-gates-and-tooling` |
| med | `spec5-16`: `live.yml` lacks job timeouts, `release.yml` pulls Docker fixtures for all adapters, `lint:redis` drops `CLI_ARGS`, unpinned Temporal digest. | new | `.github/workflows/live.yml:23-245`, `.github/workflows/release.yml:58-66`, `Taskfile.yml:102,107-111`, `tools/live_engines.py:57-58` | `repair-gates-and-tooling` |
| med | `spec5-17`: root `go.mod` `toolchain go1.27.5` drift, stale `examples/go.mod` & `adapter/e2b/go.mod` pins, unreleased `anthropic`/`redis` fixes, `httpapi` `grants` pin. | new / backlog | `go.mod:5`, `examples/go.mod:10-11`, `adapter/e2b/go.mod:5`, `adapter/httpapi/go.mod:7` | `repair-gates-and-tooling`, `repair-interop-and-transport-adapters` |
| med | `spec5-18`: examples bypass governed paths (`invoice-extraction`, `support-triage`, `catalog-enrichment`, `data-analyst`, caller `WithRunInfo`). | new | `examples/invoice-extraction/`, `examples/support-triage/`, `examples/catalog-enrichment/`, `examples/data-analyst/` | `repair-sandbox-adapters-and-examples` |
| low | `spec5-19`: spec typos, stale change prose, dead `m1/design.md` link, `cel.dev/cel-go` typo, lowercase `routing` heading. | new | `openspec/specs/{model,lifecycle,messages,release,runtime,taint,languages,routing}/spec.md` | `reconcile-normative-contracts` |
| low | `spec5-20`: `examplelint` skips `examples/testinfra`. | new | `tools/examplelint/main.go:73-75` | `repair-gates-and-tooling` |
| low | `spec5-21`: example drift vs `docs/design/scenarios.md`, missing `quickstart/README.md`, 2 mutable globals, 15 `errors.As` calls. | new | `examples/`, `tools/`, `docs/design/scenarios.md` | `repair-sandbox-adapters-and-examples` |
| low | `spec5-22`: untracked `core.test` (31 MB) and stale `scratchpad/` leftovers in repo root. | new | `core.test`, `scratchpad/` | `repair-gates-and-tooling` |

## Retained backlog rows

Five feature/future entries stay in [backlog.md](../backlog.md) unpromoted:

1. Detached children with push-based completion (Q25).
2. CaMeL-style planner over `flowdef`/`ExprLang` (Q26).
3. Script tier for embedded languages (Q21/Q22).
4. `ToolProgress` event for long-running tools (`gohan.Progress(ctx, msg)`).
5. Erase journal entries with the subject.

The other 21 rows in `docs/backlog.md` are promoted into Grill 5 changes (see [IMPLEMENTATION_ORDER.md](../../openspec/changes/IMPLEMENTATION_ORDER.md#grill-5-implementation-order)).

## Verification limits

- Static source inspection across all lenses at commit `4356bc50b82d96156496f6841abf18f0f7747821`.
- Executed locally in offline sandbox: `lintbudget` (19 files, 38 imports, 0 violations), `examplelint` (12 examples ok), `pgtxlint` on `examples/...` (0 issues), `golangci-lint run` (0 issues), `spec_coverage.py --check-provenance --check-overview`, `tools` unittest (114/118 passed; 4 failed because `task` is absent from PATH).
- Root short tests ran in offline sandbox: passed across `core`, `core/*`, `std`, `std/*` (except `std/tool/exec` process-group kill tests under sandbox PID/signal rules), `testkit/*`, and `tools/*` (except `tools/apigencheck` requiring read/write module cache for `ogen`).
- Adapter module tests requiring uncached downloads, `task test:full` (Docker/Postgres/Redis containers), `task live:engines`, remote git tag queries, and public Go proxy checks were not run during this audit.
