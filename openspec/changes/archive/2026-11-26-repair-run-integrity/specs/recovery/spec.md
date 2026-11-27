## ADDED Requirements

### Requirement: Abandoned run records its stop reason

Recovery SHALL use terminal-write narrowing when it abandons a run.

#### Scenario: Abandonment records failure reason
ID: `recovery.abandoned-run-records-stop-reason`
- WHEN recovery abandons a run on a runs store with `FinishReasonRecorder`
- THEN the run finishes `Failed` with `StopFailed`
