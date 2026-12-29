# Proposal

## Why

The core permission gate, resume authorization, control fencing, redaction, residency, and erasure paths contain high-severity fail-open and cross-subject authorization defects at baseline `4356bc5`. Specifically: invalid decider confidence (`NaN`/`±Inf`/out of range) can authorize calls; decider errors can be converted to `Allow` by standing grants; `Continue()` shares zero-value `VerdictApprove` and can approve a `HumanApproval` token; idempotency replay skips session authorization; duplicate tool additions authorize one implementation and execute another; chained resume overwrites the approver with the originator; takeover does not fence lease admission, automatic preempted recovery, or racing model handoffs; native history and checkpoints bypass redaction; `checkResidency` omits five store ports; and `EraseSubject` accepts `ScopeSessionRead`, skips unsupported non-session/grant erasers, and cannot distinguish recreated session generations.

Findings owned here: `arch5-1`, `arch5-2`, `arch5-3`, `arch5-4`, `core5-1`, `core5-2`, `core5-3`, `core5-8`, `core5-9`, `core5-10`, `core5-15`, `core5-16`, `core5-17`, `core5-31`, `stdg5-21`, `stdg5-22`, `stdg5-42` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

Promotes four rows from `docs/backlog.md`: dedicated erasure scope, conditional handoff control writes, control/lease admission fencing, fail closed for absent erasers, and separate recreated session erasure generations (5 rows total).

## What Changes

- Permission gate and policy (`core/permission/gate.go`, `std/permission/{policy,expiry,pending}.go`):
  - Reject non-finite and out-of-range `Decision.Confidence` and invalid `minConfidence` thresholds (fail closed to `Ask`).
  - Preserve decider-error fail-closed verdicts through grant evaluation so standing grants never turn a decider outage into `Allow`.
  - Enforce `SeparateFromOriginator` regardless of `RiskTier` and require non-empty `approver.Subject` / `e.owner != ""` in `Evaluator.check`.
  - Advance escalation deadlines by a positive configured step duration in `ExpiryQueue.Expire`, guard `q.pending` with `sync.Mutex`, add `Cancel`/`Resolve`, and delete zero-count keys in `PendingLimiter.Release`.
- Decision encoding, replay authorization, and tool uniqueness (`core/suspension.go`, `core/stores/checkpoint.go`, `core/resume.go`, `core/conversation.go`, `core/conversation_continue.go`, `core/native_conversation.go`, `core/native_effects.go`, `core/flow_tool.go`, `core/recover.go`):
  - Give `Continue()` an explicit non-approval discriminator (with documented legacy decode rules in ADR-0253) so it cannot approve a `HumanApproval` checkpoint.
  - Authorize `Send`/`Continue` idempotency replays (`OperationExistsError`) against the requesting principal and session before `reattach`.
  - Reject duplicate tool names across the merged table in `NewNativeConversationWithTools` and use one lookup for permission, scheduling, and execution.
  - Preserve the verified decision principal through `ResumeChild` instead of overwriting `Approver` with `cp.Originator`; reissue originator execution credentials after authorization.
- Takeover and control fencing (`core/conversation.go`, `core/resume.go`, `core/session_takeover.go`, `core/stream_lifetime.go`, `core/recover_preempted.go`):
  - Fence lease acquisition and automatic preempted recovery against `ControlHuman` before consuming tokens or admitting runs.
  - Make model-requested handoff control writes conditional on `ControlAgent` so an in-flight handoff cannot overwrite `ControlHuman`.
- Erasure, redaction, and residency (`core/erasure.go`, `core/stores/erasure.go`, `core/stores/session_memory.go`, `core/build.go`, `core/stream_lifetime.go`, `core/drive_turn.go`, `core/lifecycle_suspend.go`, `core/lifecycle_redaction.go`):
  - Introduce `types.ScopeSessionErase` for cross-subject erasure (removing `ScopeSessionRead` destructive authority while preserving owner self-erasure and tenant isolation).
  - Preflight every configured data-bearing store for erasure support before deleting sessions, and retain pending retry records until every required store confirms removal.
  - Add an opaque generation/claim-fenced optional completion surface so stale `CompleteErasure` calls never clear a newer pending record for a recreated session ID.
  - Enforce configured redaction on durable native history writes and suspension checkpoints (including approval records and encoded batch state).
  - Validate `EventLog`, `OutputStore`, `Notes`, `Feedback`, `Audit`, and conversation overrides in `checkResidency`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `permission`: fail-closed confidence/threshold validation, decider-error precedence over grants, risk-tier-independent separation, and escalation step duration.
- `identity`: dedicated `ScopeSessionErase` authorization scope for cross-subject erasure.
- `redaction`: preflight completeness across configured stores, generation-fenced erasure completion, native history/checkpoint redaction, and full residency validation.
- `suspension`: explicit non-approval discriminator for `Continue()` and legacy decoding rules.
- `flow`: idempotency replay session authorization, conditional handoff writes, and control/lease fencing against `ControlHuman` (including automatic preempted recovery).
- `stores`: optional generation-fenced erasure completion and conditional control/lease fencing seams.

## Impact

- Reserves **ADR-0253**.
- **BREAKING (authorization):** cross-subject `EraseSubject` callers carrying only `ScopeSessionRead` must adopt `types.ScopeSessionErase`; `Continue()` gains an explicit discriminator incompatible with treating zero-value `ResumeInput` as an approval.
- Serializes with `repair-core-lifecycle-and-recovery` on `core/conversation.go`, `core/resume.go`, `core/stream_lifetime.go`, and `core/recover.go`.
- Consumes 5 rows from `docs/backlog.md` upon archive.
