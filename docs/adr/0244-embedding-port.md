# ADR-0244: Embedding port in the model capability

Status: accepted

## Decision

`core/types` gains `Embedder`, a batch text-to-vector port, specified as added requirements in the existing `model` capability rather than a new capability spec. The port reuses the model capability's machinery: `ModelProfile`, the `ModelError` class table, `ProviderKeySource` credential resolution, `Pricing.Input` cost and the provider-metadata rule. Every vector carries provenance (`ModelVersion`, `Dimensions`) so a stored embedding can be checked against the profile that produced it. Telemetry and cost live in `std` `EmbedMiddleware` steps, mirroring the model chain; `adapter/openai` implements the port over `/v1/embeddings`.

The capability freeze (ADR-0098) ended with M4, and embedding is a provider-model operation, so a separate capability spec would only restate the model contract.

A failed split batch returns the error, nil vectors and accumulated usage for completed requests. The run ledger charges that usage once. Note: a partially billed embed call is never replayed — adapters never retry, and retry middleware MUST NOT resend a call whose failure carries nonzero usage, so completed sub-batches are billed exactly once.

## Consequences

Services stop wiring provider SDKs directly for embeddings. `Model` stays frozen; the growth is a new interface plus additive handle types, so no existing adapter or store changes. Adapters that offer embeddings must implement `Embedder` under the provider contract, including ordered batch splitting and fail-closed key resolution. A service that changes embedding model or dimensions must re-embed; the provenance fields make the mismatch detectable.
