## MODIFIED Requirements

### Requirement: Provider adapter contract

The implementation MUST carry the *Provider adapter contract* on the public adapter path. For the OpenAI and Anthropic adapters, caller cancellation MUST surface as the context error itself, never as a classified `*ModelError`: an already-cancelled context, a caller deadline and a caller-supplied cause return with `context.Cause`. Retry, failover and breaker accounting MUST NOT observe it or reset failure history, and provider timeouts remain classified failures.

#### Scenario: status maps to class
ID: `model.status-to-class`
- WHEN the conformance fixtures replay 429, 500, 401, 400, a context-length error and a retired-model error
- THEN the adapter returns `*ModelError` with `ClassRateLimited`, `ClassTransient`, `ClassAuth`, `ClassPermanent`, `ClassContextOverflow`, `ClassDeprecated` respectively

#### Scenario: retry-after parsed
ID: `model.retry-after-parsed`
- WHEN a 429 carries `Retry-After: 7`
- THEN `ModelError.RetryAfter == 7s`; `ClassRateLimited` is never retried on the same endpoint, so the request fails over at once and, when every endpoint is exhausted, the value is returned to the client as `Retry-After`

#### Scenario: undeclared fidelity fails build
ID: `model.undeclared-fidelity`
- WHEN a flow's tools can return `KindFile` and the profile's `Caps.Fidelity` has no entry for it
- THEN `Build` fails naming the profile and the kind

#### Scenario: explicit cache breakpoints
ID: `model.cache-explicit-breakpoints`
- WHEN a request carries three `CacheBreak`s on a profile with `CacheExplicit` and `CacheBreakpoints: 2`
- THEN two provider markers are sent in order, one break is dropped, and `Usage.CacheWriteTokens` is filled from the response

#### Scenario: schema never ignored
ID: `model.schema-never-ignored`
- WHEN a `ResponseSchema` reaches an adapter whose profile lacks `Caps.Constrained`
- THEN the call fails with `ClassPermanent` before any request is sent

#### Scenario: usage estimated when absent
ID: `model.usage-estimated`
- WHEN a provider response carries no usage block
- THEN `Usage.Estimated` is true and token counts are non-zero estimates

#### Scenario: extra cannot override governed fields
ID: `model.extra-collision`
- WHEN `Extra` contains `max_tokens`
- THEN `Build` fails for a static value and the call returns `ClassPermanent` for a dynamic one

#### Scenario: raw round-trip
ID: `model.raw-round-trip`
- WHEN a provider returns a block kind gohan does not model
- THEN it is stored as `Raw{Provider}`, re-sent unchanged to the same provider and dropped for another with `gohan.block.dropped{kind=raw}`

#### Scenario: provider tool usage
ID: `model.provider-tool-usage`
- WHEN a response contains two provider search calls
- THEN `Usage.ProviderToolCalls["web_search"]` is 2 and the run's cost includes `2 × Pricing.ProviderCall["web_search"]`

#### Scenario: cost tags forwarded as request metadata
ID: `model.cost-tags-forwarded-as-metadata`
- WHEN a run with `CostTags{Feature: "assist", Environment: "prod"}` is assembled into a `ModelRequest` and sent through an adapter whose provider documents a request-metadata channel
- THEN `ModelRequest.Metadata.CostTags` carries the run's three tags, the adapter sends them on that channel, and no log record or span content captures them

#### Scenario: provider without a metadata channel
ID: `model.provider-no-metadata-channel`
- WHEN the same request is sent through an adapter whose provider has no request-metadata channel
- THEN the call succeeds with the tags unsent, no error is raised, and no field is invented

#### Scenario: caller cancellation is not a provider failure
ID: `model.caller-cancel-not-retryable`
- **WHEN** the caller cancels while the transport is sending the request, the endpoint's breaker holds a nonzero failure count, and a fallback endpoint is configured
- **THEN** the call yields the context error, no retry or failover runs, the breaker keeps its failure count, and the attempt records neither a failure nor a success

#### Scenario: cancellation keeps the caller cause
ID: `model.caller-cancel-entry-and-cause`
- **WHEN** the context is already cancelled at entry, the caller's deadline expires, or the caller cancels with a custom cause
- **THEN** the terminal error is that context error carrying `context.Cause`, never a `*ModelError`
- **AND** a provider first-chunk timeout while the caller still waits remains the classified `ClassTransient`

## ADDED Requirements

### Requirement: OpenAI streaming request wire

Every OpenAI chat-completions request MUST carry `"stream": true` and `stream_options: {"include_usage": true}`. `stream_options` is governed. `types.GovernedModelOptionKeys` keeps its signature. Membership uses `types.IsGovernedModelOptionKey`. Both keys are sent to every OpenAI-compatible endpoint the adapter serves; an endpoint that rejects either key is not supported.

#### Scenario: request asks for a stream with usage
ID: `model.openai-stream-request-fields`
- **WHEN** the adapter assembles any chat-completions request
- **THEN** the body carries `"stream": true` and `stream_options: {"include_usage": true}` for a native OpenAI profile and for a gateway profile that declares no extra caps
- **AND** a static `Extra` naming either key fails `Build` with `types.ErrExtraGovernedKey`, and a dynamic `Extra` naming either key returns `ClassPermanent` before transport

