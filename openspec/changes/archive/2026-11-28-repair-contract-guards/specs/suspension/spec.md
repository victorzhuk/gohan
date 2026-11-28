## ADDED Requirements

### Requirement: Direct resume needs token operations only

Direct `Resume` SHALL require conditional token operations on checkpoints and fenced resume leases on runs. It SHALL NOT require a ready checkpoint listing capability. Recovery SHALL retain ready checkpoint listing.

#### Scenario: Token-capable stores without listing can resume
ID: `suspension.resume-needs-token-operations-only`
- WHEN the checkpoints store implements `CheckpointResumer` without `ResumeReadyLister` and the runs store implements `CheckpointRuns`
- THEN `Resume` proceeds with conditional token consumption
