# Suspension and resume

Capability: `suspension` · Spec v1.4 (ADR-0219) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `suspension` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.3 Suspension

```go
type ResumeToken string

type SuspendReason string

const (
	HumanApproval    SuspendReason = "human_approval"
	AwaitingExternal SuspendReason = "awaiting_external"
	AwaitingBatch    SuspendReason = "awaiting_batch"
	AwaitingTool     SuspendReason = "awaiting_tool"
	AwaitingControl  SuspendReason = "awaiting_control"
	AwaitingInput    SuspendReason = "awaiting_input"
	Scheduled        SuspendReason = "scheduled"
	Preempted        SuspendReason = "preempted"
	HumanHandoff     SuspendReason = "human_handoff"
)

type SuspendError struct {
	Token   ResumeToken
	Reason  SuspendReason
	Payload any
	WakeAt  time.Time
}

type ResumeInput struct {
	Approver *Principal
	Verdict  ApprovalVerdict
	ScopeTTL time.Duration
	Args     json.RawMessage
	Data     json.RawMessage
	Reason   string
}

func Approve() ResumeInput
func Reject(reason string) ResumeInput
func EditArgs(args json.RawMessage) ResumeInput
func Deliver(data json.RawMessage) ResumeInput
func Continue() ResumeInput

type ApprovalVerdict int

const (
	VerdictApprove ApprovalVerdict = iota
	VerdictReject
	VerdictEdit
)

type InputRequest struct {
	Prompt string
	Schema json.RawMessage
}

var (
	ErrTokenConsumed  = errors.New("gohan: resume token already consumed")
	ErrTokenExpired   = errors.New("gohan: resume token expired")
	ErrTokenMismatch  = errors.New("gohan: resume token belongs to another flow or runtime")
	ErrInputInvalid   = errors.New("gohan: delivered input does not match the requested schema")
	ErrNotSuspendable = errors.New("gohan: this flow cannot suspend or resume")
)

type Waker interface {
	Schedule(ctx context.Context, t ResumeToken, at time.Time) error
}
```

Sources of suspension:

- Gate `Ask` → `HumanApproval`, payload = the `ApprovalRequest` built from the pending `ToolUse` (`permission`), which carries that `ToolUse` in its `Call` field and is what the approver's client fetches through `Inspect(runID)`.
- A tool returns `gohan.SuspendTool(reason, payload)` for a resumable reason → e.g. `AwaitingTool` with a job handle; `Resume(Deliver(result))` becomes the tool result. `HumanHandoff` is non-resumable (`ErrNotSuspendable`) and handoff is raised via `*types.HandoffError` (next bullet).
- A tool or flow asking the user for structured data → `AwaitingInput` with `InputRequest{Prompt, Schema}`; `Resume(Deliver(data))` is validated against the schema (`interop`).
- A provider batch submission → `AwaitingBatch`.
- `Scheduled` → gohan calls `Waker.Schedule(token, WakeAt)`; the user's scheduler calls `Resume(token, Continue())`. The legacy empty `Deliver(nil)` is also accepted.
- `HumanHandoff` → a tool or flow returned `*types.HandoffError` (via `request_human`); the run is not suspended but ends `Done{Reason: StopHandedOff}` and the session's `Control` becomes `ControlHandoffRequested` (`flow` *Takeover*); there is no token to resume (`HumanHandoff` passed to `SuspendTool` fails with `ErrNotSuspendable`).
- `Preempted` → the harness suspended the run during `Stack.Shutdown` (`runtime`); the client or `Recover` resumes with an empty wake.
- Emergency-control state stale or unavailable before a new effect → `AwaitingControl` (ADR-0079); resumed automatically by the flags provider's freshness watcher or by `Waker` at the maximum wait, after which the effect is denied.

Rules: a token is single-use and is consumed by the first `Resume` that decides the suspension — `Approve` reaching quorum, `Reject`, `EditArgs`, `Deliver` or `Continue`; a `Resume` refused for approver eligibility or recorded as a partial approval while `Quorum > 1` does not consume it and the run stays suspended (`permission`); a suspension inside a sub-flow surfaces as the parent's suspension with a chained token (`subflows`); resume on another pod works; `Resume` with a token from a different flow or runtime returns `ErrTokenMismatch` before any component runs. A checkpoint consumption error carries the applicable token sentinel and never the supplied token or a substring of it.

Direct `Resume` requires `CheckpointResumer` on `Checkpoints` and `CheckpointRuns` on `Runs`. It does not require `ResumeReadyLister` on `Checkpoints`. Recovery retains ready-checkpoint listing and conditional token consumption.


## Requirements

