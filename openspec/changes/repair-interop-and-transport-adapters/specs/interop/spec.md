## ADDED Requirements

### Requirement: Run-ID-fenced HTTP cancellation

`CancelRun` MUST fence cancellation to the exact `runID` named in the request path at the mutation boundary so a racing successor run on the same session cannot be cancelled.

#### Scenario: CancelRun never cancels a successor run
ID: `interop.cancel-run-fenced`
- **WHEN** run `r1` completes and run `r2` starts on the same session between lookup and cancellation for `CancelRun(r1)`
- **THEN** `r2` remains running and `CancelRun(r1)` does not cancel `r2`

## MODIFIED Requirements

### Requirement: MCP server

The MCP server MUST expose one flow as one stateless MCP tool and surface flow suspensions as `input_required` replies or Tasks. The server MUST persist task rows through `Runs` and `EventLog`, expose `tasks/get`, `tasks/cancel` and `tasks/updates`, enforce the task owner tenant and subject on every task method, and MUST NOT advertise `subscriptions/listen` or other unimplemented task capabilities (ADR-0259).

#### Scenario: approval as input_required
ID: `interop.server-input-required`
- WHEN an exposed flow suspends with `HumanApproval`
- THEN the reply is `input_required` carrying the resume token in `_meta`

#### Scenario: stateless retry resumes
ID: `interop.server-stateless-resume`
- WHEN the client retries with `inputResponses` on another pod
- THEN `Resume(token, in)` runs with `Approver` set to the OAuth-authenticated principal and the flow completes

#### Scenario: long flow as task
ID: `interop.server-long-task`
- WHEN a flow marked for the Tasks extension is called
- THEN `tools/call` returns a task, `tasks/get` reflects the run state and `tasks/updates` delivers `Seq`-ordered updates from the durable task rows
