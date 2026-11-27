## ADDED Requirements

### Requirement: Stream capacity admission

`Build` SHALL reject a negative `WithStreamBuffer` value. Omitted, zero and positive values SHALL retain their existing behavior.

#### Scenario: Negative stream capacity is refused
ID: `streams.negative-buffer-refused`
- WHEN a caller builds a stack with a negative `WithStreamBuffer` value
- THEN `Build` returns an error
- AND omitted, zero and positive values retain their existing behavior