### Requirement: Continue carries a non-approval discriminator

`Continue()` MUST return a `stores.ResumeInput` with `VerdictContinue`, distinct from the zero-valued `VerdictApprove`. A `HumanApproval` checkpoint MUST refuse `VerdictContinue` even if the caller is eligible to approve. `Scheduled`, `AwaitingControl`, and `Preempted` checkpoints still accept a legacy empty wake with the zero verdict.

```go
const VerdictContinue ApprovalVerdict = 3
```

#### Scenario: Continue cannot approve a human-approval token
ID: `suspension.continue-cannot-approve`
- **WHEN** an eligible approver calls `Resume` on a `HumanApproval` checkpoint with `Continue()`
- **THEN** `Resume` refuses the input and leaves the checkpoint pending

### Requirement: Suspension and resume

A suspension MUST be resumable exactly once through its single-use resume token, and `Resume` with a token from another flow or runtime MUST return `ErrTokenMismatch` before any component runs.

#### Scenario: approve on another pod
ID: `suspension.approve-on-another-pod`
- WHEN the gate returns Ask for `create_booking` on pod 1
- THEN `Invoke` returns `*SuspendError{Reason: HumanApproval}`
- AND WHEN pod 2 calls `Resume(ctx, token, Approve())` with principal `op` in `ctx`
- THEN the tool executes once, as the originator, with `ApprovalFrom(ctx)` = op, and the flow completes

#### Scenario: token reuse
ID: `suspension.token-reuse`
- WHEN the same approval message is delivered twice
- THEN the second `Resume` returns `ErrTokenConsumed` and the tool is not executed again

#### Scenario: reject and edit
ID: `suspension.reject-and-edit`
- WHEN `Reject("no")` / `EditArgs(x)` is used
- THEN the model sees error result "no" / the tool executes with `x`

#### Scenario: approval notice delivered
ID: `suspension.approval-notice-delivered`
- WHEN a `Detached` run suspends with `HumanApproval` and no client is attached
- THEN a `RunNotice{Kind: NoticeSuspended, Reason: "HumanApproval"}` reaches the tenant's `Notifier`, and the approver's client fetches the `ApprovalRequest` through `Inspect(runID)`

#### Scenario: async tool
ID: `suspension.async-tool`
- WHEN a tool returns `SuspendTool(AwaitingTool, handle)`
- THEN `Invoke` returns `*SuspendError{Reason: AwaitingTool, Payload: handle}`
- AND WHEN `Resume(token, Deliver(result))` is called
- THEN `result` becomes the tool result and the run continues

#### Scenario: scheduled
ID: `suspension.scheduled`
- WHEN a flow suspends with `Scheduled` and `WakeAt=t`
- THEN `Waker.Schedule(token, t)` is called exactly once

#### Scenario: mismatch
ID: `suspension.mismatch`
- WHEN a token from flow A is resumed on flow B
- THEN `ErrTokenMismatch` before any component runs

### Requirement: Checkpoint errors omit resume tokens

Memory and PostgreSQL checkpoint consumption errors SHALL omit the supplied resume token and every substring derived from it. Their error chains SHALL retain the applicable token sentinel.

#### Scenario: Checkpoint errors omit token material
ID: `suspension.token-absent-from-store-errors`
- WHEN checkpoint consumption fails for a mismatched, consumed or expired resume token
- THEN the error chain contains the applicable sentinel and no token material

### Requirement: Direct resume needs token operations only

Direct `Resume` SHALL require conditional token operations on checkpoints and fenced resume leases on runs. It SHALL NOT require a ready checkpoint listing capability. Recovery SHALL retain ready checkpoint listing.

#### Scenario: Token-capable stores without listing can resume
ID: `suspension.resume-needs-token-operations-only`
- WHEN the checkpoints store implements `CheckpointResumer` without `ResumeReadyLister` and the runs store implements `CheckpointRuns`
- THEN `Resume` proceeds with conditional token consumption

### Requirement: ResumeInput ScopeTTL and HandoffError parity

Normative `suspension` contracts MUST declare `ResumeInput.ScopeTTL` alongside `Verdict` and `Approver`, and MUST specify tool-raised human handoff via `*types.HandoffError` (retiring conflicting prose that cites `SuspendTool(HumanHandoff, ...)`).

#### Scenario: Suspension contract matches ResumeInput and HandoffError
ID: `suspension.resume-input-and-handoff-parity`
- **WHEN** `openspec/specs/suspension/spec.md` is checked against `core/stores/checkpoint.go` and `core/tool_request_human.go`
- **THEN** `ResumeInput.ScopeTTL` is declared and human handoff uses `*types.HandoffError`
