# Proposal

## Why

Services built on gohan need vector embeddings for similarity search and retrieval; the downstream svc-agent service is the first caller. gohan has no embedding port: a service must wire a provider SDK directly and lose error classes, provider keys, telemetry and cost attribution, or misuse the streaming `Model` port for a batch operation.

## What Changes

- Add `types.Embedder`, `EmbedRequest`, `EmbedResponse`, `Embedding` and `EmbedUsage` to `core/types`. A new interface, not a method on the frozen `Model` port (`docs/design/compatibility.md`).
- Classify embedding failures with the existing `ModelError` classes and resolve credentials through `ProviderKeySource` under the profile's `Keys` mode.
- Emit one span per batch with usage and cost attributes; charge the run ledger when the call carries a run context. `std` ships `EmbedFunc`/`EmbedMiddleware` so services compose telemetry, cost and retry the way they compose a model chain; retry middleware never replays a partially billed embed call, so completed sub-requests are charged exactly once.
- Implement the port in `adapter/openai` over `/v1/embeddings` with batch splitting in input order, summed usage and per-vector provenance (serving model version and dimensions).

## Capabilities

### New Capabilities

None. `docs/backlog.md` carries no embedding candidate row. The capability freeze (ADR-0098) reads "New capability specs are frozen until M0 ships; candidates go to `docs/backlog.md`"; the freeze is restated without the retired M0 milestone: no new capability specs without an approved proposal; candidates go to `docs/backlog.md`. Embedding is a provider-model operation, so under this approved proposal it lands as added requirements in the existing `model` capability rather than a new capability spec. No `docs/overview.md` capability-map or `docs/design/architecture.md` edit follows.

### Modified Capabilities

- `model`: the `Embedder` port, its provider contract, telemetry and cost rules, and the OpenAI implementation.

## Impact

`core/types` gains exported types and telemetry attribute constants; `docs/design/types.md` regenerates. `adapter/openai` gains the implementation; root, `std` middleware additions and the other adapters stay additive. No migration. `task api:check` admits the growth.
