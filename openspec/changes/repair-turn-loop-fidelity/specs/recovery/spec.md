## ADDED Requirements

### Requirement: Retry-turn persistence is accounted separately

Persistence of a truncation retry turn or structured-output repair turn SHALL occur before the next model call. This retry-specific append is separate from the ordinary per-turn write counts for tool batches. `Explain` SHALL report the expected retry-specific persistence writes.

#### Scenario: Explain includes a retry append
ID: `recovery.retry-turn-write-accounting`
- WHEN `Explain` reports expected persistence writes for a flow that can retry a truncated or invalid output
- THEN its projection identifies the retry-specific append separately from ordinary batch writes
