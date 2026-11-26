# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the identity, flow, sandbox and tools deltas. Update identity Contract rule 6 for both attach surfaces and feedback. Permit only their minimal authorization metadata reads. Correct the `Stack.Feedback` signature and note in the flow Contract that an audit record requires a configured sink.
- [x] 1.2 Record ADR-0215 and regenerate `docs/design/types.md` with `task spec:types` if its indexed signatures change.
- [x] 1.3 Register the following new IDs once with origin `repair-identity-seams` and one binding each. The paths name their test owners.
  - `identity.attach-requires-session-read` → `core`: owner and scoped reads succeed, denied callers see no payload, and replay and iterator termination remain correct.
  - `identity.feedback-requires-owner` → `core`: named owner and write-only scoped callers succeed. Missing principal or scope fails. Configured audit records the authorized session and caller tenant.
  - `flow.feedback-target-session-consistent` → `core`: empty target session normalizes, contradictory IDs and a run from another session cause no side effects.
  - `sandbox.e2b-drain-bounded` → `adapter/e2b`: each drain reads at most 64 KiB and closes its body.
  - `sandbox.docker-cgnat-private-range` → `adapter/docker`: shared IPv4 space follows both private policies.
  - `sandbox.docker-link-local-denied` → `adapter/docker`: link-local stays denied under `AllowPrivate`, including an explicit allowlist.
  - `tools.egress-host-wildcard-single-label` → `std/egress`: one-label match, case, exact port, unsupported syntax and multi-label refusal.
- [x] 1.4 Preserve the existing origin and bindings for inherited identity scenarios. Extend `flow.feedback-owner-checked` at its existing `core` binding for cross-tenant refusal. Preserve its `core/stores` defense-in-depth binding. Do not register either again.

## 2. Conversation seams

- [x] 2.1 Share the owner-reader authorization helper across `AttachStream`, `Inspect` and `Feedback`. Require a real principal even under anonymous invocation. Test missing wiring and IDs, run and owner store errors, cross-tenant denial, same-tenant denial, owner success and scoped success for each applicable operation. Confirm `Inspect` reads no checkpoint payload before admission.
- [x] 2.1a Implement `SessionOwnerReader.Owner` on PostgreSQL `SessionLog` with metadata-only lookup and Memory's owner/read/write/control admission. Do not call `Meta` or read history. Preserve errors and store-level permission checks.
- [x] 2.1b In `adapter/postgres`, exercise owner and same-tenant write-only scoped success through `Stack.Feedback`. Wire and observe all feedback sinks. For missing principal, cross-tenant and same-tenant unscoped callers, assert zero `PutFeedback` calls and no audit, event, telemetry or history read. Cover owner lookup failure.
- [x] 2.2 Project `Attach` from `AttachStream`. Preserve subscription ordering, cursor replay, one-error termination and early consumer stop.
- [x] 2.3 Normalize and validate feedback session and run targets before storage, audit, publication or telemetry. Permit only the required owner metadata and optional run row reads before admission. When audit is configured, record the authorized session and caller tenant. Preserve store checks.

## 3. Bounds and ranges

- [x] 3.1 Bound and close all three response drains in `adapter/e2b/{client,envd}.go`.
- [x] 3.2 Match whole-label wildcards in `std/egress/client.go:hostAllowed`. Reject unsupported syntax. Document `types.EgressPolicy.Allow`.
- [x] 3.3 Correct `adapter/docker/egress.go` for shared IPv4 space and independent link-local denial. Preserve IPv4 firewall ordering.

## 4. Closure

- [x] 4.1 Run targeted core, egress, E2B and Docker tests with process deadlines and worker limits. Docker enforcement requires a working container runtime.
- [x] 4.2 Run `task lint`, `task spec` and `task test` at application time. Keep this row open until all gates pass.
