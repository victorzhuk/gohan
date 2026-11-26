# ADR-0215: Session authorization and egress boundaries

Date: 2026-11-26
Status: Accepted (repair-identity-seams)

## Context

Attach, `AttachStream`, `Inspect` and `Stack.Feedback` ran only the principal-presence check, which anonymous invocation passes. Feedback trusted the feedback store's owner check after the caller named the target, so a PostgreSQL stack had no session admission on these paths. Three E2B response drains read without bound, `hostAllowed` let `*` cross DNS labels, and the Docker chain accepted IPv4 link-local under `AllowPrivate` while omitting shared address space.

## Decision

- **One admission rule.** `Attach`, `AttachStream`, `Inspect` and `Stack.Feedback` require an actual principal, anonymous invocation included. One unexported helper checks tenant and owner subject, or a same-tenant principal with `session:read` for attach and inspect and `session:write` for feedback. It fails closed when wiring or the session ID is missing and propagates owner-store errors.
- **Reads before admission.** Attach reads the run row for its session ID, then owner metadata. Inspect reads the run row and owner metadata. Feedback reads owner metadata and, for a run target, the run row. Each precedes subscription, event or checkpoint reads, and every write, audit record, event and metric.
- **Feedback targets.** An empty target session takes the method's session ID. An empty or contradictory session argument and a run of another session are refused before any effect. Audit records the authorized session and the caller's tenant, and only when a decision audit is configured. Store ownership checks stay.
- **PostgreSQL owner read.** `SessionLog.Owner` reads the owner column only and matches the memory store's admission: a principal that is the owner or holds a read, write or control scope in the owner's tenant.
- **Bounded drains.** Each E2B response drain reads at most 64 KiB and closes the body.
- **Host patterns.** An `EgressPolicy.Allow` pattern is case-insensitive DNS labels with whole-label `*` wildcards that match one label, plus an optional exact port. Partial-label wildcards and `?`, `[`, `]` and backslash match nothing.
- **Docker IPv4 ranges.** Link-local is denied ahead of the private decision and the allowlist under both policies. `100.64.0.0/10` follows the private-range decision. The rule describes IPv4 only; IPv6 firewall enforcement is unchanged.

## Consequences

- A caller without a principal cannot attach, inspect or record feedback on a stack built with anonymous invocation.
- Attaching to a run whose row or session owner cannot be read fails instead of streaming.
- A conversation or stack whose session log lacks `SessionOwnerReader` refuses these operations.
- `Allow` patterns that relied on `*` spanning labels, such as `*` or `*.example.com` for `a.b.example.com`, grant less access than before.
- `Attach` is a projection of `AttachStream`; the separate replay loop is removed.

## References

- `core/session_control.go` - `SessionOwnerReader`, the shared session admission helper.
- `core/attach.go`, `core/conversation_stream.go` - attach admission and the payload projection.
- `core/inspect.go`, `core/feedback.go` - inspect and feedback admission.
- `adapter/postgres/session.go` - metadata-only `SessionLog.Owner`.
- `adapter/e2b/client.go`, `adapter/e2b/envd.go` - bounded response drains.
- `std/egress/client.go`, `core/types/tool.go` - host pattern matching and its documented syntax.
- `adapter/docker/egress.go` - IPv4 link-local denial and shared address space.
- `openspec/specs/identity/spec.md`, `openspec/specs/flow/spec.md`, `openspec/specs/sandbox/spec.md`, `openspec/specs/tools/spec.md` - synced requirements.
