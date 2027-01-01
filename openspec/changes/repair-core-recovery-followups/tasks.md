# Tasks

## 1. Recovery and resume settlement

- [x] 1.1 Gate consumed-checkpoint recovery on session control and lease admission (`core/recover.go:134-169`, `core/session_takeover.go:217-233`); a `ControlHuman` session refuses recovery-driven execution. Witness `lifecycle.consumed-recovery-control-gated` (core-1).
- [x] 1.2 Redact edited approval arguments in both checkpoint representations before `UpdatePending` (`core/resume.go:589-598,1050-1067`), mirroring `core/lifecycle_suspend.go:169-174`. Witness `lifecycle.approval-edit-redacted` (core-2).
- [x] 1.3 Settle every suspending child in a batch: report all unresolved suspensions from `core/runtime/runtime_schedule.go:50-59,78-99` and `runtime_batch.go:128-142`, install each continuation in `core/drive_turn.go:1287-1325,1374-1398`, never persist a parked child as `not_executed`. Witness `subflows.dual-child-suspension-settled` (core-3).
- [x] 1.4 Surface sibling history append failures instead of saving an incomplete parent suspension (`core/drive_turn.go:1333-1352`, `core/drive_lifecycle.go:395-414`); a multi-call checkpoint always carries its slot binding (`core/resume.go:1006-1024`). Witness `subflows.sibling-append-failure-surfaced` (core-4).
- [x] 1.5 Fence recovery admission against shutdown after the gate wait and before lease acquisition, including preempted token consumption (`core/recover.go:134-169,271-289,343-348`, `core/recover_preempted.go:70-105`). Witness `lifecycle.recovery-shutdown-admission` (core-5).
- [x] 1.6 Subtract the restored child cost seed from cost lineage (`core/chains/limits.go:135-152,214-234,314-324`); depth-two branched-parent `RowCost` persists without the doubled seed (`core/resume.go:860-871`). Witness `subflows.nested-resume-cost-lineage` (core-6).
- [x] 1.7 Classify `PendingInput`/`SuspensionToken`/`ConsumeIf` store errors apart from absence/contention in `core/recover_preempted.go:42-58,99-103`, matching the lease-acquisition classification at `:105-114`. Witness `lifecycle.preempted-recovery-store-errors` (core-7).

## 2. Integration check

- [x] 2.1 Register the seven scenario IDs in `openspec/scenarios.json` (confirm namespace uniqueness), regenerate `docs/design/types.md` if any exported surface changes, run `just lint`, `just spec`, `just test`, and `timeout 3m go test -timeout 3m -race -p 2 -parallel 2 ./core/... ./core/chains/... ./core/runtime/...`; record revision, commands, exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
