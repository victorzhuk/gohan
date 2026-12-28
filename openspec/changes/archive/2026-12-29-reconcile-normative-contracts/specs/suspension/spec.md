## ADDED Requirements

### Requirement: ResumeInput ScopeTTL and HandoffError parity

Normative `suspension` contracts MUST declare `ResumeInput.ScopeTTL` alongside `Verdict` and `Approver`, and MUST specify tool-raised human handoff via `*types.HandoffError` (retiring conflicting prose that cites `SuspendTool(HumanHandoff, ...)`).

#### Scenario: Suspension contract matches ResumeInput and HandoffError
ID: `suspension.resume-input-and-handoff-parity`
- **WHEN** `openspec/specs/suspension/spec.md` is checked against `core/stores/checkpoint.go` and `core/tool_request_human.go`
- **THEN** `ResumeInput.ScopeTTL` is declared and human handoff uses `*types.HandoffError`
