## ADDED Requirements

### Requirement: RunSpendRecorder and Checkpoint recovery identity

Normative `stores` contracts MUST declare `RunSpendRecorder.RecordSpend`, `Run.Tokens`, `Checkpoint.RunID`, and discovery-only `Checkpoint.Token` (stating which operations populate `Token`, lease-fencing obligations, cumulative spend semantics, recorder precedence over `RunCostRecorder`, and behavior when absent).

#### Scenario: RunSpendRecorder and Checkpoint identity match core/stores
ID: `stores.spend-and-checkpoint-contract-parity`
- **WHEN** `task spec:types` checks `openspec/specs/stores/spec.md` against `core/stores`
- **THEN** `RunSpendRecorder` reports `match`, `Run.Tokens` and `Checkpoint.RunID` are declared, and discovery-only `Checkpoint.Token` ownership is documented

#### Scenario: Expired run excluded from active session discovery
ID: `stores.run-for-session-expired`
- **WHEN** a session's stored `Running` or `Resuming` run has an expired lease
- **THEN** `RunForSession` treats the session as having no active run
