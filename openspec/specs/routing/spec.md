# routing Specification

Capability: `routing` · Spec v1.0 · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

Defines the endpoint-ordering policies the router exposes and the invariants they keep, so a caller can reason about which endpoint is tried first and what class preference may never change.


## Contract

`Static` MUST keep endpoints in declaration order and MUST be the default policy. `ByLatencyClass` MUST be selected by naming one latency class. It MUST place endpoints whose model profiles carry that class before all other endpoints. Both groups MUST keep declaration order.

Selecting a class MUST NOT remove other endpoints, which remain fallback candidates. It MUST NOT reorder endpoints within either group or modify the caller's endpoint slice. When no endpoint carries the selected class, the router MUST keep the complete declaration order.

An open breaker MUST remove its endpoint from candidate views without reordering the remaining endpoints. Reading the eligible view MUST NOT consume a half-open probe. A fallback MUST NOT select another endpoint after the first emitted chunk. It MUST serve remaining endpoints in policy order.

## Requirements

### Requirement: Endpoint ordering policies

The router MUST offer two endpoint-ordering policies. `Static` MUST keep the endpoints in declaration order and MUST be the policy in effect when the caller selects none. `ByLatencyClass` MUST be selected by naming one latency class, and MUST place every endpoint whose model profile carries that class before every other endpoint. Both groups MUST keep declaration order.

#### Scenario: static order
ID: `routing.static-order`
- WHEN a caller builds a router over endpoints without selecting a latency class
- THEN the candidate and eligible views return the endpoints in declaration order

#### Scenario: latency class order
ID: `routing.latency-class-order`
- WHEN a caller selects a latency class and the endpoints span several classes
- THEN every endpoint of the selected class precedes every other endpoint, and both groups keep declaration order

### Requirement: Class selection invariants

Selecting a class MUST NOT remove the other endpoints: they remain fallback candidates. It MUST NOT reorder endpoints inside either group, and it MUST NOT modify the caller's endpoint slice. When no endpoint carries the selected class, the router MUST keep the complete declaration order.

#### Scenario: latency class with no match
ID: `routing.latency-class-no-match`
- WHEN a caller selects a latency class that no endpoint carries
- THEN the router keeps the complete declaration order

### Requirement: Ordering under failures

Breaker eligibility MUST keep the policy order: an endpoint whose breaker is open is omitted from the candidate views without changing the order of the rest. Reading the eligible view MUST NOT consume a half-open probe. A fallback MUST NOT select another endpoint after the first emitted chunk, and MUST serve the remaining endpoints in policy order.

#### Scenario: latency class with breaker order
ID: `routing.latency-class-breaker-order`
- WHEN an endpoint of the selected class has an open breaker
- THEN the candidate and eligible views omit it without changing the order of the rest, and the eligible view leaves a half-open probe unconsumed

#### Scenario: latency class fallback
ID: `routing.latency-class-fallback`
- WHEN the endpoints of the selected class return a rate-limited error before any chunk is emitted
- THEN the fallback serves an endpoint of another class, in the policy order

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
