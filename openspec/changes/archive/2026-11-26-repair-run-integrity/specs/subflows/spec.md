## ADDED Requirements

### Requirement: Sub-flow lease heartbeat failure is visible

The driver SHALL record exactly one dropped write for each failed child-call lease heartbeat, with the child run and session IDs. Successful renewals SHALL update the current lease.

#### Scenario: Child lease heartbeat fails
ID: `subflows.heartbeat-failure-recorded`
- WHEN a child-call lease heartbeat fails
- THEN the failure is logged and counted once as a dropped write with `lease.RunID` and the child session ID before the next tick
- AND a successful renewal updates the lease used by the next attempt

## MODIFIED Requirements

### Requirement: Effect derivation

`FlowAsTool` MUST derive the tool effect from a known child's registered tools. A registered child with zero tools has a `ReadOnly` floor. `WithChildEffect` MUST NOT lower a known floor. The constructor MUST refuse an opaque or unregistered child until `WithChildEffect` declares its effect.

This change owns rule 3 of the main `subflows` Contract. Replace the implicit `ReadOnly` default for opaque children with this requirement.

#### Scenario: side effect dominates
ID: `subflows.effect-derived`
- WHEN a child flow registers one `SideEffect` tool among `ReadOnly` ones
- THEN the `FlowAsTool` spec is `SideEffect` and the parent's permission gate applies to the call

#### Scenario: tightening only
ID: `subflows.effect-tighten-only`
- WHEN `WithChildEffect(ReadOnly)` is applied to a child that derives `SideEffect`
- THEN `FlowAsTool` returns an error

#### Scenario: Opaque children require a declared effect
ID: `subflows.opaque-child-requires-effect`
- WHEN `FlowAsTool` receives an opaque or unregistered child without `WithChildEffect`
- THEN it returns an error naming the child and the option
- AND an explicit `WithChildEffect(types.ReadOnly)` permits construction
- AND a known registered child with zero tools permits construction without the option
