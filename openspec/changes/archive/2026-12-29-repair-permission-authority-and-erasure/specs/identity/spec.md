## ADDED Requirements

### Requirement: Dedicated cross-subject erasure scope

Cross-subject `EraseSubject` MUST require the dedicated `types.ScopeSessionErase` scope (within the subject's tenant). Same-tenant `ScopeSessionRead` MUST NOT authorize destructive erasure of another subject's data. Owner self-erasure within the matching tenant remains permitted.

```go
const ScopeSessionErase = "session:erase"
```

#### Scenario: Cross-subject erasure rejects read scope and accepts erase scope
ID: `identity.erase-requires-dedicated-scope`
- **WHEN** a non-owner principal in the same tenant calls `EraseSubject` with only `ScopeSessionRead`
- **THEN** the call fails with `ErrSessionForbidden` and deletes nothing
- **WHEN** a non-owner principal in the same tenant calls `EraseSubject` with `ScopeSessionErase`
- **THEN** the erasure proceeds if all other preconditions hold
- **WHEN** a caller with `ScopeSessionErase` targets a different tenant
- **THEN** the request fails before any deletion
