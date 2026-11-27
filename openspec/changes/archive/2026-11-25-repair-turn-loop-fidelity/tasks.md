# Tasks

Coordinate source edits with `repair-native-run-limits` and `repair-native-recovery`. Configure valid limits in every affected native fixture.

## 1. Failure fidelity

- [x] 1.1 Set `Failed` for ordinary governed execution errors. Align the span, history, journal and `ToolFinished`. Preserve cancellation and control-error behavior.
- [x] 1.2 Join provider and partial-append failures. Preserve both causes and prevent classification from masking a failed durable write. Test the controlled-cancellation path separately.

## 2. Retry durability

- [x] 2.1 Persist truncation and repair turns before another model call. Record enough run-scoped state to restore attempt counts and retry allowance without guessing from arbitrary history.
- [x] 2.2 Preserve `HistoryVersion`, append ordering, pending-call reconstruction and idempotency. Define old-record behavior and reject unsupported future representations. Update `Explain`, the retry write-accounting requirement, and the existing recovery contract prose to state the retry exception.
- [x] 2.3 Test stale and checkpoint recovery with crashes before and after each append. Assert no duplicate messages or truncated-call execution. Assert the retry budget survives repeated recovery.

## 3. Loop consolidation

- [x] 3.1 Inventory all `driveTurns` callers, assertions and scenario bindings. Delete the loop and helpers used only by it. Rebind every test through the production native lifecycle with valid limits.
- [x] 3.2 Preserve each behavior assertion and scenario witness. For a dead-loop divergence, document the replacement production-path assertion and its contract. Execute every rebound scenario.

## 4. Contracts and closure

- [x] 4.1 Implement the tools, runtime and recovery spec deltas. Register and bind their scenario IDs. Keep all existing bindings.
- [x] 4.2 Add an ADR with an available identifier. Update changelog and persistence documentation. Regenerate the types index where required.
- [x] 4.3 Run `task lint`, `task spec`, and `task test`. Run targeted governed-error, append-failure, retry-recovery and rebound-loop tests, plus the root race leg. Confirm named scenarios execute and assertions cover their claims.

## Closure evidence

- `task lint` exit 0 (root, examples, postgres lint, redis).
- `task spec` exit 0: `registered=869 subtests=3782 covered=865 missing=4 missing_in_scope=0 unregistered=0 failed_legs=0`; the four omissions are the admitted M3-deferred `performance.live-*` rows and `subflows.child-events`.
- `task test` exit 0 across the workspace.
- `go test -race -timeout 10m -short ./...` exit 0 (root module).
- Targeted core, core/stores and adapter/postgres suites pass, including the six named scenario subtests and the crash-window witnesses.

## Open admissions

- Retry decisions (`onTruncated`, `repair`) remain caller-supplied driver hooks; no resolved flow-policy surface exists to bind them. ADR-0210 records this as a separate admission.
- The cancel-shield contract is witnessed in two layers (`std` middleware and the native lifecycle wait); an external-package integration witness remains separate test infrastructure.