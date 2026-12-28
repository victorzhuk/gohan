## ADDED Requirements

### Requirement: Approval record ownership and context trust boundary

`types.Approval` MUST expose only the approver and timestamp, matching `core/types/identity.go`; approval verdict and grant duration live on `stores.ResumeInput`. The context contract MUST distinguish internal execution state (`chains.LimitsState`, attempt tracking) from identity values, state which setters are supported extension points for trusted in-process callers, and state that authorization is enforced at each protected operation rather than inferred from unexported context keys alone.

#### Scenario: Approval shape and context model match implementation
ID: `identity.approval-and-context-parity`
- **WHEN** `openspec/specs/identity/spec.md` is checked against `core/types/identity.go` and `core/stores/checkpoint.go`
- **THEN** `types.Approval` omits `Verdict`, `stores.ResumeInput` owns `Verdict` and `ScopeTTL`, and trusted in-process setters are documented separately from untrusted input
