## ADDED Requirements

### Requirement: Local model admission metrics

The local model bulkhead SHALL emit `gohan.model.inflight` as a gauge and `gohan.model.queue_wait` as a histogram. The gauge SHALL reflect acquired slots until release. The histogram SHALL record successful and cancelled waits. Metric labels SHALL follow the telemetry allow-list and SHALL NOT include provider credential IDs or tokens.

#### Scenario: bulkhead occupancy and wait are observable
ID: `telemetry.bulkhead-occupancy`
- **WHEN** two admitted attempts occupy a profile with a cap of two and another attempt waits
- **THEN** the in-flight gauge reports two and the histogram records the waiting attempt when it leaves the queue

#### Scenario: cancelled wait is recorded without credential labels
ID: `telemetry.bulkhead-cancelled-wait`
- **WHEN** a queued attempt is cancelled
- **THEN** the histogram records its wait and emitted labels contain neither credential ID nor token
