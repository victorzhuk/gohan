## ADDED Requirements

### Requirement: Recipe provider stream supervision

A stack-owned recipe provider attempt SHALL use the stack's stream supervision for both the primary and configured successor. Supervision SHALL retain the existing first-chunk and idle timeout classifications and bounded buffering rules.

#### Scenario: recipe primary stalls before first chunk
ID: `model.recipe-primary-supervision`
- **WHEN** a recipe primary produces no first chunk before its configured first-chunk timeout
- **THEN** the call terminates with the existing transient timeout classification

#### Scenario: recipe successor stalls after a chunk
ID: `model.recipe-successor-idle`
- **WHEN** a recipe routes to its successor and that provider stalls after its first chunk beyond the idle timeout
- **THEN** the stream terminates with the existing post-chunk permanent classification

### Requirement: Per-attempt local model bulkhead

The preset bulkhead SHALL enforce `MaxInFlight` per selected profile and provider credential ID. Missing IDs share the profile's anonymous key. Zero disables the cap; conflicting caps for one key are invalid. Each attempt, including retry, fallback and hedge, SHALL acquire on iterator consumption and hold its slot until termination, consumer stop or completed cancellation. A cancelled waiter SHALL NOT invoke the provider.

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
