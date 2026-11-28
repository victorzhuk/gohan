## ADDED Requirements

### Requirement: A failed lease probe refuses

The optional `SessionLease(ctx, sessionID) (bool, error)` probe SHALL report lease inspection errors. A failed probe SHALL block progress and SHALL NOT fall back to the bool-only probe. Memory and PostgreSQL runs SHALL implement it. PostgreSQL SHALL return `(false, nil)` only for no matching row and SHALL propagate database and cancellation errors. Existing bool-only implementations remain supported.

#### Scenario: Lease status is unavailable
ID: `stores.lease-status-unavailable-refuses`
- WHEN lease inspection returns an error after cancellation signals the run
- THEN cancellation returns the inspection error without signaling again or reporting lease release
- AND takeover also returns an inspection error from its lease wait without undoing earlier effects
