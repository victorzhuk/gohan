## ADDED Requirements

### Requirement: Multi-call sibling preservation and ShareFixed enforcement

When a child subflow suspends inside a multi-call batch, the driver MUST persist already-settled sibling results and bind `Checkpoint.Child` to the exact suspended call slot so resume completes cleanly. `ShareFixed` child cost caps MUST be enforced before recording child completion even when parent `MaxCost == 0`.

#### Scenario: Multi-call batch with suspended child resumes cleanly
ID: `subflows.multicall-child-suspension-resumes`
- **WHEN** one call in a two-call batch succeeds and the sibling child subflow suspends
- **THEN** resume routes the token to the suspended child slot without re-running or discarding the settled sibling

#### Scenario: ShareFixed enforced with unbounded parent
ID: `subflows.share-fixed-unbounded-parent`
- **WHEN** a parent with `MaxCost == 0` calls a child configured with `ShareFixed` and the child exceeds that cap
- **THEN** the call boundary refuses completion with a limit error rather than recording success
