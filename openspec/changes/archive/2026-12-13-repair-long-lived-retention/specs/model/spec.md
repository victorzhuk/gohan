## MODIFIED Requirements

### Requirement: Per-attempt local model bulkhead

Each preset value MUST own one MaxInFlight registry shared by builds from it and its copies, keyed by profile and provider credential ID; missing IDs use the anonymous profile key; an independently constructed value owns its own. Zero disables the cap; conflicting caps are invalid; `WithoutLimits` installs no admission. Each attempt acquires on iterator consumption and holds its slot until termination, consumer stop or completed cancellation. A cancelled waiter MUST NOT invoke the provider.

#### Scenario: active stream holds the slot
ID: `model.bulkhead-stream-lifetime`
- **WHEN** a capped provider stream has yielded one chunk but remains open and another attempt uses the same key
- **THEN** the second attempt does not enter the provider until the first stream terminates or its consumer stops

#### Scenario: fallback uses the selected endpoint cap
ID: `model.bulkhead-fallback-isolation`
- **WHEN** a fallback targets profile B while profile A has reached its cap
- **THEN** B acquires its own slot and is not delayed by A's bulkhead

#### Scenario: cancelled queue does not call provider
ID: `model.bulkhead-cancelled-queue`
- **WHEN** a queued attempt is cancelled before admission
- **THEN** it returns the cancellation and does not invoke the provider

#### Scenario: retries reacquire admission
ID: `model.bulkhead-retry-readmission`
- **WHEN** an attempt fails before its first chunk and is retried
- **THEN** the failed attempt releases its slot and the retry acquires a slot before entering the provider

#### Scenario: hedge attempts use their own admission
ID: `model.bulkhead-hedge-admission`
- **WHEN** a hedge starts concurrent attempts against different profiles
- **THEN** each attempt acquires and retains a slot for its selected profile until its stream terminates

#### Scenario: preset installs share the bound
ID: `model.bulkhead-shared-across-presets`
- **WHEN** `Preset.Options` is applied to two builds from the same preset value and both run attempts against the same profile and credential
- **THEN** all attempts share one `MaxInFlight` bound per endpoint
- **WHEN** one build uses a copy of the preset value and another uses a separately constructed preset with equal fields
- **THEN** the copies share the original's registry and the separately constructed preset admits through its own
