# Design

## Context

Security and authority invariants across `core/` and `std/permission` contain fail-open paths where invalid inputs, outages, missing checks, or shared zero values grant execution or destroy data across tenants/subjects. This change owns every permission, identity, control-fencing, redaction, residency, and erasure fix so `repair-core-lifecycle-and-recovery` can build on a hardened authority boundary.

**ADR reservation:** `ADR-0253`.

## Decisions

- **Confidence and decider error precedence:** Invalid minimum-confidence options fall back to `1`. Invalid decision confidence produces `Ask`, which a valid standing grant may resolve. A decider error also produces `Ask`, but a standing grant cannot override it.
- **`Continue()` discriminator:** Use `VerdictContinue` for explicit continuation. Keep zero-valued `VerdictApprove` for legacy decoding. Scheduled, control-wait, and preempted checkpoints accept either empty wake. Human approval rejects `VerdictContinue`.
- **Idempotency replay authorization:** On `OperationExistsError` in `Send` and `Continue`, require a run store with `ByID`. Check that the run belongs to the target or its matching shadow session. Verify the caller's ownership or write scope before `reattach`.
- **Duplicate tool refusal:** In `NewNativeConversationWithTools`, reject added names that match a base tool or another added tool. The existing lookups do not change.
- **Chained resume principal separation:** Pass the verified decision approver through `ResumeChild` distinctly from `cp.Originator`'s execution context; validate approval eligibility against the decision approver, then reissue the originator's credentials only for post-approval execution.
- **Takeover and handoff fencing:** Serialize lease admission with takeover on the same Stack. Check control before preempted recovery consumes a token. Model handoff uses `SetControlIf` when present. Otherwise it checks and updates control under the same Stack gate. This fallback does not fence other processes.
- **Erasure completeness and generation fencing:** Require owner self-erasure or `types.ScopeSessionErase` within the target tenant. Preflight every configured deletion target before deleting a session. If the session log implements both generation-aware interfaces, only completion for the matching generation clears the pending record. Otherwise the Stack serializes legacy erasures. See ADR-0253 for the cross-process limit.
- **Native redaction & residency:** Bind the stack/conversation redactor and policy into `stream_lifetime.go`, `drive_turn.go`, and `lifecycle_suspend.go` so durable history appends and checkpoint envelopes (approvals + encoded batch state) are redacted before persistence. Expand `checkResidency` in `core/build.go` to check `EventLog`, `OutputStore`, `Notes`, `Feedback`, `Audit`, and conversation-level overrides.
- **Approval escalation step:** In `std/permission/expiry.go`, add a positive `WithEscalationStep(time.Duration)` option (with a safe positive default documented in ADR-0253) so `Expire` schedules the next tier strictly in the future, guard `q.pending` with `sync.Mutex`, and add `Cancel`/`Resolve` to drop settled entries.
- **Backlog consumption:** This change lands before `repair-core-lifecycle-and-recovery` and consumes 5 `docs/backlog.md` rows upon archive.

## Verification

Write focused unit and integration tests using exact scenario IDs in `core/permission/`, `std/permission/`, and `core/`. Exercise: `NaN`/`±Inf`/`1.5` confidence, decider error with standing grant, `Continue()` on `HumanApproval`, duplicate names in `NewNativeConversationWithTools`, cross-session idempotency replay, separate-approver chained resume, `TakeOver` racing `Send`/handoff/`recoverPreemptedRun`, cross-subject erasure with `ScopeSessionRead` refused and `ScopeSessionErase` accepted, absent store eraser failing before first delete, recreated session generation fencing, redacted native history/checkpoints, and `checkResidency` across all 10 store ports.

Run the integrated race, lint, spec, and test gates listed in `tasks.md`.
