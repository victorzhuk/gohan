# Design

## Context

`types.Model` is a streaming chat port; embeddings are a batch vector operation with no streaming, no tools and no context window. The `model` capability already owns the pieces an embedding port needs: `ModelError` and `ErrorClass`, `ProviderKeySource` and `ProviderCredential`, `Pricing`, `Usage`, `RequestMetadata.CostTags`, the timeout table and the provider adapter contract. A new capability spec would restate all of them; added requirements in `model` keep one provider contract, the smaller footprint.

The OpenAI embeddings endpoint takes a batch of strings and returns one vector per input with a single usage block; it documents no request-metadata channel, so cost tags stay unsent there under the existing provider-metadata rule. `types.TelemetryFrom(ctx)` and `types.RunInfoFrom(ctx)` give an adapter the telemetry port and run identity without new wiring; `chains.LimitsStateFrom(ctx)` gives the middleware the run ledger, the same access the model chain's limit step uses.

## Contract

The following declarations belong to `core/types`.

```go
type Embedder interface {
	Profile() ModelProfile
	Embed(ctx context.Context, req EmbedRequest) (EmbedResponse, error)
}

type EmbedRequest struct {
	Texts      []string
	Dimensions int
	Metadata   RequestMetadata
}

type EmbedResponse struct {
	Vectors []Embedding
	Usage   EmbedUsage
}

type Embedding struct {
	Vector       []float32
	ModelVersion string
	Dimensions   int
}

type EmbedUsage struct {
	InputTokens  int
	KeyID        string
	ModelVersion string
	Estimated    bool
}
```

`Caps` gains `Embed EmbedCaps` with `Dimensions []int`: the dimension sizes the serving model supports; an empty list means only the provider default.

## Decisions

- New interface, not a `Model` method. Ports frozen at v1 grow only as new interfaces, so `Embedder` carries no compatibility risk. `Profile()` returns the same `ModelProfile` handle, so profiles, pricing and key modes compose unchanged.
- Batch in, ordered vectors out, with provenance on every vector. `Embedding.ModelVersion` and `Embedding.Dimensions` record the serving version and the actual length, so a stored vector can later be checked against the profile that produced it; a re-embed under a different model or dimension count is detectable from the stored fields. `Embedding.Dimensions` always equals `len(Embedding.Vector)`. The stored version is the response's served identifier, never the profile's configured alias.
- `EmbedRequest.Dimensions` is zero for the provider default; the response records the actual length. Supported sizes are declared per model in `Caps.Embed.Dimensions`: a nonzero value outside the list — including a negative one, or any nonzero value when the list is empty — fails `ClassPermanent` before transport, and a listed size MUST be sent on the wire.
- Error classification reuses the provider error table, which stays authoritative: 429 and provider quota codes to `ClassRateLimited` with `RetryAfter` parsed, 5xx and connection failures to `ClassTransient`, context-length errors to `ClassContextOverflow`, request-level safety refusals to `ClassContentPolicy`, model-retired/not-found to `ClassDeprecated`, 401/403 to `ClassAuth`, a served model identifier differing from the profile version on a `Caps.StrictVersion` profile to `ClassVersionDrift`, and 400 and everything else to `ClassPermanent`. The table's specific classes take precedence over the residual permanent class in the table's order. An empty batch or an unsplittable oversize batch fails `ClassPermanent` before transport.
- Credentials resolve per call from the stack's `ProviderKeySource` under the profile's `Keys` mode with the same fail-closed tenant rules as *Provider keys*. Under `TenantKey`, a principal with no tenant or an empty tenant id fails `ClassPermanent` before any key lookup; the platform credential is never consulted even when the source holds one. `Usage.KeyID` carries the credential id and the token is never logged or exported.
- The per-request limits are adapter properties, not profile fields: they are provider wire limits. The adapter declares three — item count, aggregate input tokens, tokens per single input. A batch within all three is one request; above the item count or the `TokenEstimator` aggregate it splits into sequential requests preserving order; a single input above the per-input cap, or an empty input string, fails `ClassPermanent` before transport. Absent provider usage is estimated with the stack's `TokenEstimator` and flagged `Estimated`.
- Telemetry and cost live in `std` middleware, not in the adapter: `std` gains `EmbedFunc`/`EmbedMiddleware` and the telemetry and cost steps, mirroring the model chain. The span is named `embeddings`, priced from `Pricing.Input` per input token. A bare adapter call emits no span; one wrapped call emits exactly one span — one per logical call, never per sub-batch. The cost step resolves the run ledger through `chains.LimitsStateFrom(ctx)` and charges the embed usage as input tokens priced from `Pricing.Input`; the ledger's snapshot grows additively to expose accumulated input tokens. The adapter only classifies errors and reports usage, and emits nothing on its own. New telemetry attribute constants are additive in `core/types`.
- Retry ownership mirrors the model chain: adapters never retry; retry policy lives in `std` middleware. Middleware MUST NOT replay an embed call whose failure carries nonzero usage — completed sub-batches are already billed and a replay would bill them twice. A call that fails with zero usage MAY be retried, and each attempt charges only the usage it consumed.
- Construction is opt-in: `adapter/openai` gains an embedding-specific constructor bound to its own profile. Building the `Embedder` MUST NOT require chat streaming or `Caps.Fidelity` declarations, and the chat constructor's validation stays unchanged.
- Request deadlines reuse the timeout table: when `ModelTimeout.FirstChunk` is positive the adapter bounds each sub-batch request with it under the caller context, and the earlier deadline wins. An adapter deadline that expires before the response is `ClassTransient`; caller cancellation or the caller's own deadline surfaces as the context cause, never classified.

A failed split batch returns the error, nil vectors and accumulated usage for completed requests. The run ledger charges that usage once, and no retry replays it.

## Verification

`openspec validate add-embedding-port --strict` passes. Unit tests bind every scenario ID as exact subtest names; `adapter/openai` gains recorded-response fixtures for batch splitting, error classes and dimensions. `task spec:types` regenerates the types index; `task api:check` confirms the growth is additive.
