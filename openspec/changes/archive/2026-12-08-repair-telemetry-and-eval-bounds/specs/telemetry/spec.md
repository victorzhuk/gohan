## MODIFIED Requirements

### Requirement: Telemetry

All backends MUST produce the same span and metric tree through the governed chains.

Every span opened for a model call MUST end exactly once on every exit path, including journal reserve failure, completed-step replay and pre-call reconciliation refusal. Success, provider error, context cancellation and each context-overflow attempt are exits too: each attempt's end callback runs exactly once, and a retry opens its span only after the previous attempt's span ended.

#### Scenario: same tree on all backends
ID: `telemetry.same-tree-on-all-backends`
- WHEN a run with 2 model calls and 1 tool call executes on native, eino and adk-go
- THEN each produces 1 run span, 2 `chat` children, 1 `execute_tool` child with identical attribute keys

#### Scenario: TTFT and TPOT
ID: `telemetry.ttft-and-tpot`
- WHEN a scripted model streams 10 chunks with fixed delays
- THEN `gohan.model.ttft` and `gohan.model.tpot` record values within tolerance

#### Scenario: loop detection
ID: `telemetry.loop-detection`
- WHEN the model calls the same tool with identical args 4 times and the threshold is 3
- THEN the 4th call is denied and `gohan.loop.detected` increments

#### Scenario: chat span closes on every exit path
ID: `telemetry.chat-span-closes-on-error`
- **WHEN** a model call exits through journal reserve failure, completed-step replay or pre-call reconciliation refusal
- **THEN** each attempt opens one chat span whose end callback counts exactly once
- **AND** the run span tree keeps one chat child per attempt and no chat span stays open

#### Scenario: chat span closes on every outcome
ID: `telemetry.chat-span-closes-on-every-outcome`
- **WHEN** a model call ends in success, provider error and context cancellation, and separately retries after a context overflow before a second overflow ends the turn
- **THEN** every attempt's chat span end callback counts exactly once
- **AND** the retry's chat span opens only after the first attempt's chat span ended
- **AND** the run span tree keeps one chat child per attempt

## ADDED Requirements

### Requirement: Decorated telemetry forwards gauges

A decorator on the run's telemetry port SHALL forward gauge observations when its immediately wrapped sink implements `GaugeTelemetry`; without that support it drops them silently, matching the `Decorate` rule. An observation crosses each layer once and drops at the first layer whose wrapped sink lacks the surface. No layer treats an outer wrapper's gauge method as proof of inner support; the unsupported-gauge diagnostic stays with the layer holding the diagnostics.

#### Scenario: gauge forwarding crosses nested wrappers
ID: `telemetry.gauge-forwarding-through-nested-wrappers`
- **WHEN** the run identity decorator wraps a convention `Decorate` wrapper over a gauge-capable sink and a bulkhead reports occupancy
- **THEN** one gauge observation reaches the sink exactly once with the convention and run identity attributes applied

#### Scenario: gauge dropped without sink support
ID: `telemetry.gauge-dropped-without-support`
- **WHEN** the run identity decorator, directly or over a convention `Decorate` wrapper, wraps a sink without `GaugeTelemetry` and a bulkhead reports occupancy
- **THEN** the observation drops silently with no gauge reaching the sink and no diagnostic from the decorator

### Requirement: Run identity wins on gauge attributes

The run-identity layer MUST append `release` and `variant` after caller attributes, so its identity stamps override caller spellings under the last-admissible-value rule; other attributes pass unchanged.

#### Scenario: identity wrapper forwards the gauge
ID: `telemetry.identity-wrapper-forwards-gauge`
- **WHEN** a run decorates a gauge-capable sink with release identity and a bulkhead reports occupancy with a conflicting caller `release` attribute
- **THEN** the gauge observation reaches the sink exactly once carrying the run's release and variant attributes
- **AND** the run identity wins over the caller spelling