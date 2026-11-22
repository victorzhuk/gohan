# Design

## Admission

Reuse the existing trifecta computation for build and per-request admission. Check the effective base and request tool specs after frontend options apply. Preserve the build check's provider-tool rule and `types.ErrTaintTrifecta` fields. Do not alter existing metric labels.

Test refusal without a policy, admission with a policy, and admission when the frontend tool's exfiltration capability is disabled. Preserve existing provider-tool build regression coverage.

## AG-UI identity boundary

`WithPrincipal` sets a server-wide principal, not a request-specific identity. Host middleware authenticates and authorizes each request before every exposed SSE or WebSocket handler. The host permits access only when the configured principal and requested thread or run are appropriate for the authenticated caller. A multi-principal host needs separately scoped server instances or another explicitly designed identity boundary. Middleware does not change the configured principal.

Document the boundary on the public server and in adapter documentation. Do not add an authenticator port in this change.

## Checkpoint errors

Memory and PostgreSQL checkpoint paths return fixed contextual messages and preserve `ErrTokenMismatch`, `ErrTokenConsumed` and `ErrTokenExpired` as applicable. PostgreSQL `load` also formats the token on a database error and serves paths beyond `Consume`. Remove token interpolation from those paths too. Do not include the supplied token or any substring derived from it in an error in the chain. Do not log or derive a token prefix. Test sentinel and database failures with distinctive inputs and inspect each error in the chain for token material.

## Cursor compatibility

Keep the random snapshot ID, persisted cursor rows and existing encoding. `readSessionCursorPage` looks up the snapshot and checks owner, filters and expiry. The ordinal is an untrusted page position and does not authenticate membership or ordering. Preserve frozen membership and live metadata resolution. Verify old-format continuation across the change and reject missing, foreign, expired and filter-mismatched snapshots as before.

## Verification

Use one scenario owner per ID. Verify both checkpoint implementations in their own tests while binding the shared token scenario once. Run targeted core, AG-UI and PostgreSQL lanes, including the PostgreSQL full-tag store lane. Close with `task lint`, `task spec` and `task test`. Record the admission refusal in the changelog.
