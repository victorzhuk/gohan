## ADDED Requirements

### Requirement: Checkpoint errors omit resume tokens

Memory and PostgreSQL checkpoint consumption errors SHALL omit the supplied resume token and every substring derived from it. Their error chains SHALL retain the applicable token sentinel.

#### Scenario: Checkpoint errors omit token material
ID: `suspension.token-absent-from-store-errors`
- WHEN checkpoint consumption fails for a mismatched, consumed or expired resume token
- THEN the error chain contains the applicable sentinel and no token material
