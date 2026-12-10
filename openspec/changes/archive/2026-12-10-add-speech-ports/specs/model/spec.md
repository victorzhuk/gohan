## ADDED Requirements

### Requirement: Transcriber port

`core/types` MUST declare the unary `Transcriber` port as declared in the change design's Contract. `Audio` is the `messages` audio block: a `Blob` ref resolves through the adapter's configured byte reader; any `URL` MUST fail `ClassPermanent` before transport and before any blob read. A profile naming a transcription model outside the adapter's declared support MUST fail `ClassPermanent` before transport. `Duration` and `Usage` MUST be filled when the provider reports them.

#### Scenario: blob ref resolved
ID: `model.transcribe-blob-resolved`
- **WHEN** a request carries an `Audio` with a `Blob` ref and no `Data`
- **THEN** the adapter reads the bytes through its configured reader and transcribes them
- **AND** a ref with no configured reader fails `ClassPermanent` before transport
- **AND** `Data` together with a `Blob` ref, or a request with neither source, fails `ClassPermanent` before transport
- **AND** a failing reader surfaces `ClassTransient` wrapping the reader error, with no request sent

#### Scenario: url refused
ID: `model.transcribe-url-refused`
- **WHEN** a request carries an `Audio` with a `URL`, alone or combined with `Data` or a `Blob` ref
- **THEN** the call fails `ClassPermanent` with no fetch attempted, no blob read and no request sent

#### Scenario: audio cap enforced
ID: `model.transcribe-audio-cap`
- **WHEN** inline bytes or bytes returned by the blob reader exceed the effective `Caps.Speech.MaxAudioBytes` (the adapter's declared default when the profile value is zero)
- **THEN** the call fails `ClassPermanent` before transport
- **AND** input exactly at the effective cap passes, measured in bytes

#### Scenario: duration and usage reported
ID: `model.transcribe-duration-usage`
- **WHEN** a provider response carries a duration usage block of 12 seconds
- **THEN** `Transcript.Duration` is 12 seconds and `Usage.AudioSeconds` is the billable amount with the credential id and serving version
- **AND** empty `Language` and empty `Prompt` are omitted from the wire, never sent as empty fields
- **AND** `Transcript.Language` carries the first detected language code when reported and stays empty otherwise, and a missing duration usage block reports zero `Duration` and charges nothing

### Requirement: Transcription provider contract

Every `Transcriber` implementation MUST use the provider error table, parse RetryAfter and resolve per-call credentials through ProviderKeySource under the profile's Keys mode and fail-closed tenant rules. Pricing.AudioSecond prices billable transcription seconds; the port bills only this unit, so a token-priced model is refused by the declared-support rule and a response reporting token usage fails `ClassPermanent`. Metadata.CostTags MUST follow the provider-metadata rule.

#### Scenario: status maps to class
ID: `model.transcribe-error-classes`
- **WHEN** the fixtures replay 429, 500, 401 and 400 on the transcription endpoint
- **THEN** the adapter returns `*ModelError` with `ClassRateLimited`, `ClassTransient`, `ClassAuth` and `ClassPermanent` respectively
- **AND** the table's specific classes take precedence over the residual `ClassPermanent`

#### Scenario: tenant key resolved
ID: `model.transcribe-tenant-key`
- **WHEN** a profile has `Keys: TenantKey` and the source returns `ErrNoProviderKey` for the tenant
- **THEN** the call fails `ClassPermanent` with no request sent and no platform key tried
- **AND** when the principal carries no tenant or an empty tenant id while the source holds a platform credential, the call fails `ClassPermanent` before any key lookup and the platform key is never read

### Requirement: Transcription serving version

The serving version MUST be the model identifier the provider response reports; a response without one MUST leave `ModelVersion` empty and MUST NOT record the requested alias. A `Caps.StrictVersion` profile MUST fail `ClassVersionDrift` when the reported version differs from the profile's or none is reported, failing over per the chains table.

#### Scenario: version evidence
ID: `model.transcribe-version-evidence`
- **WHEN** a response reports no model version
- **THEN** `ModelVersion` stays empty and the requested alias is never recorded as served
- **AND** on a `Caps.StrictVersion` profile the unverified version fails `ClassVersionDrift` and fails over per the chains table

### Requirement: Transcription telemetry and cost

`std` MUST ship `TranscribeFunc` and `TranscribeMiddleware` with telemetry and cost steps; adapters MUST NOT embed retry, breaker or bulkhead policy. One transcription emits exactly one `transcribe` span through `types.TelemetryFrom(ctx)`, with `gohan.usage.audio_seconds` and `gohan.cost`; a bare adapter call emits no span.

#### Scenario: span carries usage and cost
ID: `model.transcribe-span-usage`
- **WHEN** a 12-second transcription completes
- **THEN** the `transcribe` span records `gohan.usage.audio_seconds=12` and the cost priced from `Pricing.AudioSecond`, with the profile, version, endpoint and key id attributes
- **AND** a bare adapter call without middleware emits no span, and a call without a run context still emits its span

### Requirement: Transcription run accounting

The cost step MUST resolve the run ledger through `chains.LimitsStateFrom(ctx)`. The ledger MUST charge audio seconds through the same path as tokens — an additive `AudioSeconds` counter priced at `Pricing.AudioSecond` — and its snapshot MUST expose the unit total. A call under a run context MUST charge it exactly once per operation; a call without one charges nothing.

#### Scenario: cost charged to the run
ID: `model.transcribe-cost-run-ledger`
- **WHEN** a 12-second transcription runs inside a run context
- **THEN** the operation charges the ledger exactly once, priced from `Pricing.AudioSecond`
- **AND** the ledger snapshot read from the actual run exposes the accumulated audio seconds alongside the cost
- **AND** a call without a run context charges nothing

### Requirement: OpenAI transcription adapter

`adapter/openai` MUST implement `Transcriber` over `/v1/audio/transcriptions` with the adapter's endpoint, transport, credential resolution and redirect refusal, declaring `gpt-transcribe` as the supported model. The request sends the audio as a multipart form with model, language hint and prompt; the file part carries an extension-bearing filename and the block's MIME, and a MIME outside the provider's documented input formats fails `ClassPermanent` before transport.

#### Scenario: wire mapping
ID: `model.transcribe-openai-wire`
- **WHEN** a transcription carries a language hint and a prompt
- **THEN** the multipart fields carry them unchanged, the hint sent as the `languages` array the declared model documents, and the audio MIME maps to the documented input format
- **AND** empty `Language` and `Prompt` fields are omitted, never sent as empty values
- **AND** the endpoint sends no `CostTags` although the metadata carries them, and a redirect response is refused with no credential replaying to the redirect target

#### Scenario: wire errors classified
ID: `model.transcribe-openai-error-classes`
- **WHEN** the endpoint returns an error body with a status
- **THEN** the returned `*ModelError` class and `RetryAfter` match the provider error table, with a 429 carrying `Retry-After: 7` returning a 7-second delay
- **AND** an error body echoing the token yields an error and captured output containing no token text

### Requirement: Transcription construction

Building the `Transcriber` MUST be an opt-in construction with its own profile and the blob byte reader injected into the `Transcriber`; the chat constructor's streaming and `Caps.Fidelity` validation stays unchanged.

#### Scenario: transcription-only construction
ID: `model.transcribe-openai-construction`
- **WHEN** a `Transcriber` is constructed on a profile that declares no streaming or `Caps.Fidelity` entries
- **THEN** it builds with the blob byte reader injected and serves `/v1/audio/transcriptions`, and the chat constructor over the same profile still fails per the unchanged chat validation
