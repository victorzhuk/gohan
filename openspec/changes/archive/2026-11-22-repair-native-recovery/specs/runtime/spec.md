## ADDED Requirements

### Requirement: Shadow cancellation does not wait on the primary lease

Cancellation SHALL authorize and signal the located run. It SHALL NOT wait for the primary session lease when that run is a shadow run. Cancellation of a primary run SHALL retain its existing lease-wait behavior.

#### Scenario: A local shadow run is canceled
ID: `runtime.cancel-shadow-with-primary-active`
- WHEN a caller cancels its local shadow run while the primary session lease is active
- THEN cancellation signals the shadow run and returns without waiting for the primary lease

#### Scenario: A primary run is canceled
ID: `runtime.cancel-primary-waits-for-lease`
- WHEN an authorized caller cancels a primary run and the run store exposes lease status
- THEN cancellation signals that run and waits for its lease to drop or the existing wait bound to expire
