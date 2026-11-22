## ADDED Requirements

### Requirement: Recovery selects one backend consistently

Recovery SHALL use an explicit recovery runtime when one is registered for the flow. Otherwise, it SHALL use the native runtime for a resolved native definition. Recovery SHALL use the selected runtime for checkpoint decoding and recovered execution. A foreign or unknown flow without a recovery runtime SHALL retain the existing abandonment behavior.

#### Scenario: Native recovery without explicit registration
ID: `recovery.native-definition-drives-recovery`
- WHEN a stale native run has a resolved definition and valid limits but no explicit recovery runtime
- THEN recovery reclaims and drives it with the native runtime

#### Scenario: Explicit backend overrides native derivation
ID: `recovery.explicit-backend-overrides-native`
- WHEN a native flow has an explicit recovery runtime and recovery decodes and drives its checkpoint
- THEN both operations use the explicit runtime

### Requirement: Consumed decisions retain live resume semantics

Recovery SHALL route a consumed chained decision to the child using live resume semantics. It SHALL preserve child re-suspension, parent settlement, authorization, approval lineage and token fencing. Recovery SHALL apply an edit to the active request only, with the live approval generation and invalidation rules. Recovery SHALL preserve the pending queue tail.

#### Scenario: A consumed child decision survives a crash
ID: `recovery.chained-decision-routes-to-child`
- WHEN a child delivery is consumed and the process dies before the resume lease
- THEN recovery delivers the input to the child and settles the parent with the child outcome rather than the raw input

#### Scenario: An edit preserves the pending tail
ID: `recovery.chained-edit-head-only`
- WHEN recovery applies an edit to the active request with other requests pending
- THEN only the active request changes and its previous approvals are invalidated
- AND the pending tail retains its arguments and decisions

#### Scenario: A child suspends again during recovery
ID: `recovery.chained-child-resuspends`
- WHEN the resumed child suspends again during recovery
- THEN the parent remains suspended with the new child suspension and does not settle the pending call prematurely

#### Scenario: Recovery repeats after child completion
ID: `recovery.chained-settlement-idempotent`
- WHEN recovery is interrupted after child completion and runs again before or after parent settlement
- THEN no child effect or parent result is duplicated
- AND recovery fails closed if the durable state cannot establish the outcome

### Requirement: Recovery isolates candidate failures

Recovery SHALL continue independent preempted, stale and consumed candidates after a run fails. It SHALL join candidate, discovery and cleanup errors. On cancellation it SHALL start no more work and return the context error with earlier failures. Expected lease or token-fence contention is benign. Recovery SHALL report and count each other failed reclaim or resume-lease operation once.

#### Scenario: A failed candidate does not starve another
ID: `recovery.sweep-continues-after-error`
- WHEN one candidate fails and another candidate is recoverable in the same sweep
- THEN recovery attempts the second candidate and returns the first failure

#### Scenario: Store acquisition fails
ID: `recovery.reclaim-error-counted`
- WHEN reclaim fails with a store outage rather than an expected contention refusal
- THEN recovery reports the cause and records one failure for that operation

#### Scenario: Discovery and candidate failures coexist
ID: `recovery.sweep-joins-discovery-failure`
- WHEN a stale candidate fails and consumed-checkpoint discovery fails during the same sweep
- THEN the returned error exposes both causes

#### Scenario: Cancellation stops new recovery work
ID: `recovery.sweep-cancellation`
- WHEN the context is canceled after a candidate failure
- THEN recovery starts no further candidate and returns both the cancellation and the collected failure
