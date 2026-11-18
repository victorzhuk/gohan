Risk depth: existing-service-strict.

## 1. Contracts

- [x] 1.1 Sync the interop and identity deltas, regenerate `docs/design/types.md`, and verify `openspec validate m4-httpapi --strict` and `task spec:types`. There are no new scenario IDs to register. Preserve all existing registry rows.
  Acceptance: strict validation and `task spec:types` pass. The types index has no unrelated changes.
- [x] 1.2 Freeze the document resource set, generated server boundary and authenticator signature against the frozen HTTP contract and ADR-0028.
  Acceptance: reviewed shapes match the frozen contract. No frozen port method changes.

## 2. Behavior

- [x] 2.1 Implement the OpenAPI document, generated server and divergence check. Preserve the existing tagged-module compatibility checks.
  Acceptance: `interop.http-openapi-matches-handlers` passes. A route mismatch fails the check and names the route. A matching regeneration passes.
- [x] 2.2 Implement streaming, reattachment, multitask handling, idempotency, error translation and governed webhook egress.
  Acceptance: `interop.http-send-stream-reattach`, `interop.http-multitask-header` and `interop.http-problem-json` pass as exact-ID subtests.
- [x] 2.3 Require authentication before routing and propagate the verified identity through the transport context.
  Acceptance: `identity.http-authenticator-required` passes. Authentication failure never reaches a stack method.
- [x] 2.4 Bind the existing readiness scenarios to `adapter/httpapi` subtests. Preserve their registry rows.
  Acceptance: `runtime.readyz-false-on-schema-skew` and `runtime.readyz-false-during-shutdown` pass as existing scenario bindings. The health report and status codes match the runtime contract.

## 3. Integration

- [x] 3.1 Run all assigned HTTP and identity scenarios and the existing readiness bindings. Exercise concurrent streaming and shutdown with a race check.
  Acceptance: the assigned scenarios and readiness bindings pass. The race check reports no race in the touched adapter.
- [x] 3.2 Run `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry and update compatibility guidance.
  Acceptance: all four targets pass. The changelog describes the generated HTTP API and divergence check.
  State: `task lint` (with the repository-local `bin/golangci-lint` on `PATH`), `task spec` (`failed_legs=0`, `missing_in_scope=0`), `task test` and `task api:check` pass; `golangci-lint` over `adapter/httpapi` reports 0 issues; `docs/design/compatibility.md` and `CHANGELOG.md` are updated. All seven assigned scenario IDs pass, and the adapter race leg is clean.
