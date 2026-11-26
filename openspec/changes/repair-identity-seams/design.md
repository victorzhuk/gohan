# Design

## Conversation seams

`requirePrincipal` returns only an error and allows missing principals in anonymous mode. Owned-session operations instead require an actual `types.PrincipalFrom(ctx)` result, including when anonymous invocation is enabled.

Share an unexported authorization helper between `Stack` and `conversation`. Its inputs are `SessionOwnerReader`, principal, session ID and required scope. It checks tenant and owner subject or same-tenant scope. It propagates owner-store errors and fails closed when wiring or the session ID is missing. Do not add a stack backpointer.

`adapter/postgres.SessionLog` implements the existing `SessionOwnerReader.Owner` contract. Read only the session owner metadata, not history or `Meta`. Like `MemorySessionLog.Owner`, require a principal and allow the owner or a same-tenant principal with read, write or control scope. Propagate missing-session and database errors. Keep the operation-specific scope check in the shared admission helper and retain store checks.

`AttachStream` obtains the run's session ID through `runByIDReader.ByID` and authorizes it with `types.ScopeSessionRead` before subscribing or reading events. `Inspect` uses the same helper before reading checkpoint payloads. Only the run lookup and owner metadata read are allowed before authorization. Other operations retain their existing no-read guarantees.

`Attach` projects `AttachStream` records. Forward one error and stop. Preserve replay cursor and event order, terminal boundaries, and early iterator termination. Keep the existing cross-instance polling behavior.

`Stack.Feedback` requires a principal and checks `types.ScopeSessionWrite`. Normalize an empty `f.Target.SessionID` from the method argument before admission. Reject an empty method session ID, contradictory session IDs, and a supplied run whose `ByID` row belongs to another session. Before admission, permit only the required owner metadata and optional run row reads. Propagate lookup errors before storage, audit, events or telemetry. When audit is configured, record the authorized session and principal's tenant. Retain store ownership checks as defense in depth.

## Bounds and ranges

The three `io.Copy` drains in `adapter/e2b/{client,envd}.go` are unbounded. Limit each drain to 64 KiB and close each response body. Preserve existing status and decode behavior.

`std/egress/client.go:hostAllowed` uses `path.Match`, which lets `*` span DNS labels. Match case-insensitive literal labels and a whole-label `*` only. Reject patterns containing partial-label wildcards or `?`, `[`, `]` or backslash. Preserve optional exact port matching. Document the syntax on `types.EgressPolicy.Allow`.

Docker `privateCIDRs` includes `169.254.0.0/16` and omits `100.64.0.0/10`. Deny IPv4 link-local before private and literal allow rules, even under `AllowPrivate`. Include shared address space under the private-range decision. Test `DenyPrivate` and `AllowPrivate` separately. These rules describe IPv4 only.

## Verification

Run targeted tests for `./core/...`, `./std/egress/...`, `adapter/e2b` and `adapter/docker` with bounded processes and workers. Docker enforcement tests require a working container runtime. Run the repository acceptance gates at application time.
