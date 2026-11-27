## ADDED Requirements

### Requirement: Publication refusals share two sentinels

Stores SHALL use the shared compaction refusal sentinels.

#### Scenario: Match publication refusal across stores
ID: `context.compaction-refusal-sentinels`
- WHEN a publication is refused as malformed or conflicting by any store
- THEN the error chain matches `stores.ErrCompactionPayload` or `stores.ErrCompactionConflict` and a conflict never wraps `types.ErrVersionConflict`
