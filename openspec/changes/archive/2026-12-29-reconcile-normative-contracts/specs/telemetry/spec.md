## ADDED Requirements

### Requirement: Eval export signal and label allow-list parity

The authoritative `telemetry` schema MUST declare `SignalEval` and `ExportRecord.Eval` under schema version `1`, specifying payload exclusivity across `Span`, `Metric`, and `Eval`, mixed-version reader behavior for unknown signals, and erasure treatment. The normative telemetry label allow-list MUST include `successor` (for `gohan.model.deprecated_routed`) and the bounded hedge/failover label chosen in ADR-0252.

#### Scenario: Eval signal matches core/types/telemetry_export.go
ID: `telemetry.eval-export-contract-parity`
- **WHEN** `task spec:types` checks `openspec/specs/telemetry/spec.md` against `core/types/telemetry_export.go` and `core/types/eval.go`
- **THEN** `SignalEval` and `ExportRecord.Eval` are declared with explicit exclusivity, compatibility, and erasure rules

#### Scenario: Label allow-list includes successor and hedge label
ID: `telemetry.label-allowlist-aligned`
- **WHEN** `std/telemetry/metrics.go` registers deprecation, hedge, and failover metrics
- **THEN** every emitted label is listed in the normative `telemetry` allow-list
