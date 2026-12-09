## ADDED Requirements

### Requirement: Embedder port

`core/types` MUST declare `Embedder` and its types per the design Contract. A successful batch MUST return exactly one `Embedding` per input text, in input order, each recording the serving model version and `Dimensions` equal to the vector length. An empty batch or a `Dimensions` outside the sizes in `Caps.Embed.Dimensions` MUST fail `ClassPermanent` before transport. Absent provider usage MUST yield `Estimated` token counts from the stack's `TokenEstimator`, never zero.

#### Scenario: batch order preserved
ID: `model.embed-order-preserved`
- **WHEN** a fixture returns one distinct vector per input with shuffled response indexes
- **THEN** `Vectors[i]` corresponds to `Texts[i]` for every position, proving the adapter orders by response index rather than arrival order

#### Scenario: vector provenance
ID: `model.embed-provenance`
- **WHEN** a caller stores a returned vector and later re-reads it
- **THEN** the stored `ModelVersion` and `Dimensions` identify the serving model and dimension count, and `Dimensions` equals the vector length
- **AND** when the response reports a pinned serving version different from the profile's configured alias, the stored `ModelVersion` records the response's version, never the alias

#### Scenario: empty batch refused
ID: `model.embed-empty-refused`
- **WHEN** `Texts` is empty, or `Dimensions` is negative or names a size outside `Caps.Embed.Dimensions`
- **THEN** the call fails `ClassPermanent` before any request is sent

### Requirement: Embedding provider contract

Every `Embedder` implementation MUST meet the provider adapter contract for its call path: failures return `*ModelError` with the classes from the provider error table, which stays authoritative, and `RetryAfter` parsed. Credentials MUST resolve per call from the stack's `ProviderKeySource` under the profile's `Keys` mode with the fail-closed tenant rules of *Provider keys*.

#### Scenario: status maps to class
ID: `model.embed-error-classes`
- **WHEN** the fixtures replay 429, 500, 401 and 400
- **THEN** the adapter returns `*ModelError` with `ClassRateLimited`, `ClassTransient`, `ClassAuth` and `ClassPermanent` respectively
- **AND** the table's specific classes take precedence: a context-length error returns `ClassContextOverflow`, a retired-model error returns `ClassDeprecated`, and a served version differing from the profile under `Caps.StrictVersion` returns `ClassVersionDrift`

#### Scenario: retry-after parsed
ID: `model.embed-retry-after`
- **WHEN** a 429 carries `Retry-After: 7`
- **THEN** the adapter returns `ClassRateLimited` with `ModelError.RetryAfter` of 7 seconds and sends no retry to that endpoint

#### Scenario: tenant key resolved
ID: `model.embed-tenant-key`
- **WHEN** a profile has `Keys: TenantKey` and the source returns `ErrNoProviderKey` for the tenant
- **THEN** the call fails `ClassPermanent` with no request sent and no platform key tried
- **AND** when the principal carries no tenant or an empty tenant id while the source holds a platform credential, the call fails `ClassPermanent` before any key lookup and the platform key is never read

### Requirement: Embedding usage on batch failure

On the first sub-batch failure the adapter MUST stop and return the error with nil Vectors. Usage sums completed sub-batches, including estimates, and is zero before any completes. Middleware MUST record completed usage on the failed span and charge it once to the active run. Adapters never retry; middleware MUST NOT replay an embed call whose failure carries nonzero usage.

#### Scenario: a later sub-batch fails
ID: `model.embed-partial-batch-usage`
- **WHEN** the first sub-batch reports 42 tokens and the second returns 429 with Retry-After of 7 seconds
- **THEN** the caller receives nil vectors, 42 input tokens and a rate-limit error carrying the 7-second delay
- **AND** the third sub-batch is never sent, the failed span records 42 tokens, and the ledger charges their cost once
- **AND** a retry step receiving that failure sends no further request because it carries nonzero usage
- **AND** when the first sub-batch fails instead, the call returns nil vectors and zero usage and incurs no ledger charge

### Requirement: Embedding telemetry and cost

`std` MUST ship `EmbedFunc` and `EmbedMiddleware` with telemetry and cost steps; adapters MUST NOT embed retry, breaker or bulkhead policy. A bare adapter call emits no span; a wrapped call emits exactly one `embeddings` span with `gohan.usage.input` and `gohan.cost` priced from `Pricing.Input`. The cost step resolves the run ledger through `chains.LimitsStateFrom(ctx)`; a call under a run context charges it once. `Metadata.CostTags` MUST follow the provider-metadata rule.

