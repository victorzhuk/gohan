## ADDED Requirements

### Requirement: Handoff error and FlowFunc signature parity

A tool requesting human handoff MUST return `*types.HandoffError` (retiring conflicting prose that cites `SuspendTool(HumanHandoff, ...)`). The normative `FlowFunc` signature MUST include variadic `...FlowOption` parameters matching `core/flow.go`.

#### Scenario: FlowFunc and handoff declarations match shipped API
ID: `flow.handoff-and-flowfunc-parity`
- **WHEN** `flow` contracts are compared against `core/flow.go`, `core/types/errors.go`, and `core/tool_request_human.go`
- **THEN** `FlowFunc` accepts `...FlowOption` and human handoff is expressed exclusively via `*types.HandoffError`
