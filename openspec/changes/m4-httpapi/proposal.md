# Proposal

## Why

The interoperability contract specifies an authenticated HTTP API and a document-first server. Neither `api/gohan.yaml` nor `adapter/httpapi` exists. The compatibility gate cannot yet detect divergence between them.

## What Changes

- Define the HTTP resources in an OpenAPI 3.1 document and generate the server with ogen v1.25.0.
- Bind the generated server to the stack's existing operations, authentication, streaming and health contracts.
- Extend `task api:check` to fail on document and generated-server divergence.
- Bind the existing runtime readiness scenarios to HTTP adapter subtests.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `interop`: document-first generation, divergence detection, HTTP behavior and health endpoints.
- `identity`: required HTTP authentication before routing.

## Impact

The change adds `api/gohan.yaml` and `adapter/httpapi`, including committed generated code. It extends `task api:check` without replacing the existing module compatibility comparison. ADR-0197 records the document-first decision. No frozen port method changes are required. The five HTTP and identity scenarios are already registered. The two readiness scenarios already exist without deferral and need no registry change.
