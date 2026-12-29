## ADDED Requirements

### Requirement: Continue carries a non-approval discriminator

`Continue()` MUST return a `stores.ResumeInput` with `VerdictContinue`, distinct from the zero-valued `VerdictApprove`. A `HumanApproval` checkpoint MUST refuse `VerdictContinue` even if the caller is eligible to approve. `Scheduled`, `AwaitingControl`, and `Preempted` checkpoints still accept a legacy empty wake with the zero verdict.

```go
const VerdictContinue ApprovalVerdict = 3
```

#### Scenario: Continue cannot approve a human-approval token
ID: `suspension.continue-cannot-approve`
- **WHEN** an eligible approver calls `Resume` on a `HumanApproval` checkpoint with `Continue()`
- **THEN** `Resume` refuses the input and leaves the checkpoint pending
