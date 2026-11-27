## ADDED Requirements

### Requirement: Provider and partial-persistence failures remain visible

When a provider fails during streaming and persistence of the partial turn also fails, the driver SHALL return both causes. A persistence failure SHALL NOT be masked by provider classification or reported as terminal success. Controlled cancellation SHALL retain its existing no-partial-append behavior.

#### Scenario: Partial append fails after a provider error
ID: `runtime.provider-error-kept-on-append-failure`
- WHEN the provider fails mid-stream and the partial-history append fails
- THEN the returned error exposes both the model error and the append cause
- AND the driver does not report a successful terminal result

### Requirement: Retry turns and attempt state survive recovery

The native driver SHALL persist a truncation retry turn or structured-output repair turn before the next model call. It SHALL persist enough run-scoped progress to restore attempt counts and retry allowance without interpreting arbitrary user history as retry state. Recovery SHALL preserve append ordering and SHALL NOT duplicate the turn or execute a truncated call. Unsupported future progress representations SHALL be rejected.

#### Scenario: A crash follows a retry append
ID: `runtime.retry-turn-persisted`
- WHEN a process crashes after persisting a repair or truncation retry turn but before the next model call
- THEN recovery supplies that turn once and retains the consumed attempt budget and retry allowance

#### Scenario: A crash precedes a retry append
ID: `runtime.retry-turn-append-interrupted`
- WHEN a process crashes before a retry turn is durably appended
- THEN recovery does not treat the uncommitted turn as persisted or execute its truncated call

### Requirement: Native loop tests exercise the production lifecycle

Tests that witness native turn-loop contracts SHALL exercise the production native effects through the lifecycle. Rebinding a test SHALL preserve its contract assertions and scenario coverage.

#### Scenario: A native turn scenario is rebound
ID: `runtime.production-loop-witness`
- WHEN an existing native turn-loop scenario is rebound from a non-production loop
- THEN its production lifecycle witness asserts the same contract