#### Scenario: span carries usage and cost
ID: `model.embed-span-usage`
- **WHEN** a batch of two texts completes with 42 input tokens
- **THEN** the span records `gohan.usage.input=42` and the cost priced from `Pricing.Input`, with the profile, version, endpoint and key id attributes
- **AND** a split batch emits exactly one span total, never one per sub-batch, and a bare adapter call without middleware emits no span

#### Scenario: cost charged to the run
ID: `model.embed-cost-run-ledger`
- **WHEN** an embed call reporting 42 input tokens runs inside a run context
- **THEN** the ledger is charged `Pricing.Input × 42` exactly once and the `gohan.cost` attribute matches the charge
- **AND** the ledger snapshot read from the actual run exposes the accumulated input tokens
- **AND** a call without a run context charges nothing and still emits its span

#### Scenario: provider without a metadata channel
ID: `model.embed-metadata-unsent`
- **WHEN** a call carries `CostTags` through an adapter whose provider documents no request-metadata channel
- **THEN** the call succeeds with the tags unsent, no error is raised, and no field is invented

### Requirement: OpenAI embeddings adapter

`adapter/openai` MUST implement `Embedder` over `/v1/embeddings` with the adapter's endpoint, transport, credential resolution and redirect refusal. The response model populates the per-vector and usage versions; a missing sub-batch model, a model changing across sub-batches, or a vector length differing from the request stops the call with `ClassPermanent`, nil vectors and completed usage charged once. `Dimensions` MUST be sent only when a listed size is requested.

#### Scenario: dimensions default omitted
ID: `model.embed-openai-dimensions-default`
- **WHEN** `Dimensions` is zero
- **THEN** no `dimensions` parameter is sent and each returned `Embedding` records the actual vector length

#### Scenario: dimensions listed sent
ID: `model.embed-openai-dimensions-sent`
- **WHEN** `Dimensions` names a size listed in `Caps.Embed.Dimensions`
- **THEN** the request carries `dimensions` with that value and each returned `Embedding` records that length

#### Scenario: response identity held
ID: `model.embed-openai-response-identity`
- **WHEN** a sub-batch response omits its model, a later sub-batch names a different model, or a returned vector's length differs from the requested size
- **THEN** the call stops with `ClassPermanent`, nil vectors, and the completed sub-batch usage charged once

#### Scenario: estimated usage
ID: `model.embed-usage-estimated`
- **WHEN** a split success reports usage on the first sub-batch and omits it on the second
- **THEN** the summed input tokens include the estimate for the second and `Usage.Estimated` is true
- **AND** a single response with no usage block yields a nonzero estimate with `Estimated` true, never zero
- **AND** a later sub-batch failure keeps `Estimated` true on the returned usage

#### Scenario: redirect refused and token redacted
ID: `model.embed-openai-redirect-redaction`
- **WHEN** a fixture endpoint answers with a redirect carrying the credential and an error body echoing the token
- **THEN** the adapter refuses the redirect, sends no request carrying the credential to the redirect target, and neither the returned error nor any captured output contains the token

### Requirement: OpenAI embeddings batch limits

The adapter MUST declare three per-request limits: item count, aggregate input tokens and tokens per single input. A batch within all three MUST be one request; above the item count or the estimated aggregate it MUST split into sequential requests in input order with usage summed, and a rate limit on any sub-batch MUST surface with its `RetryAfter`. A single input above the per-input cap or an empty input string fails `ClassPermanent` before transport.

#### Scenario: batch split preserves order
ID: `model.embed-openai-batch-split`
- **WHEN** a batch exceeds the declared per-request item limit
- **THEN** it is sent as sequential requests in input order, the vectors concatenate in order, and usage sums across the sub-batches
- **AND** a batch exactly at the item limit is sent as one request, and response indexes that do not form a permutation of the input positions fail `ClassPermanent`

#### Scenario: aggregate token split
ID: `model.embed-openai-token-split`
- **WHEN** the item count is within the limit but the `TokenEstimator` aggregate exceeds the declared aggregate token limit
- **THEN** the batch splits in input order so each request stays within every declared limit and usage sums across the sub-batches

#### Scenario: unsplittable input refused
ID: `model.embed-unsplittable-input`
- **WHEN** a single input exceeds the declared per-input token cap, or any input string is empty
- **THEN** the call fails `ClassPermanent` before any request is sent

### Requirement: Embedding construction

`adapter/openai` MUST build the `Embedder` through an opt-in construction bound to its own profile, independent of the chat constructor's streaming and `Caps.Fidelity` validation, which stays unchanged.

#### Scenario: embedding-only construction
ID: `model.embed-openai-construction`
- **WHEN** an `Embedder` is constructed on a profile that declares no streaming or `Caps.Fidelity` entries
- **THEN** it builds and serves `/v1/embeddings`, and the chat constructor over the same profile still fails per the unchanged chat validation
