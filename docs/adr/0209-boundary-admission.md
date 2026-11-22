# ADR-0209: Boundary admission and identity

Date: 2026-11-22
Status: Accepted (repair-boundary-admission)

## Context

Request tools can complete the taint trifecta after `Build`. AG-UI uses one configured principal for every run, while the host owns request authentication and authorization. Checkpoint errors can expose resume tokens, and PostgreSQL cursor ordinals are client-supplied positions.

## Decision

- **Shared admission.** Build and per-request admission use one trifecta rule. The effective base-plus-request tool set is checked after frontend options apply. The provider-tool rule, `types.ErrTaintTrifecta` fields and build metric stay unchanged; request admission emits no metric.
- **Server-wide identity.** `WithPrincipal` sets a server-wide principal. The host authenticates and authorizes every SSE and WebSocket request for that principal and the requested thread or run. This change adds no authenticator port. Multi-principal hosts need separately scoped server instances or another explicitly designed identity boundary.
- **Token-free errors.** Memory and PostgreSQL checkpoint paths return fixed contextual messages and preserve `ErrTokenMismatch`, `ErrTokenConsumed` and `ErrTokenExpired` as applicable. No token or token-derived substring appears anywhere in the error chain, including the PostgreSQL load database-error path.
- **Cursor compatibility.** PostgreSQL snapshot IDs, cursor encoding, frozen membership and live metadata resolution stay unchanged. The ordinal is an untrusted page position, not proof of membership or ordering.

## Consequences

- A request tool can cause conversation construction to fail when the combined tool set violates the trifecta rule.
- The host must enforce the configured principal's boundary for each request; middleware does not change that principal.
- Checkpoint callers retain sentinel matching without exposing token material in errors.
- Existing PostgreSQL cursors and snapshot semantics remain valid; an ordinal does not authenticate its position.

## References

- `core/native_resolve.go` - `trifectaLegs`, the one trifecta computation and the `gohan.build.trifecta` metric.
- `core/native_conversation.go` - combined base-plus-request admission in `NewNativeConversationWithTools`.
- `adapter/agui/server.go`, `adapter/agui/frontend.go` - server-wide principal, host boundary documentation, frontend tool options.
- `core/stores/checkpoint_memory.go`, `adapter/postgres/checkpoint.go` - token-free checkpoint error messages.
- `adapter/postgres/session.go` - snapshot cursor encoding, owner/filter/expiry checks and the ordinal lower bound.
- `openspec/specs/taint/spec.md` - per-request tool admission requirement.
- `openspec/specs/agui/spec.md` - host authentication for a server principal.
- `openspec/specs/suspension/spec.md` - checkpoint errors omit resume tokens.
