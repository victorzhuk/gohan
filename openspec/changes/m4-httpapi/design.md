# Design

## Context

The HTTP contract is defined in `openspec/specs/interop/spec.md:37-50`. The identity contract requires transport code to establish the principal. `task api:check` currently compares tagged module APIs, not an OpenAPI document with a generated server (`docs/design/compatibility.md:53-59`). `Stack.Health` already returns the readiness report.

## Goals

- Generate an authenticated HTTP server from the prescribed resource contract.
- Preserve stack ownership of authorization, lifecycle and operation semantics.
- Detect document and generated-server divergence in the existing compatibility gate.
- Bind existing readiness scenarios to HTTP adapter subtests.

## Decisions

**8. HTTP API (`m4-httpapi`).**

- `api/gohan.yaml` is OpenAPI 3.1 and enumerates exactly the resources listed at `openspec/specs/interop/spec.md:46`.
- `adapter/httpapi` is generated with ogen v1.25.0 (`//go:generate go run github.com/ogen-go/ogen/cmd/ogen ...`), generated code committed.
- `NewHandler(stack *gohan.Stack, auth Authenticator) http.Handler` panics without an authenticator (rule 4).
- `task api:check` gains the document-versus-generated-server divergence check (ADR-0197), closing the gap at `docs/design/compatibility.md:59,69`.
- Multitask header, `Idempotency-Key`, problem+json, webhook egress and healthz/readyz follow rules 1–5.

The document version follows the root module. Handlers translate requests and responses. The stack retains ownership, scope, lease, limit and catalog rules. Authentication runs before routing, including health requests. A failed authenticator returns `401 gohan.no_principal` without calling the stack.

The divergence check regenerates the server from the document using the pinned generator in an isolated location and compares the output with committed generated code. A missing artifact or generation failure fails the check. The existing tagged-module comparisons remain in place.

No new scenario IDs are proposed. The assigned existing scenarios have these acceptance sketches:

- `interop.http-openapi-matches-handlers`: WHEN a server route is absent from the document THEN `task api:check` fails naming the route.
- `interop.http-send-stream-reattach`: WHEN a stream reconnects after event 17 using `Last-Event-ID` THEN events resume at sequence 18 without gaps or duplicates.
- `interop.http-multitask-header`: WHEN a live session receives `steer` THEN the handler steers and returns 202. Without the header it returns `409 gohan.run_active` with `Retry-After`.
- `interop.http-problem-json`: WHEN deletion encounters a held session THEN the response is 409 with the specified `application/problem+json` type.
- `identity.http-authenticator-required`: WHEN the authenticator is absent or rejects a request THEN construction panics or the request returns 401, respectively, without a stack call.

Existing, non-deferred readiness bindings:

- `runtime.readyz-false-on-schema-skew`: WHEN the Postgres schema is too old THEN the health report names `ErrSchemaTooOld` and `/readyz` returns 503.
- `runtime.readyz-false-during-shutdown`: WHEN shutdown starts THEN `/readyz` returns 503 while `/healthz` remains 200 until process exit.

## Frozen contracts

The constructor is `NewHandler(stack *gohan.Stack, auth Authenticator) http.Handler`. The authenticator follows the illustrative interop signature `func(r *http.Request) (Principal, Credential, error)`. Transport code sets identity in the request context. The stack enforces scopes. No port method set changes. The generator pin is `github.com/ogen-go/ogen v1.25.0` and must be verified against the module proxy at implementation admission.

## Risks

- Generated output may drift from the document. The compatibility gate compares a fresh generation with committed output.
- Authentication must precede all routes, including readiness endpoints. Deployment probes require credentials accepted by the configured authenticator.
- Reattachment must use persisted sequence positions, not process-local stream state.

## Migration Plan

Add the document, generated server and adapter together. Sync the interop and identity deltas at admission. Existing registered HTTP scenarios retain their ownership and deferral until passing. Bind the readiness subtests without modifying their registry rows. Update the compatibility guidance when the divergence check ships.
