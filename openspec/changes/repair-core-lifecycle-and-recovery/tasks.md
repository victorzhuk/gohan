# Tasks

## 1. Decision record

- [ ] 1.1 Write `docs/adr/0254-core-lifecycle-and-recovery.md` defining optional `RunProgressRecorder`, durable eviction-pending discovery, `ResumeBranch` shared cost-tree accounting, multi-call child-suspension slot binding, and `WithRecoveryRuntime` concurrency handling. Verify numbering follows `0253`.

## 2. Stall, cancellation, terminal reason, and control-wait fixes

- [ ] 2.1 Update `core/stream_stall.go` and `core/stream_lifetime.go` so `StallGuard` switches `streamHandoff` to durable-only delivery and wakes `q.space.Wait()`. Update `core/native_stall_test.go:97,166` to keep the consumer blocked while verifying worker progress (`runtime.full-buffer-stall-detaches`).
- [ ] 2.2 Update `core/drive_turn.go`, `core/drive_lifecycle.go`, and `core/stream_lifetime.go` to use a bounded `context.WithoutCancel` completion context for settled shielded tool results and terminal `Finish`/event writes (`runtime.cancel-persists-shielded-result`). Preserve `StopCancelled` in `core/lifecycle_terminal.go`, `core/lifecycle_history.go`, and `core/drive_lifecycle.go` (`runtime.cancel-stop-reason-preserved`).
- [ ] 2.3 Preserve `ControlWait` verdict and `WakeAt` deadline across `core/native_conversation.go:300`, `core/runtime/runtime_batch.go:101`, and `core/drive_turn.go:1208` (`runtime.control-wait-keeps-deadline`). Verify group 2 with `timeout 3m go test -timeout 3m -race -p 2 ./core ./core/runtime -run 'Test.*Stall|Test.*Cancel|Test.*ControlWait'`.

## 3. Preemption, multi-call child suspension, and recovery safety

- [ ] 3.1 Persist pending tool batch calls before advancing native phase to `batch` (`core/drive_turn.go:627,899`, `core/runtime/native.go:88`, `core/preemption.go:130`, `core/native_effects.go:131`; `runtime.preemption-preserves-batch-calls`).
- [ ] 3.2 Persist already-settled sibling results and bind `Checkpoint.Child` to the exact suspended call slot in multi-call batches (`core/drive_turn.go:982,1007`, `core/resume.go:530,693,869`; `subflows.multicall-child-suspension-resumes`).
- [ ] 3.3 Guard nil `Checkpoints` in `core/recover.go:55,282,783` and `core/recover_preempted.go:38` (`recovery.nil-checkpoints-safe`), propagate `Runs.ByID` errors in `Stack.runByID` (`core/recover.go:128,665,677`; `recovery.byid-error-propagates`), skip already-persisted resume settlements on replay (`core/resume.go:614,1020`, `core/recover.go:235,785,807`; `recovery.replay-skips-settled-resume`), and isolate or serialize `WithRecoveryRuntime` across concurrent sweeps (`core/build_options.go:284`, `core/recover.go:189,480`; `recovery.concurrent-runtime-isolated`). Verify group 3 with `timeout 3m go test -timeout 3m -race -p 2 ./core -run 'TestRecovery|TestPreempt|TestResume|TestSubflow'`.

## 4. Budgets, subflow caps, and recipe redirects

- [ ] 4.1 Add optional `RunProgressRecorder` (`core/stores/`), persist run-scoped turn/cost/token/admitted-call-ID progress at recoverable effect boundaries (`core/conversation.go:352`, `core/drive_turn.go:399,966`, `core/native_effects.go:169,234`, `core/lifecycle_suspend.go:159`, `core/recover.go:434,828,989`). Strengthen `core/native_recovery_contract_test.go:223` to crash a real `Send`-started run without manual `Run.Turn` seeding (`limits.recovery-keeps-live-progress`, `recovery.pending-batch-not-double-charged`).
- [ ] 4.2 Attach `LimitsState.ResumeBranch` to the shared parent cost tree (`core/chains/limits.go:225,501`, `core/lifecycle_suspend.go:162`, `core/resume.go:727`; `limits.resumed-child-charges-parent-cost`). Stop with `StopLimit` once the final `MaxToolCalls` batch settles (`core/drive_turn.go:374,1207`; `limits.max-tool-calls-stops-before-turn`). Enforce `ShareFixed` when parent `MaxCost == 0` before recording child completion (`core/flow_tool.go:260-418`; `subflows.share-fixed-unbounded-parent`).
- [ ] 4.3 Route recipe deprecation redirects through the applicable flow/stack middleware while keeping single settlement at successor pricing (`core/recipe_flow.go:17`, `core/native_flow.go:88,104`, `core/deprecated.go:145`; `limits.recipe-redirect-governed`). Verify group 4 with `timeout 3m go test -timeout 3m -race -p 2 ./core ./core/chains -run 'TestLimit|TestTokenBudget|TestRecipe|TestSubflow'`.

## 5. Tracking, attach, detached prep, shutdown, retention retry, and Explain

- [ ] 5.1 Prefer `SessionRunFinder` for `Cancel`/`Steer` and tie local tracking to worker completion (`core/conversation.go:619,727,856`, `core/conversation_steer.go:25`). Refresh durable run row on remote `AttachStream` after empty catch-up and surface missing terminal records (`core/conversation_stream.go:29,41`; `streams.remote-attach-terminates`).
- [ ] 5.2 Drop shutdown tracking on preparation failure (`core/conversation.go:345`, `core/stream_lifetime.go:213,244,315`), share completion/result across repeated `Shutdown` calls (`core/shutdown.go:129,146,186`; `runtime.shutdown-waits-and-shares-result`), and release health probes in `Stack.Close` (`core/health.go:28,36`, `core/shutdown.go:213`). Move detached credential resolution onto the bounded worker context with heartbeat (`core/conversation.go:371,380`, `core/stream_lifetime.go:54`; `streams.detached-cred-bounded`).
- [ ] 5.3 Add optional durable eviction-pending discovery/completion in `core/stores/retention.go` and `core/stack_maintain.go:139,305`, and test fresh-stack retry in `core/stack_maintain_test.go:823` (`stores.eviction-retry-survives-restart`). Clone mutable `Explain` preview inputs and detach returned samples (`core/explain.go:92`, `core/native_preview.go:20,31`). Verify group 5 with `timeout 3m go test -timeout 3m -race -p 2 ./core ./core/stores -run 'TestShutdown|TestAttach|TestStackMaintain|TestExplain|TestHealth|TestDetached'`.

## 6. Integration check

- [ ] 6.1 Register new scenario IDs in `openspec/scenarios.json`, regenerate `docs/design/types.md`, and run `just lint`, `just spec`, and `timeout 5m go test -timeout 5m -short -race -p 2 -parallel 2 ./core/...`.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
