## ADDED Requirements

### Requirement: Run-ID-fenced HTTP cancellation

`CancelRun` MUST fence cancellation to the exact `runID` named in the request path at the mutation boundary so a racing successor run on the same session cannot be cancelled.

#### Scenario: CancelRun never cancels a successor run
ID: `interop.cancel-run-fenced`
- **WHEN** run `r1` completes and run `r2` starts on the same session between lookup and cancellation for `CancelRun(r1)`
- **THEN** `r2` remains running and `CancelRun(r1)` does not cancel `r2`
