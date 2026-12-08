## ADDED Requirements

### Requirement: Probe consumption at attempt time

Candidate reads MUST NOT consume half-open probes. Acquire a probe only after admission to enter the provider, once per invocation including retry. Only the probe's owner can settle or release it. Until then, outcomes from other attempts MUST NOT change the breaker's state. A failover-eligible probe failure MUST reopen the breaker before another probe can enter.

#### Scenario: candidates preserve the half-open probe
ID: `routing.candidates-preserve-probe`
- **WHEN** one endpoint's breaker is half-open and the candidate view is read but an earlier endpoint serves the call
- **THEN** the half-open endpoint's probe remains unconsumed and its breaker still admits the probe on a later attempt

#### Scenario: denied candidate consumes no probe
ID: `routing.denied-candidate-keeps-probe`
- **WHEN** the fallback attempts a half-open endpoint and admission denies it before the provider is entered
- **THEN** the endpoint's probe stays unconsumed and a later attempt can still acquire it

#### Scenario: all candidates denied ends the call without probes
ID: `routing.all-candidates-denied-terminal`
- **WHEN** every endpoint in the candidate snapshot loses admission
- **THEN** the call returns the admission refusal as its terminal result and no half-open probe in the snapshot was consumed

### Requirement: Cancellation-neutral breaker accounting

An error caused by the caller's own cancellation or deadline MUST preserve the endpoint's failure history. A cancelled half-open attempt MUST release its probe reservation without closing or reopening the breaker. Consumer stop or cancellation without a provider error MUST record neither success nor failure.

#### Scenario: caller cancellation preserves the breaker
ID: `routing.cancellation-preserves-breaker`
- **WHEN** the caller cancels or the caller's deadline expires while an endpoint streams and that endpoint's breaker holds prior failover-eligible failures
- **THEN** neither outcome is counted as a failure, the breaker keeps its failure count, and only the cancelled attempt's reservation is released
- **AND** if the cancelled call held the half-open probe, exactly one subsequent concurrent contender can acquire it
- **WHEN** a provider timeout fails the attempt while the caller is still waiting
- **THEN** the timeout keeps its existing provider-error accounting and is not treated as caller cancellation
- **WHEN** an attempt ends by consumer stop or cancellation without a provider error
- **THEN** no success is recorded and the failure history is unchanged
