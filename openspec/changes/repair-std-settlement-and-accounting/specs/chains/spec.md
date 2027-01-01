## MODIFIED Requirements

### Requirement: Hedge and failover metric names match telemetry allow-list

Every metric name and label required by `chains` for hedging and failover (`gohan.hedge.fired`, `gohan.hedge.won`, `gohan.model.failover`) MUST use only labels permitted by the `telemetry` allow-list (`class`, `target` carrying a bounded profile or endpoint key as its value), with cardinality bounds documented under ADR-0252.

#### Scenario: Hedge and failover metric labels pass telemetry validation
ID: `chains.metric-labels-aligned`
- **WHEN** a hedged or failed-over model call emits `gohan.hedge.fired`, `gohan.hedge.won`, or `gohan.model.failover`
- **THEN** every attached attribute key appears in the normative `telemetry` label allow-list and `std/telemetry/metrics.go`