#### Scenario: request-sensitive endpoint proves the switch
ID: `model.openai-stream-wire-witness`
- **WHEN** an HTTP endpoint returns one JSON body unless `stream` and `stream_options.include_usage` are both present, and SSE with a terminal usage block only when they are
- **THEN** the adapter consumes SSE deltas and reports the wire totals with `Estimated` false; the JSON body is never observed

#### Scenario: wire usage wins over the estimate
ID: `model.openai-stream-usage-reported`
- **WHEN** the stream's final frames carry a usage block with a nonzero input or output total
- **THEN** `Usage` reports the wire totals with `Estimated` false and the estimator is not consulted

#### Scenario: usage totals are authoritative only when reported
ID: `model.openai-stream-usage-zero`
- **WHEN** the final frames carry a usage block with every detail field, a block with only `prompt_tokens` and `completion_tokens`, a block with nonzero input and zero output, an all-zero block, or a nonzero report followed by a trailing all-zero block
- **THEN** the first three are reported as served, absent detail fields stay zero and are not estimated, the all-zero block is treated as absent so the estimator fills `Usage` with `Estimated` true, and a trailing all-zero block leaves the earlier nonzero report in place

### Requirement: OpenAI stream terminal frames

An in-stream `error` frame MUST fail the stream once with the class the adapter's code table gives its code, or its type when the code is absent; an unrecognized frame stays `ClassTransient`. A `delta.refusal` MUST stage `FinishRefusal`; a later finish reason MUST NOT override it and pending tool arguments MUST NOT execute. Usage MUST be taken from the wire when the provider reports a nonzero total.

#### Scenario: in-stream error frame keeps its class
ID: `model.openai-in-stream-error`
- **WHEN** a data frame carries an `error` object with a quota code and message, as a string or as a JSON number
- **THEN** the stream fails once with `ClassRateLimited` and the provider's message, never a reasonless `Transient`, and no success, finish or usage chunk follows

#### Scenario: in-stream error codes keep their classes
ID: `model.openai-in-stream-error-classes`
- **WHEN** an in-stream error carries a context-length code, a retired-model code, a type matching a quota code with no code, an unrecognized code and type, or an unrecognized code with a recognized type
- **THEN** the stream fails once with `ClassContextOverflow`, `ClassDeprecated`, `ClassRateLimited`, and `ClassTransient` for the last two, keeping the provider message

#### Scenario: refusal delta ends the stream
ID: `model.openai-refusal-finish`
- **WHEN** a delta carries a `refusal` string with pending tool arguments and a later finish reason — including `error` or an unrecognized reason — arrives with trailing usage
- **THEN** the terminal chunk reports `FinishRefusal`, the pending arguments are never executed, the later reason does not override the refusal, and the trailing usage is retained once

### Requirement: OpenAI token limit field

The adapter MUST select the token-limit wire field from its configuration. Empty or `max_tokens` selects `max_tokens`. `max_completion_tokens` selects that field. Construction MUST refuse any other value. Both field names are governed. `Build` fails a static `Extra` collision with `types.ErrExtraGovernedKey`. An adapter that passes `Extra` refuses a dynamic collision with `ClassPermanent` before transport.

#### Scenario: token limit field is selectable
ID: `model.openai-token-limit-field`
- **WHEN** the adapter is configured with the completion-tokens field and `MaxTokens` is set
- **THEN** the body carries `max_completion_tokens`, an empty setting or explicit `max_tokens` selects `max_tokens`, the unselected spelling is absent, and construction rejects unsupported values
- **AND** supplying either spelling in dynamic `Extra` fails before transport under either configuration

#### Scenario: token limit collisions refuse once
ID: `model.openai-token-limit-collisions`
- **WHEN** a static flow `Extra` names `max_tokens` or `max_completion_tokens` under either configuration
- **THEN** `Build` fails with `types.ErrExtraGovernedKey` naming that key
- **WHEN** a per-call `Extra` names either spelling under either configuration
- **THEN** the call returns `ClassPermanent` before transport and no request is sent
- **WHEN** `Config.PriorityField` names either spelling
- **THEN** body assembly refuses `ClassPermanent` before transport, and construction still accepts the setting

### Requirement: OpenAI cost-tag metadata collision

The cost-tag `metadata` body entry is adapter-owned and never model content (ADR-0159). An `Extra` key named `metadata` MUST refuse `ClassPermanent` before transport, whether static or dynamic. The adapter MUST NOT merge, override or forward that key. `Build` owns the governed names when static; the adapter owns `metadata` in both forms, so no collision is silently dropped or refused twice.

#### Scenario: extra cannot override cost-tag metadata
ID: `model.extra-metadata-collision`
- **WHEN** a static flow `Extra` or a per-call `Extra` carries `metadata`
- **THEN** the OpenAI call returns `ClassPermanent` without sending a request