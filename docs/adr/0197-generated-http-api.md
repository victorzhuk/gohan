# ADR-0197: Generated HTTP API

Date: 2026-11-17
Status: Proposed (m4-httpapi)

## Context

The interoperability contract specifies an OpenAPI-first HTTP server and a document-to-server divergence check. Neither artifact exists, and `task api:check` currently compares tagged module APIs only. The compatibility guidance records the missing comparison.

## Decision

`api/gohan.yaml` is the OpenAPI 3.1 source of truth for the resources in the interoperability contract. Generate the server with ogen v1.25.0 and commit the generated code. Handlers translate at the transport boundary while `Stack` retains its governing rules.

Extend `task api:check` to regenerate the server from the document in an isolated location and compare the result with committed generated code. Fail on divergence, missing artifacts or generation errors. Keep the existing tagged-module comparisons. The document version follows the root module.

Require an `Authenticator` at handler construction. Authenticate every request before routing. Transport code supplies the verified identity, and the stack checks scopes.

## Consequences

- Document and generated server changes must land together.
- The divergence check closes the gap recorded in `docs/design/compatibility.md:59,69` when implemented.
- Health probes require credentials accepted by the configured authenticator.
- No frozen port method set changes.

## References

- `openspec/specs/interop/spec.md:37-50`: HTTP constructor, resource list, identity and health contracts.
- `openspec/specs/interop/spec.md:143-165`: HTTP requirements and existing scenarios.
- `openspec/specs/identity/spec.md:90-93,144-147`: transport identity and HTTP authentication.
- `docs/adr/0028-ambient-verified-principal-set-by-transport-only-toolspec.md`: transport-owned verified principal.
- `docs/design/compatibility.md:53-59,69`: current API gate and missing document comparison.
