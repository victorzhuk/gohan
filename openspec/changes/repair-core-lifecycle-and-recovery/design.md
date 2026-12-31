# Design

## Context

Inspection of `core/` and `core/runtime/` at `4356bc5` found multiple paths where crashes, disconnects, stalled consumers, concurrent recovery sweeps, or child resumptions violate durability, accounting, or liveness guarantees. Three existing tests masked these bugs: `native_stall_test.go` released the consumer before requiring worker progress, `native_recovery_contract_test.go` seeded `Run.Turn` manually, and `stack_maintain_test.go` retried on the same `Stack` instance.

**ADR reservation:** `ADR-0254` defines the optional `RunProgressRecorder` and durable run-eviction pending-ID discovery surfaces, the `ResumeBranch` cost-tree semantics, and multi-call child-suspension slot binding.

## Decisions

- **Full-buffer stall switch:** Add a `detachDurable()` transition on `streamHandoff` called directly when `StallGuard` fires with `StallDetach` (and wake `q.space.Broadcast()`). Once detached, `push` drops queue waits immediately while durable `EventLog` writes continue, and a consumer that later returns observes the terminal boundary from durable state.
- **Bounded completion writes:** Wrap post-tool history appends for settled shielded calls and terminal `Finish`/event writes in a bounded `context.WithTimeout(context.WithoutCancel(ctx), completionBound)` so caller cancellation never leaves dangling tool calls or `Running` rows.
- **Preemption and sibling preservation:** Write pending batch calls into `nativeBackend.Driver.Batch` before advancing `Native.Step` phase to `batch`. When a child subflow suspends inside a multi-call batch, persist every already-settled sibling result into `Batch.Results` and store the suspended call's slot ID alongside `Checkpoint.Child`.
- **Progress and eviction durability:** Add optional `RunProgressRecorder` (persisting `Turn`, `Cost`, `Tokens`, and run-scoped admitted tool call IDs at recoverable effect boundaries) and optional durable eviction-pending discovery/completion so recovery never resets live budgets, counts prior runs, or loses eviction retries across restarts. Keep `Runs` frozen.
- **Cost tree in `ResumeBranch`:** Attach `ResumeBranch` to the caller's `treeSpend` (tracking seed offsets separately so already-charged spend is never double-counted) and persist tree cost/tokens consistently on suspension and chained settlement.
- **Concurrent recovery runtimes:** Prefer a runtime factory or serialize legacy single-instance `WithRecoveryRuntime` registrations with a per-flow mutex (without changing existing option signatures).
- **Shutdown & probes:** Store a completion channel and final error on the stack's shutdown state so concurrent/repeated `Shutdown` callers block until completion and receive the original outcome. Delete the stack's entry from the health-probe registry in `Stack.Close` and ignore late registrations after close.
- **Recipe redirects:** Construct the successor attempt through the flow and stack model chain inside `RecipeModelFor` rather than bypassing middleware from inside `endpointTerminal`, keeping single settlement at successor pricing.
- **Test strengthening:** Rewrite the three weak test witnesses (`native_stall_test.go`, `native_recovery_contract_test.go`, `stack_maintain_test.go`) to exercise full blocked buffers, real `Send`-started crashes, and fresh-stack eviction retries.

## Verification

Run `timeout 5m go test -timeout 5m -race -p 2 -parallel 2 ./core/...` covering all new scenario IDs plus carried regression suites (`TestRecovery*`, `TestStall*`, `TestShutdown*`, `TestSubflow*`, `TestTokenBudget*`, `TestStackMaintain*`, `TestExplain*`), then `just lint` and `just spec`.
