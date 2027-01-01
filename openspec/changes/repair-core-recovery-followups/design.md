# Design

## Context

Wave 2 repaired the primary recovery, takeover, redaction, and suspension paths. Grill 6 sampled the repaired seams and their direct callers and found seven adjacent interleavings the single-path fixes missed. All fixes enforce existing contracts; no port grows and no spec changes.

## Decisions

- **Consumed recovery control gate (core-1):** the consumed-checkpoint pass in `core/recover.go` reads the session control state under the same admission gate the live pass uses; a `ControlHuman` session refuses recovery-driven execution. Takeover cancellation remains limited to runs live at takeover; the gate, not takeover, covers the consumed-suspended interval.
- **Redacted approval edits (core-2):** `core/resume.go` applies the configured redaction policy to edited arguments in both the approval record and the pending call before encoding the checkpoint, mirroring `core/lifecycle_suspend.go:169-174`.
- **Dual-child settlement (core-3):** the batch scheduler reports every unresolved suspension; `drive_turn.go` installs a continuation for each parked child and never settles a real token as `not_executed`. Resume selects each child slot by its binding.
- **Append failure surfacing (core-4):** a sibling history append failure aborts the parent suspension save and surfaces the append error; the driver never persists a multi-call checkpoint without its slot binding.
- **Shutdown admission fence (core-5):** recovery re-checks shutdown after the gate wait and before lease acquisition, including the preempted token-consumption path; an admission that loses the race releases its durable state or registers before drain completes.
- **Cost lineage seed subtraction (core-6):** cost lineage subtracts each resumed child's restored seed exactly as token lineage does; `RowCost` for a branched parent no longer includes the seed twice.
- **Store error classification (core-7):** `PendingInput`, `SuspensionToken`, and `ConsumeIf` errors classify as absence/contention only for the documented sentinels; other errors propagate so `Recover` cannot report success over a store outage.

## Verification

Focused `-race` witnesses per finding under outer timeouts (`timeout 3m go test -timeout 3m -race -p 2 -parallel 2 ./core/... ./core/chains/... ./core/runtime/...`), then `just lint`, `just spec`, `just test` on the integrated revision. Driver-requested witnesses: consumed recovery after takeover, recovery admission across shutdown, redacted checkpoint edits, dual child suspension, sibling append failure, depth-two restored spend, preempted store errors.
