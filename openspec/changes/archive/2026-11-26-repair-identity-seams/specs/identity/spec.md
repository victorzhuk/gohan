## ADDED Requirements

### Requirement: Attach requires session read ownership

`Attach`, `AttachStream` and `Inspect` SHALL require an actual principal, including under anonymous invocation. They SHALL admit the session owner or a same-tenant principal with `session:read`. Missing ownership metadata SHALL fail closed. Admission MAY read only the run row and session owner metadata before authorization. It SHALL precede event subscription and payload reads.

#### Scenario: Attachment admission and replay
ID: `identity.attach-requires-session-read`
- WHEN an owner or same-tenant principal with `session:read` attaches to a run
- THEN both attach surfaces preserve cursor order and terminal behavior, forward one read error and stop, and honor early consumer termination
- WHEN the principal is absent, cross-tenant or a same-tenant nonowner without the scope
- THEN attachment returns `ErrNoPrincipal` or `ErrSessionForbidden` before subscription or event reads
- WHEN required wiring or session ID is missing, or a run or owner lookup fails
- THEN attachment fails closed without reading an event payload

### Requirement: Feedback requires session write ownership

`Stack.Feedback` SHALL require a principal and admit the owner or a same-tenant principal with `session:write`. Admission MAY read only owner metadata and the supplied run row. Store ownership checks SHALL remain. Configured audit SHALL record the authorized session and caller tenant.

PostgreSQL `SessionLog.Owner` SHALL match Memory's metadata-only owner, read, write and control admission. It SHALL NOT use `Meta` or read history. Public operations SHALL enforce their required scope.

#### Scenario: Feedback admission
ID: `identity.feedback-requires-owner`
- WHEN an owner or same-tenant principal with `session:write` submits feedback
- THEN feedback is stored, and configured audit identifies the authorized session and caller tenant
- WHEN the principal is absent, cross-tenant or a same-tenant nonowner lacks `session:write`
- THEN feedback fails before storage, audit, event publication or telemetry
- WHEN required wiring or session ID is missing, or a run or owner lookup fails
- THEN feedback fails before storage, audit, event publication or telemetry

## MODIFIED Requirements

### Requirement: Session ownership and resume boundaries

The opening tenant owns the session. Attach, inspect and feedback MAY read only the run row when needed and owner metadata before authorization. Other operations retain their no-read guarantees. Same-tenant nonowners MAY inspect or attach with `session:read`, or submit feedback with `session:write`. Tools MUST NOT consume their run's pending resume token. The approver MUST be the transport principal, with no override API. Credentials MUST NOT enter checkpoints, audit records or spans.

#### Scenario: cross-tenant send forbidden
ID: `identity.session-forbidden-cross-tenant`
- WHEN a principal of tenant B calls `Send` on a session owned by tenant A
- THEN `ErrSessionForbidden` is returned and no store is read

#### Scenario: read scope allows inspect
ID: `identity.session-scope-read`
- WHEN a principal of the owner's tenant with scope `session:read` but a different subject calls `Inspect`
- THEN it succeeds; without the scope it fails with `ErrSessionForbidden`

#### Scenario: resume inside run refused
ID: `identity.resume-inside-run-refused`
- WHEN a tool running inside a run calls `flow.Resume` with the run's own pending token
- THEN `ErrResumeInsideRun` is returned and the token is not consumed

#### Scenario: approver from transport only
ID: `identity.approver-from-transport-only`
- WHEN transport code calls `Resume(ctx, token, Approve())` with principal `op-7` in `ctx`
- THEN the journal and audit record `Approver: op-7`; there is no API to pass a different approver

#### Scenario: credential not on principal
ID: `identity.credential-not-on-principal`
- WHEN a checkpoint, audit record or span is written for a run whose ctx carries a `Credential`
- THEN none of them contains the token, and `Principal` has no field that could hold it
