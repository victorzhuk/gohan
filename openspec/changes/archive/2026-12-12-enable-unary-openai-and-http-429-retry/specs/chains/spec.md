## ADDED Requirements

### Requirement: Opt-in retry of HTTP 429 responses

The standard retry middleware SHALL expose `retry.WithHTTP429Retry()` to retry a `ClassRateLimited` failure with HTTP status 429 on the same endpoint. The option MUST honor the configured retry count and delay and MUST stop retry after a chunk is emitted. Other failures MUST follow the default class table.

#### Scenario: configured HTTP 429 retry preserves other retry decisions
ID: `chains.http-429-retry-opt-in`
- **WHEN** a caller enables same-endpoint retry for HTTP 429
- **THEN** a qualifying failure before the first chunk may retry within policy
- **AND** default behavior, other HTTP statuses, non-rate-limited errors, and errors after a chunk follow the existing decisions
