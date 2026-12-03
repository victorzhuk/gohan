## MODIFIED Requirements

### Requirement: Run mailbox

Every run MUST have a mailbox in `Runs`. `Signal` MUST append signals for `Running` runs and MUST append `SignalCancel` for `Resuming` runs. It MUST return `ErrRunNotActive` for other state and signal combinations, and `ErrMailboxFull` past `MaxPendingSignals`. `Drain` MUST return and remove pending signals in arrival order for the lease holder only. `Cancel` is `Signal{SignalCancel}`.

#### Scenario: cancel signal crosses pods
ID: `stores.signal-cancel-cross-pod`
- **WHEN** pod A calls `Signal(runID, SignalCancel)` while pod B holds a `Running` or `Resuming` lease
- **THEN** pod B's next `Drain` returns the cancel and the run stops at that safe point
- **AND** a steer sent to a `Resuming` run is refused with `ErrRunNotActive`

#### Scenario: mailbox full
ID: `stores.mailbox-full`
- **WHEN** eleven steers are posted before the holder drains
- **THEN** the eleventh returns `ErrMailboxFull` and the first ten are delivered in order
