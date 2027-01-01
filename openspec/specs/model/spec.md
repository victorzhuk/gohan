# Model and profiles

Capability: `model` · Spec v1.5 (ADR-0130) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `model` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.5 Model and ModelProfile

```go
type Model interface {
	Profile() ModelProfile
	Generate(ctx context.Context, req ModelRequest) iter.Seq2[ModelChunk, error]
}

type ModelRequest struct {
	System   []Block
	Tools    []ToolSpec
	Messages []Message
	Options  ModelOptions
	Metadata RequestMetadata
}

type RequestMetadata struct {
	CostTags CostTags
}

type ModelOptions struct {
	MaxTokens      int
	Temperature    *float64
	ToolChoice     ToolChoice
	ResponseSchema json.RawMessage
	Priority       int
	AffinityKey    string
	Extra          map[string]any
}

type DeltaKind int

const (
	DeltaText DeltaKind = iota
	DeltaReasoning
	DeltaToolArgs
)

type FinishReason string

const (
	FinishStop      FinishReason = "stop"
	FinishToolUse   FinishReason = "tool_use"
	FinishMaxTokens FinishReason = "max_tokens"
	FinishRefusal   FinishReason = "refusal"
	FinishError     FinishReason = "error"
)

type ToolChoice string

const (
	ToolChoiceAuto ToolChoice = "auto"
	ToolChoiceNone ToolChoice = "none"
	ToolChoiceAny  ToolChoice = "any"
)

type AffinityKeyStrategy int

const (
	AffinityNone AffinityKeyStrategy = iota
	AffinitySessionHash
	AffinityTenantHash
)

type ModelChunk struct {
	Kind    DeltaKind
	Delta   string
	ToolUse *ToolUse
	Usage   *Usage
	Finish  FinishReason
}

type Usage struct {
	InputTokens       int
	CachedInputTokens int
	OutputTokens      int
	CacheWriteTokens  int
	SandboxSeconds    float64
	AudioSeconds      float64
	ProviderToolCalls map[string]int
	KeyID             string
	ModelVersion      string
	Estimated         bool
}

type ModelProfile struct {
	Name          string
	Version       string
	Sunset        time.Time
	Successor     string
	Region        string
	Endpoint      string
	QuotaPool     string
	Caps          Caps
	ContextWindow int
	Pricing       Pricing
	MaxInFlight   int
	Affinity      AffinityKeyStrategy
	LatencyClass  LatencyClass
	Timeout       ModelTimeout
	Keys          KeyMode
}

type KeyMode int

const (
	PlatformKey KeyMode = iota
	TenantKey
	TenantOrPlatformKey
)

type ProviderCredential struct {
	ID        string
	Token     string
	ExpiresAt time.Time
}

type ProviderKeySource interface {
	ProviderKey(ctx context.Context, profile, tenant string) (ProviderCredential, error)
}

type ProviderKeyValidator interface {
	Validate(ctx context.Context, profile string, c ProviderCredential) error
}

// ProviderKeyIdentity is the optional interface a model implements when it
// can name the provider credential its attempts use without carrying the
// token.
type ProviderKeyIdentity interface {
	ProviderKeyID() string
}

var ErrNoProviderKey = errors.New("gohan: no provider key for this tenant and profile")

type TokenBudget struct {
	Limit     int
	Reserved  int
	Estimated int
	Ratio     float64
}

type TokenEstimator interface {
	Estimate(req ModelRequest, caps Caps) int
}

type TokenCounter interface {
	Count(ctx context.Context, req ModelRequest) (int, error)
}

func ContextBudget(p ModelProfile, req ModelRequest, est TokenEstimator, ratio float64) TokenBudget

var ErrNoTokenEstimator = errors.New("gohan: no token estimator configured")

type ModelTimeout struct {
	Connect    time.Duration
	FirstChunk time.Duration
	Idle       time.Duration
}

type Caps struct {
	Tools         bool
	ParallelTools bool
	Constrained   bool
	Images        bool
	Streaming     bool
	Temperature   bool
	StrictVersion bool
	Cache         CacheMode
	CacheBreakpoints int
	Compaction    CompactionMode
	ReasoningVisible bool
	Fidelity      map[BlockKind]Fidelity
	ProviderTools map[string]ProviderToolCap
	Blobs         BlobCaps
	StreamsToolArgs bool
	Embed         EmbedCaps
	Speech        SpeechCaps
}

type EmbedCaps struct {
	Dimensions []int
}

type SpeechCaps struct {
	MaxAudioBytes int64
}

type BlobCaps struct {
	MaxBytes      int64
	MaxPerRequest int
	MaxPixels     int
	Formats       []string
}

type BlobUploader interface {
	Upload(ctx context.Context, b Blob, mime string) (string, error)
}

type ProviderToolCap struct {
	Approval bool
}

type ErrorClass int

const (
	ClassRateLimited ErrorClass = iota + 1
	ClassTransient
	ClassContextOverflow
	ClassContentPolicy
	ClassDeprecated
	ClassAuth
	ClassPermanent
	ClassVersionDrift
)

type ModelError struct {
	Class      ErrorClass
	Provider   string
	Status     int
	Code       string
	RetryAfter time.Duration
	Err        error
}

func (e *ModelError) Error() string
func (e *ModelError) Unwrap() error
func (e *ModelError) Retryable() bool

type CompactionMode int

const (
	CompactionNone CompactionMode = iota
	CompactionTextCap
	CompactionOpaqueCap
)

type Pricing struct {
	Input              float64
	CachedInput        float64
	CacheWrite         float64
	Output             float64
	BatchDiscount      float64
	SocializeCacheWrites bool
	SandboxSecond      float64
	AudioSecond        float64
	ProviderCall       map[string]float64
}

type CacheMode int

const (
	CacheNone CacheMode = iota
	CacheAuto
	CacheExplicit
)

type LatencyClass int

const (
	Interactive LatencyClass = iota
	Agentic
	Batch
)
```

Text and reasoning stream as typed deltas; `ToolUse` blocks are emitted complete. `Extra` is passed verbatim to the provider (e.g. vLLM `extra_body`), so new engine features need no gohan release.

`QuotaPool` names the shared provider account (organization key) behind the endpoint. All limiting is keyed by pool, and `adapter/redis` shares the bucket across every service that uses the same pool name, sized to the real organization quota. Admission control by class: `Interactive` requests get a reserved share of the pool; `Batch` requests are admitted only while pool queue-wait is under a threshold and are deferred as it rises; `Agentic` sits between. Retry backoff is jittered by policy.

`Budget` has scopes: `run` and `tenant` (hard abort), `flow` (hard abort), `pool/day` (breaker across services, backed by the same store as the limiter). `gohan.cost.anomaly` fires when spend rate exceeds a rolling baseline by a configurable factor.

`Sunset` is the provider's announced retirement date; `Successor` names the profile that replaces it. `Build` fails (or warns with `SunsetWarnOnly()`) when `now > Sunset − NoticeWindow` (default 30 days) and validates every flow's `ModelOptions` against the successor's `Caps` so the migration is a profile edit gated by evals, not a discovery on shutdown day. The manifest lists pinned versions with their sunsets for a CI check. Providers normalize deprecation headers and errors into `ModelError{Class: ClassDeprecated}`, which routes to `Successor` when declared and otherwise surfaces; it is never rendered as a fallback message.

`Pricing` is per token; `SocializeCacheWrites` folds cache-write cost into an overhead rate on cached reads instead of charging the run that repopulated the cache; `BatchDiscount` is applied pro rata per item by token share when a batch completes.

### Embedder port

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

`Embedder` is a batch text-to-vector port, a new interface rather than a method on the frozen `Model` port. `Profile()` returns the same `ModelProfile` handle, so profiles, pricing and key modes compose unchanged. `Caps.Embed.Dimensions` lists the dimension sizes the serving model supports; an empty list means only the provider default. `EmbedRequest.Dimensions` is zero for the provider default; a nonzero value outside the list fails `ClassPermanent` before transport, and a listed size is sent on the wire. A successful batch returns exactly one `Embedding` per input text in input order; `Embedding.Dimensions` always equals `len(Embedding.Vector)`, and `Embedding.ModelVersion` records the response's served identifier, never the profile's configured alias. On the first sub-batch failure the adapter stops and returns the error with nil vectors and the usage summed over completed sub-batches, including estimates; absent provider usage is estimated with the stack's `TokenEstimator` and flagged `Estimated`, never zero.

### Transcriber port

```go
type Transcriber interface {
	Profile() ModelProfile
	Transcribe(ctx context.Context, req TranscribeRequest) (Transcript, error)
}

type TranscribeRequest struct {
	Audio    Audio
	Language string
	Prompt   string
	Metadata RequestMetadata
}

type Transcript struct {
	Text     string
	Language string
	Duration time.Duration
	Usage    SpeechUsage
}

type SpeechUsage struct {
	AudioSeconds float64
	KeyID        string
	ModelVersion string
}
```

`Transcriber` is a unary audio-to-text port, a new interface rather than a method on the frozen `Model` port. `Profile()` returns the same `ModelProfile` handle, so profiles, pricing and key modes compose unchanged. `Caps.Speech.MaxAudioBytes` bounds the audio input; zero means the adapter's declared default, and a profile value may lower it, never raise it. `TranscribeRequest.Audio` is the `messages` audio block carrying exactly one source: nonempty `Data` inline, or a `Blob` ref resolved through the adapter's configured byte reader (the `OutputStore.Get` signature); both together or neither fails `ClassPermanent` before transport, a ref with no reader fails `ClassPermanent`, a reader failure surfaces `ClassTransient` wrapping the reader error, and any `URL` is refused `ClassPermanent` before transport and before any blob read. `Language` is a hint the adapter maps onto the provider's documented field, empty means auto-detect; `Transcript.Language` reports the first detected language code and stays empty when none is reported. `Duration` and `Usage.AudioSeconds` fill from the provider's duration usage; a response without one reports zero and charges nothing. `Usage.ModelVersion` records the response's served identifier, never the profile's configured alias.

### Provider tool usage accounting

The model capability owns provider tool usage accounting: an adapter MUST count each provider-executed tool call it observes in a response under the tool's name in `Usage.ProviderToolCalls`, and the run's cost MUST include that count priced at `Pricing.ProviderCall[name]`.

### Provider tool block conversion

A provider tool block MUST NOT be treated as `Raw`: the adapter MUST convert it per `tools` *Provider-executed tools* rule 4, while payloads the provider requires back stay inside the result as `Raw` and round-trip per rule 8 below.

### Request cost tags

`ModelRequest` MUST carry a `Metadata RequestMetadata` field, and `RequestMetadata` MUST carry `CostTags CostTags` — the run's `RunInfo.CostTags` (`core/types/identity.go:42,80`). The provider request assembly MUST populate `ModelRequest.Metadata.CostTags` from the run; the prefix-cache key builder already reads the same three values (`std/assembly.go:92-94`).

### Provider request metadata

An adapter whose provider documents a request-metadata channel MUST map `Metadata.CostTags` onto that channel in the provider's documented form. An adapter whose provider has no such channel MUST leave the values unsent, MUST NOT fail the call, and MUST NOT synthesise a channel.

### Cost tag confidentiality

The values are run attributes, never model content: no adapter, telemetry sink or log record MUST emit them as content — they MUST NOT appear in span content capture or in any log record.

### Cost tag attribution

`Metadata.CostTags` is not `Extra`: `Extra` is a flow's verbatim pass-through (this spec, *Pass-through*), while `Metadata` is harness-assembled run attribution. `adapter/openai` and `adapter/anthropic` are the implementations of this field; each names the concrete Send function that performs the mapping when it is authored.

### Adapter metadata conformance

These obligations bind the adapter call path; the shared conformance suite that exercises them is owned by `m1-provider-conformance-contract` and run by `m1-openai-provider` and `m1-anthropic-provider`.

### Provider adapter contract

Every `Model` implementation (`adapter/openai`, `adapter/anthropic`, gateways, `gohantest.ScriptedModel`) SHALL:

1. **Errors.** Return failures as `*ModelError`, except caller cancellation. The OpenAI and Anthropic adapters surface caller cancellation as `context.Cause`, never as a classified `*ModelError`. Mapping: HTTP 429 and provider quota codes → `ClassRateLimited` with `RetryAfter` parsed from `Retry-After` / `x-ratelimit-reset-*` when present; 5xx, connection errors, `Connect`/`FirstChunk` timeouts → `ClassTransient`; context-length errors → `ClassContextOverflow`; safety refusals at the request level → `ClassContentPolicy`; model-retired/not-found → `ClassDeprecated`; 401/403 → `ClassAuth`; 400 and everything else → `ClassPermanent`; a `Usage.ModelVersion` that differs from `Profile.Version` on a profile with `Caps.StrictVersion` → `ClassVersionDrift`. `RetryAfter` rides on the error for the transport to expose. The default chain fails over for `ClassRateLimited`. The explicitly configured HTTP 429 retry policy may instead wait before retrying (`chains`).
2. **Fidelity.** Declare `Caps.Fidelity` for every `BlockKind` the adapter may receive; `KindText`, `KindToolUse`, `KindToolResult` default to `Preserved`, all other kinds must be declared explicitly. `Build` fails when a flow can produce a kind the profile leaves undeclared. `Degraded` conversions are deterministic and documented per adapter.
3. **Cache.** `CacheNone`: `CacheBreak` blocks are dropped. `CacheAuto`: provider-side prefix caching, `CacheBreak` dropped, `Usage.CachedInputTokens` filled from the provider's usage. `CacheExplicit`: the first `Caps.CacheBreakpoints` `CacheBreak`s map to provider cache markers in order, later ones are dropped with `gohan.cache.breakpoints_dropped`; cache-write tokens are reported in `Usage.CacheWriteTokens`.
4. **Structured output.** `ResponseSchema` on a profile without `Caps.Constrained` is a `ClassPermanent` `ModelError` at call time; adapters never silently ignore a schema. `std/structured.ToolSchema` is the app-side fallback the strategy resolver picks at `Build`.
5. **Usage.** Fill `Usage` on the final chunk: input, cached input, cache write, output tokens, `ModelVersion` as served; zero is never reported when the provider gives no usage — the adapter sets `Usage.Estimated = true` and a tokenizer estimate.
6. **Streaming.** Emit typed deltas in provider order; `ToolUse` blocks complete; a `max_tokens` finish marks any open `ToolUse` as truncated (`structured-output`); honour `Timeout` per ADR-0104; stop promptly on ctx cancellation (iterator contract below).
7. **Pass-through.** `Extra` keys that collide with governed request fields (`model`, `messages`, `tools`, `tool_choice`, `max_tokens`, `max_completion_tokens`, `temperature`, `response_format`/`output_schema`, `stream`, `stream_options`) fail `Build` when static. When dynamic, adapters that forward `Extra` refuse the call with `ClassPermanent`. `AffinityKey` and `Priority` map to documented headers/parameters or are ignored with a `Build` warning; a provider with a documented top-level priority field refuses a nonzero `Priority` at call time with `ClassPermanent` when that field is unconfigured or collides with an adapter-owned or `Extra` key.
8. **Raw.** Provider blocks gohan does not model round-trip as `Raw{Provider, Value}` to the same provider and are `Dropped` elsewhere. Provider-executed tool blocks are not `Raw`: they are converted per `tools` *Provider-executed tools* and `Usage.ProviderToolCalls` counts them by tool name.
9. Pass `conformance.Model(t, newModel, fixtures)` (`docs/design/testing.md`).
10. **Redirects.** `adapter/openai` MUST refuse redirects; a caller-supplied `Transport` other than a policy-less `*http.Client` owns redirect refusal and MUST NOT follow a redirect that replays the credential.

**Provider keys.** Adapters obtain the credential for every call from the stack's `ProviderKeySource` (`agent.WithProviderKeys(src)`; `std/keys` ships env- and map-backed sources) with the tenant taken from `PrincipalFrom(ctx)`, never from an argument. `Keys` per profile: `PlatformKey` (default) asks with an empty tenant; `TenantKey` asks with the tenant and fails closed with `ErrNoProviderKey` when the source has none; `TenantOrPlatformKey` falls back to the platform key only when the source returns `ErrNoProviderKey`, never on a provider `ClassAuth` — a revoked or rejected tenant key surfaces as `gohan.provider_key_rejected` with the key id. Breaker, limiter, `MaxInFlight`, quota pool and hedge budget are keyed by selected profile and credential identity, sharing the profile's anonymous key when the adapter declares no identity through `ProviderKeyIdentity`, so one tenant's exhausted account isolates to that tenant. `ProviderCredential.Token` is never persisted, logged, exported to spans, audit, `Explain`, cassettes (recorded with authorization headers stripped) or error details; `ID` is an opaque handle recorded as `gohan.model.key_id` and `Usage.KeyID` for billing attribution. Sources may cache by `ExpiresAt`; `Build` calls `Validate` (optional `ProviderKeyValidator`) for platform keys and fails on rejection; tenant keys are validated by the onboarding flow with the same method.

**Token budget.** `ContextBudget` computes `Limit = ContextWindow − MaxTokens − Margin` (`Margin` = 2 % of `ContextWindow`, at least 512) and `Estimated = est.Estimate(req, caps) × ratio`. `TokenEstimator` is a port whose default is `std/tokens.Heuristic`: per block, text `bytes/4`, code and JSON `bytes/3`, text with more than a quarter non-ASCII bytes `bytes/2`, images by the provider formula in `Caps`, each tool schema once; it is deterministic for identical input. `Build` fails with `ErrNoTokenEstimator` when no estimator is configured (the `std` presets install the heuristic). `TokenCounter` is an optional interface on `Model` backed by a provider count endpoint; when present the harness uses it only for the compaction decision (`context`), never per request. Every rule in `assembly` and `context` that mentions tokens reads `ContextBudget`.

`Timeout.Idle` is measured on the provider read into the stream buffer, not on the consumer (`streams` *Slow consumers*). `Timeout` defaults from `LatencyClass` when zero: `Interactive` 5 s / 10 s / 15 s, `Agentic` 10 s / 30 s / 60 s, `Batch` 30 s / 120 s / 300 s (connect / first chunk / idle between chunks). A `Connect` or `FirstChunk` expiry is a `Transient` error (retry and fallback apply); an `Idle` expiry after the first chunk is `Permanent` for that call. **Mid-stream failure** (any error after the first chunk, including `Idle` expiry): the partial assistant message is appended to `SessionLog` with `Finish: FinishError`; deltas already streamed are not retracted; the run ends with `StopFailed`, and no `Done` is emitted for a failed run: the failure travels as the stream's terminal error tuple and, durably, as a recorded `TerminalError` payload that `Attach` treats as terminal; `Replay` treats a `FinishError` message as terminal and never re-sends it to a provider; the next user turn starts fresh from that history.

`Version` pins the exact model the profile was validated against. Providers report the served version in `Usage.ModelVersion`; a mismatch increments `gohan.model.version_drift` and, with `Caps.StrictVersion`, fails the call as `ClassVersionDrift`, which is never retried on that endpoint and fails over to the next one (`chains`); when every endpoint drifts the error surfaces. Fallback targets are validated at build for `Caps` compatibility with every flow that can reach them (tools, constrained output, images, streaming) and get their own `ContextPolicy` (projections, then compaction) before the request is sent.

**Iterator contract** (normative for every `iter.Seq2` returned by gohan or an adapter): the iterator body runs on the caller's goroutine; any helper goroutine it starts terminates before the iterator returns; a public run is the one exception, because the run protections require the run to progress while its consumer has stopped taking events - such a run is driven by one harness-owned run worker and the iterator the caller holds reads recorded events (see `streams`), while provider helpers started inside the run stay joined to their own iterators; it returns within one network read of `ctx.Done()`; when `yield` returns false it releases all resources (HTTP body, stream reader) before returning; it never yields after returning an error. `conformance.Model` verifies early break and cancellation with a goroutine-leak check. Error tuples follow the protocol in `streams`. Consumers that need pull semantics use `iter.Pull` and must call `stop`; core and `std` never do so on the request path.


## Requirements

### Requirement: Provider adapter contract

The implementation MUST carry the *Provider adapter contract* on the public adapter path. For the OpenAI and Anthropic adapters, caller cancellation MUST surface as the context error itself, never as a classified `*ModelError`: an already-cancelled context, a caller deadline and a caller-supplied cause return with `context.Cause`. Retry, failover and breaker accounting MUST NOT observe it or reset failure history, and provider timeouts remain classified failures.

#### Scenario: status maps to class
ID: `model.status-to-class`
- WHEN the conformance fixtures replay 429, 500, 401, 400, a context-length error and a retired-model error
- THEN the adapter returns `*ModelError` with `ClassRateLimited`, `ClassTransient`, `ClassAuth`, `ClassPermanent`, `ClassContextOverflow`, `ClassDeprecated` respectively

#### Scenario: retry-after parsed
ID: `model.retry-after-parsed`
- WHEN a 429 carries `Retry-After: 7`
- THEN `ModelError.RetryAfter == 7s`. The default chain fails over at once and returns the value as `Retry-After` when every endpoint is exhausted.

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

### Requirement: OpenAI streaming request wire

Every streaming OpenAI chat-completions request MUST carry `"stream": true` and `stream_options: {"include_usage": true}`. `stream_options` is governed. `types.GovernedModelOptionKeys` keeps its signature. Membership uses `types.IsGovernedModelOptionKey`. Both keys are sent on the streaming path.

#### Scenario: request asks for a stream with usage
ID: `model.openai-stream-request-fields`
- **WHEN** the adapter assembles a streaming chat-completions request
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

### Requirement: Tool-free OpenAI unary completion

The OpenAI adapter SHALL offer an explicit `Config.UnaryOnly` mode for profiles without streaming, tool or constrained-output capabilities. Unary requests MUST set `stream` to false and omit `stream_options`. The adapter MUST refuse tool specifications and tool history before transport. It MUST bound each JSON response to 8 MiB and preserve typed provider errors, cancellation, reported usage and the served model. A refusal MUST yield only a refusal terminal chunk.

#### Scenario: unary completion carries ordinary provider text and usage
ID: `model.openai-unary-completion`
- **WHEN** a caller uses the unary profile for a tool-free request
- **THEN** the adapter requests one JSON completion, emits the result and reported usage, and refuses a request with tools before transport

#### Scenario: unary refusal withholds assistant text
ID: `model.openai-unary-refusal`
- **WHEN** a unary completion reports a refusal with assistant content
- **THEN** the adapter emits a refusal terminal chunk without the content

### Requirement: Malformed OpenAI usage

The OpenAI adapter SHALL treat any usage block with a negative input, output, cached input, or cache-write token count as absent. A malformed trailing block MUST preserve the earlier valid report. Clean completions with no valid report MUST use estimated accounting.

#### Scenario: negative OpenAI usage falls back to estimated accounting
ID: `model.openai-negative-usage-estimated`
- **WHEN** a unary or streaming response reports negative token counts or a stream ends with a malformed usage block after a valid report
- **THEN** the adapter estimates usage when every report is invalid and preserves any earlier valid report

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

### Requirement: Shared provider conformance contract

The implementation MUST provide deterministic shared conformance inputs, and each adapter MUST run the shared suite through its public model call path against recorded responses. Build MUST reject an unsupported output fidelity combination and a static governed-field collision, and a dynamic collision MUST return a permanent model error before the request is sent. Adapters MUST NOT ignore `ResponseSchema` without `Caps.Constrained`.

#### Scenario: shared suite coverage
ID: `model.shared-suite-coverage`
- WHEN the shared suite runs against an adapter's recorded responses
- THEN it checks error class mapping, Retry-After preservation, cache breakpoint order and limit, constrained-schema refusal before sending, usage estimation, Raw provider fidelity, per-key isolation and key redaction, and a reference double that violates an assertion fails the suite

### Requirement: Provider keys

Adapters MUST obtain credentials for every call from `ProviderKeySource` according to the profile's `Keys` mode. `PlatformKey` MUST use an empty tenant. `TenantKey` MUST use the tenant from `PrincipalFrom(ctx)` and fail closed on `ErrNoProviderKey`. `TenantOrPlatformKey` MUST use that tenant and fall back to the platform key only on `ErrNoProviderKey`, never on `ClassAuth`. Exception: a foreign-model wrapper serving a caller-credentialed model MUST NOT consult `ProviderKeySource`.

#### Scenario: tenant key selected
ID: `model.tenant-key-selected`
- WHEN a profile has `Keys: TenantKey` and the principal's tenant is `t1`
- THEN the adapter calls `ProviderKey(ctx, profile, "t1")` and sends that token, and `Usage.KeyID` is the credential's id

#### Scenario: missing tenant key fails closed
ID: `model.tenant-key-missing-fails-closed`
- WHEN `TenantKey` and the source returns `ErrNoProviderKey`
- THEN the call fails `Permanent` with `gohan.provider_key_missing`, no request reaches the provider and no platform key is used

#### Scenario: no fallback on auth error
ID: `model.no-fallback-on-auth-error`
- WHEN `TenantOrPlatformKey` and the tenant key is rejected with `ClassAuth`
- THEN the call fails with `gohan.provider_key_rejected` naming the key id and the platform key is not tried

#### Scenario: isolation per key
ID: `model.isolation-per-key`
- WHEN tenant `t1`'s key is rate-limited into an open breaker
- THEN calls for tenant `t2` on the same profile are unaffected

#### Scenario: key never in telemetry
ID: `model.key-never-in-telemetry`
- WHEN a call with a tenant key is traced, audited, recorded to a cassette and fails with a provider error
- THEN none of the outputs contains the token; the span carries `gohan.model.key_id` only

#### Scenario: key validated at build
ID: `model.key-validated-at-build`
- WHEN a platform key is invalid and the adapter implements `ProviderKeyValidator`
- THEN `Build` fails naming the profile

### Requirement: Fixed-credential foreign models

A wrapper that adopts a foreign model already constructed and credentialed by its caller MUST NOT consult `ProviderKeySource`. It MUST accept only `PlatformKey`, MUST serve calls without a key lookup, MUST report an empty `Usage.KeyID`, and MUST reject a tenant-key mode at construction.

#### Scenario: foreign model serves without key lookup
ID: `model.foreign-model-no-key-lookup`
- WHEN a foreign model wrapper is constructed with `PlatformKey` and no `ProviderKeySource` is configured
- THEN construction succeeds, a call serves without any key lookup and `Usage.KeyID` is empty

#### Scenario: foreign model rejects tenant key modes
ID: `model.foreign-model-tenant-mode-rejected`
- WHEN a foreign model wrapper is constructed with `TenantKey` or `TenantOrPlatformKey`
- THEN it returns a nil model and an error before any model call or key lookup

### Requirement: Token budget

`ContextBudget` MUST compute `Limit = ContextWindow - MaxTokens - Margin`, with `Margin` equal to 2% of `ContextWindow` and at least 512. It MUST compute `Estimated = est.Estimate(req, caps) × ratio`.

#### Scenario: budget reserves output
ID: `model.budget-reserves-output`
- WHEN `ContextWindow` is 200 000 and `MaxTokens` is 8 000
- THEN `TokenBudget.Limit` is 188 000 and a request estimated at 190 000 tokens is over budget

#### Scenario: heuristic deterministic
ID: `model.heuristic-deterministic`
- WHEN `std/tokens.Heuristic` estimates the same request twice on different pods
- THEN the estimates are identical

#### Scenario: token counter optional
ID: `model.token-counter-optional`
- WHEN a `Model` implements `TokenCounter`
- THEN it is called once at the compaction decision and never on the ordinary request path

### Requirement: Timeouts and mid-stream failure

`Connect` or `FirstChunk` expiry MUST produce a `Transient` error. An `Idle` expiry after the first chunk MUST be `Permanent` for that call. On mid-stream failure, the partial assistant message MUST be appended to `SessionLog` with `Finish: FinishError`, and the run MUST end with `StopFailed`.

#### Scenario: first-chunk timeout is transient
ID: `model.first-chunk-timeout-transient`
- WHEN a provider sends nothing for longer than `Timeout.FirstChunk`
- THEN the call is classified `Transient`, retried per policy and failed over if exhausted

#### Scenario: idle timeout after first chunk
ID: `model.idle-timeout-permanent`
- WHEN a stream stalls longer than `Timeout.Idle` after its first chunk
- THEN no retry or fallback occurs, the partial message is appended with `FinishError`, and the run ends `StopFailed`

#### Scenario: partial message is terminal on replay
ID: `model.partial-terminal-on-replay`
- WHEN a session whose last assistant message has `FinishError` is resumed or continued
- THEN that message is never re-sent to a provider and the next turn proceeds from the history

### Requirement: Recipe provider stream supervision

A stack-owned recipe provider attempt SHALL use the stack's stream supervision for both the primary and configured successor. Supervision SHALL retain the existing first-chunk and idle timeout classifications and bounded buffering rules.

#### Scenario: recipe primary stalls before first chunk
ID: `model.recipe-primary-supervision`
- **WHEN** a recipe primary produces no first chunk before its configured first-chunk timeout
- **THEN** the call terminates with the existing transient timeout classification

#### Scenario: recipe successor stalls after a chunk
ID: `model.recipe-successor-idle`
- **WHEN** a recipe routes to its successor and that provider stalls after its first chunk beyond the idle timeout
- **THEN** the stream terminates with the existing post-chunk permanent classification

### Requirement: Per-attempt local model bulkhead

Each attempt, including retry, fallback and hedge, MUST acquire on iterator consumption. It MUST hold its slot until termination, consumer stop or completed cancellation. A cancelled waiter MUST NOT invoke the provider.

#### Scenario: active stream holds the slot
ID: `model.bulkhead-stream-lifetime`
- **WHEN** a capped provider stream has yielded one chunk but remains open and another attempt uses the same key
- **THEN** the second attempt does not enter the provider until the first stream terminates or its consumer stops

#### Scenario: fallback uses the selected endpoint cap
ID: `model.bulkhead-fallback-isolation`
- **WHEN** a fallback targets profile B while profile A has reached its cap
- **THEN** B acquires its own slot and is not delayed by A's bulkhead

#### Scenario: cancelled queue does not call provider
ID: `model.bulkhead-cancelled-queue`
- **WHEN** a queued attempt is cancelled before admission
- **THEN** it returns the cancellation and does not invoke the provider

#### Scenario: retries reacquire admission
ID: `model.bulkhead-retry-readmission`
- **WHEN** an attempt fails before its first chunk and is retried
- **THEN** the failed attempt releases its slot and the retry acquires a slot before entering the provider

#### Scenario: hedge attempts use their own admission
ID: `model.bulkhead-hedge-admission`
- **WHEN** a hedge starts concurrent attempts against different profiles
- **THEN** each attempt acquires and retains a slot for its selected profile until its stream terminates

### Requirement: Preset model bulkhead registry

Each preset value MUST own one `MaxInFlight` registry shared by builds from that value and its copies. A separately constructed preset owns its own registry. The registry keys admission by selected profile and provider credential ID. Missing IDs share the profile's anonymous key. Zero disables the cap. Conflicting caps for one key are invalid. `WithoutLimits` installs no admission.

#### Scenario: preset installs share the bound
ID: `model.bulkhead-shared-across-presets`
- **WHEN** `Preset.Options` is applied to two builds from the same preset value and both run attempts against the same profile and credential
- **THEN** all attempts share one `MaxInFlight` bound per endpoint
- **WHEN** one build uses a copy of the preset value and another uses a separately constructed preset with equal fields
- **THEN** the copies share the original's registry and the separately constructed preset admits through its own

### Requirement: Failover and version pinning

`Version` MUST pin the exact model the profile was validated against. With `Caps.StrictVersion`, a served version mismatch MUST fail the call as `ClassVersionDrift`. Fallback targets MUST be validated at build for `Caps` compatibility with every flow that can reach them.

#### Scenario: 429 fails over without retry
ID: `model.429-fails-over-without-retry`
- WHEN the primary returns `RateLimited`
- THEN no retry is attempted on it; the request goes to the next endpoint; `gohan.model.failover{class=rate_limited}` increments

#### Scenario: 5xx retries then fails over
ID: `model.5xx-retries-then-fails-over`
- WHEN the primary returns `Transient` three times (policy max 2 retries)
- THEN two retries occur with backoff before failover

#### Scenario: incompatible fallback rejected at build
ID: `model.incompatible-fallback-rejected-at-build`
- WHEN a flow requires tools and its fallback profile has `Caps.Tools=false`
- THEN `Build` fails naming flow, fallback and capability

#### Scenario: context re-fit on fallback
ID: `model.context-re-fit-on-fallback`
- WHEN the fallback profile's `ContextWindow` is smaller than the assembled request
- THEN `ContextPolicy` (projections, then compaction) runs against the fallback profile before the request is sent

#### Scenario: breaker opens
ID: `model.breaker-opens`
- WHEN an endpoint fails `Transient` above the breaker threshold
- THEN subsequent requests skip it until the half-open probe succeeds, and the router sees it as unavailable

#### Scenario: version drift
ID: `model.version-drift`
- WHEN a provider reports `ModelVersion` different from `Profile.Version`
- THEN `gohan.model.version_drift` increments; with `StrictVersion` the call fails `ClassVersionDrift`, is not retried on that endpoint, and falls over; with no other endpoint left it surfaces

### Requirement: Opaque reasoning signature channel and native compaction wire compatibility

Streamed model chunks MUST carry opaque reasoning signatures distinctly from human-readable `DeltaReasoning` text so multi-turn signatures round-trip without leaking bytes into reasoning display streams. Native compaction adapters MUST match their target provider's documented wire schema and replay format or refuse incompatible endpoints explicitly before transport.

#### Scenario: Opaque reasoning signature stays separate from reasoning text
ID: `model.reasoning-signature-separate`
- **WHEN** Anthropic streams thinking text followed by `signature_delta`
- **THEN** the next request preserves the exact signature on its original reasoning block and no signature bytes appear in `DeltaReasoning` or displayed text

#### Scenario: Native compaction matches endpoint wire contract
ID: `model.compaction-wire-compatible`
- **WHEN** OpenAI or Anthropic native compaction sends a request and replays its output
- **THEN** the captured request and replay match the provider fixtures in ADR-0257, use the selected credentials and refuse redirects
- **WHEN** the configured endpoint cannot support that protocol
- **THEN** the adapter returns an explicit error before sending a request

### Requirement: Tool argument deltas

An adapter MUST yield a `DeltaToolArgs` chunk per tool-call argument fragment and one complete `ToolUse` block at the end. An adapter that receives arguments whole MUST yield exactly one delta before the block. A complete `ToolUse` MUST carry nonempty `Args`, using `{}` for a zero-argument call, or a `Kind` other than `DeltaToolArgs`. An empty `DeltaToolArgs` chunk is an identity-only preview and no consumer executes it.

#### Scenario: tool args delta kind
ID: `model.tool-args-delta-kind`
- WHEN a provider streams tool-call argument fragments
- THEN the adapter yields `ModelChunk{Kind: DeltaToolArgs, Delta: <fragment>, ToolUse: {ID, Name}}` per fragment and one complete `ToolUse` block at the end; an adapter that receives arguments whole yields exactly one delta before the block

### Requirement: Tool argument byte cap

An adapter that accumulates a call's fragments MUST stop with `ModelError{Class: ClassPermanent}` and emit no `ToolUse` when the fragments exceed `types.MaxToolArgsBytes`. The check runs before buffering, including on the forced-structured path.

#### Scenario: streamed arguments above the byte cap refuse the stream
ID: `model.tool-args-stream-cap`
- WHEN a provider streams argument fragments for one call above `types.MaxToolArgsBytes`
- THEN the adapter yields one permanent `ModelError` and no executable call, finish or usage chunk

### Requirement: Iterator contract

The iterator MUST release resources before returning when `yield` returns false. It MUST return within one network read of `ctx.Done()`. It MUST NOT yield after returning an error.

#### Scenario: early break releases
ID: `model.early-break-releases`
- WHEN a consumer breaks after the first chunk of `Model.Generate`
- THEN the HTTP body is closed and no goroutine remains (leak check passes)

#### Scenario: cancel returns promptly
ID: `model.cancel-returns-promptly`
- WHEN ctx is cancelled while the provider is silent
- THEN the iterator returns `context.Canceled` within the read deadline

### Requirement: Anthropic adapter wire mapping

The Anthropic adapter SHALL map the provider-neutral `ModelRequest` and `ModelChunk` constructs onto the Anthropic Messages API and back: `CacheBreak` blocks become ordered `cache_control` markers capped by `Caps.CacheBreakpoints`, an Anthropic `stop_reason` becomes a `FinishReason`, a `ResponseSchema` is honoured through a forced tool call only when the profile declares `Caps.Constrained`, and an opaque `Reasoning` signature round-trips to the same endpoint.

#### Scenario: cache control markers mapped in order
ID: `model.anthropic-cache-markers-order`

- WHEN a request carries three `CacheBreak` blocks and the selected profile has `CacheExplicit` with `CacheBreakpoints` 2
- THEN the adapter sends two `cache_control` markers in block order and drops the third

#### Scenario: stop reason mapped to finish reason
ID: `model.anthropic-stop-reason-mapped`

- WHEN the provider stream ends with `end_turn`, `tool_use` or `max_tokens`
- THEN the final chunk carries `FinishStop`, `FinishToolUse` or `FinishMaxTokens` respectively

#### Scenario: response schema honoured through forced tool
ID: `model.anthropic-forced-tool-schema`

- WHEN a `ResponseSchema` reaches a profile that declares `Caps.Constrained`
- THEN the adapter sends one forced tool carrying the schema and returns the tool arguments as the response

#### Scenario: reasoning signature round-trips
ID: `model.anthropic-reasoning-signature`

- WHEN the provider returns an opaque `Reasoning` block that carries a signature
- THEN the block is retained with its signature and re-sent unchanged to the same endpoint

### Requirement: Provider tool streams complete each call independently

Argument previews MUST carry their call identity. Indexed calls MUST NOT share argument accumulation. Anthropic MUST validate all completed argument sets at the terminal message decision before emitting any executable call or successful finish. A valid batch MUST produce one executable `ToolUse` per completed block in block-index order. Forced structured-output mapping MUST retain its existing text behavior, and unfinished arguments MUST remain non-executable.

#### Scenario: Anthropic returns multiple tool blocks
ID: `model.anthropic-complete-tool-blocks`
- WHEN an Anthropic response streams two indexed tool blocks with separate argument fragments
- THEN both complete calls retain their own ID, name and arguments and execute through the native conversation as authorized

#### Scenario: Provider arguments stream before completion
ID: `model.provider-argument-preview-identity`
- WHEN either provider streams tool argument fragments
- THEN previews carry the corresponding call identity and exactly one complete block is admitted per completed call in a valid batch

#### Scenario: Forced output and unfinished arguments
ID: `model.forced-output-and-tool-truncation`
- WHEN a response uses forced structured output or ends before tool arguments complete
- THEN forced output retains its text mapping and incomplete arguments are not executed

#### Scenario: A malformed call prevents batch emission
ID: `model.invalid-tool-args-refuse-batch`
- WHEN a stream completes one valid tool call and another with invalid arguments
- THEN no executable call or successful finish is emitted and the stream fails `ClassPermanent`

### Requirement: OpenAI stream termination is final

An OpenAI iterator MUST yield nothing after its consumer returns false or after a terminal stream error. Estimated usage MUST be emitted only on clean completion when reported usage is absent. The response body MUST be released on every exit.

#### Scenario: The consumer stops before usage arrives
ID: `model.openai-consumer-stop-final`
- WHEN a consumer breaks after a text or reasoning chunk
- THEN iteration returns without a later usage yield or panic and the response body closes

#### Scenario: A stream decode fails before usage arrives
ID: `model.openai-stream-error-final`
- WHEN a response contains a terminal decode or read failure
- THEN the iterator yields the failure once and produces no later usage chunk

### Requirement: Optional cache usage details remain optional

A reported usage record without cache details MUST remain valid for `CacheAuto`. Missing details MUST produce zero cache-token counts without a panic.

#### Scenario: Automatic cache mode receives only total usage
ID: `model.openai-cache-details-absent`
- WHEN `CacheAuto` receives nonzero usage totals without prompt-token details
- THEN usage is reported with zero cached tokens and iteration completes safely

### Requirement: Supported attachment reference is resolvable

OpenAI SHALL refuse image, audio and file blocks without a provider ID or data. Anthropic SHALL refuse image and file blocks without a provider ID or data. Each refusal SHALL return `*ModelError` with `ClassPermanent` before sending a request. Anthropic's unsupported audio refusal SHALL retain `ClassPermanent`.

#### Scenario: OpenAI refuses an unresolved attachment
ID: `model.openai-unresolved-blob-refused`
- WHEN an OpenAI request contains an image, audio or file block without a provider ID or data
- THEN assembly returns `ClassPermanent` and sends no request

#### Scenario: Anthropic refuses an unresolved attachment
ID: `model.anthropic-unresolved-blob-refused`
- WHEN an Anthropic request contains an image or file block without a provider ID or data
- THEN assembly returns `ClassPermanent` and sends no request

### Requirement: OpenAI priority wire field

OpenAI SHALL encode nonzero `Options.Priority` only in an explicitly configured top-level field. It SHALL reject an absent field, an adapter-owned field collision or an `Extra` collision with `ClassPermanent` before transport. It SHALL preserve the values of all adapter-owned fields.

#### Scenario: Priority uses its configured field
ID: `model.openai-priority-encoded`
- WHEN a request sets priority and the profile configures a noncolliding top-level field
- THEN the request body contains priority in that field and preserves the other fields

#### Scenario: Priority has no configured field
ID: `model.openai-priority-field-missing`
- WHEN a request sets priority and the profile configures no priority field
- THEN assembly returns `ClassPermanent` and sends no request

#### Scenario: Priority field collides
ID: `model.openai-priority-field-collision`
- WHEN a configured priority field names an adapter-owned field or an `Extra` key
- THEN assembly returns `ClassPermanent` and sends no request

### Requirement: Provider cache drop counts

OpenAI and Anthropic SHALL report the number of dropped `CacheBreak` blocks through `gohan.cache.breakpoints_dropped`. Each adapter SHALL preserve the ordered markers allowed by the configured explicit-cache cap.

#### Scenario: OpenAI counts excess cache breaks
ID: `model.openai-cache-break-drop-counted`
- WHEN an OpenAI request has six cache breaks and an explicit-cache cap of four
- THEN four markers are sent and the reported drop count is two

#### Scenario: Anthropic counts excess cache breaks
ID: `model.anthropic-cache-break-drop-counted`
- WHEN an Anthropic request has six cache breaks and an explicit-cache cap of four
- THEN four markers are sent and the reported drop count is two

### Requirement: Retry-After parsing preserves fallback

Providers and the webhook sink SHALL accept positive delay seconds and future HTTP dates. Invalid values SHALL include expired dates, nonpositive seconds and duration overflow. OpenAI SHALL try its reset headers when `Retry-After` is absent or invalid. The webhook SHALL use its injected clock for dates.

#### Scenario: Valid retry metadata produces a delay
ID: `model.retry-after-valid-delay`
- WHEN `Retry-After` is seven seconds or a future HTTP date
- THEN each consumer reports the corresponding positive delay
- WHEN the value is absent, malformed, expired, nonpositive or overflows a duration
- THEN it is invalid and OpenAI may use a valid reset header

### Requirement: Retry-After bounds model retry waits

A retry that honours a positive `Retry-After` MUST wait for the lesser of the provider delay and the policy's maximum backoff. It MUST NOT start another attempt if that wait reaches or exceeds the call deadline. The standard model chain honours positive provider delays and otherwise uses exponential backoff.

#### Scenario: honoured retry-after is capped
ID: `model.retry-after-capped`
- **WHEN** a provider supplies a positive `Retry-After` above or below the retry policy's maximum backoff
- **THEN** the retry waits exactly the lesser of the provider delay and the policy maximum
- **WHEN** the capped delay reaches or exceeds the call's remaining deadline
- **THEN** no retry starts and the attempt fails over or returns instead of waiting zero
- **WHEN** the policy's maximum backoff is configured nonpositive
- **THEN** the cap resolves to the documented default maximum and the wait stays bounded

### Requirement: Missing usage uses the shared estimator

OpenAI and Anthropic SHALL estimate missing usage from the original request and output. They SHALL preserve reported usage, resolved credential identity and each provider's model version. Provider-tool counts SHALL survive fallback initialization.

#### Scenario: Estimate matching token counts
ID: `model.usage-estimate-parity`
- WHEN both providers stream the same content for the same request without reported usage
- THEN their estimated input and output token counts match and `Estimated` is true
- AND each usage record retains its own credential identity and model version

### Requirement: Provider streams use complete SSE frames

SSE SHALL join data by LF, strip one optional space, accept CRLF, flush queued EOF data, cap frames at 8 MiB and stop on consumer exit. Anthropic needs a known reason then `message_stop`. OpenAI commits at `[DONE]` or clean EOF with a known reason, retaining trailing usage once. Reasonless `[DONE]` adds no reason. At EOF or OpenAI `[DONE]`, unfinished calls truncate to `FinishMaxTokens` without execution. Other premature EOF, unknown reasons and malformed frames fail before commit.

#### Scenario: Multiline frames and stream boundaries
ID: `model.sse-frame-decoding`
- WHEN a frame contains multiple data lines or ends at EOF without a final blank line
- THEN the consumer receives the complete joined data once
- WHEN a frame exceeds the aggregate limit
- THEN the frame reader returns an error

### Requirement: Retry and failover follow the chain error table

Retry and failover SHALL follow the `chains` error table. By default, a rate limit SHALL NOT retry the same endpoint; same-endpoint retry of HTTP 429 applies only when explicitly enabled via `retry.WithHTTP429Retry` (`chains`). A transient error SHALL retry only before the first chunk. Version drift SHALL allow failover without retry. Other error classes retain their existing policies.

#### Scenario: Retry and failover honor the chain contract
ID: `model.retry-and-failover-obey-error-table`
- WHEN a model returns a rate limit, transient error or version drift
- THEN retry and failover follow the `chains` error table and do not retry after the first chunk

### Requirement: Embedder port

`core/types` MUST declare `Embedder` and its types per the Contract. A successful batch MUST return exactly one `Embedding` per input text, in input order, each recording the serving model version and `Dimensions` equal to the vector length. An empty batch or a `Dimensions` outside the sizes in `Caps.Embed.Dimensions` MUST fail `ClassPermanent` before transport. Absent provider usage MUST yield `Estimated` token counts from the stack's `TokenEstimator`, never zero.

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

`core/chains` MUST declare `EmbedFunc` and `EmbedMiddleware`, and `std` MUST alias them and ship telemetry, retry and cost middleware constructors; adapters MUST NOT embed retry, breaker or bulkhead policy. A bare adapter call emits no span; a wrapped call emits exactly one `embeddings` span with `gohan.usage.input` and `gohan.cost` priced from `Pricing.Input`. The cost step resolves the run ledger through `chains.LimitsStateFrom(ctx)`; a call under a run context charges it once. `Metadata.CostTags` MUST follow the provider-metadata rule.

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

### Requirement: Transcriber port

`core/types` MUST declare the unary `Transcriber` port as declared in this spec's Contract. `Audio` is the `messages` audio block: a `Blob` ref resolves through the adapter's configured byte reader; any `URL` MUST fail `ClassPermanent` before transport and before any blob read. A profile naming a transcription model outside the adapter's declared support MUST fail `ClassPermanent` before transport. `Duration` and `Usage` MUST be filled when the provider reports them.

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

`core/chains` MUST declare `TranscribeFunc` and `TranscribeMiddleware`, and `std` MUST alias them and ship telemetry and cost middleware constructors; adapters MUST NOT embed retry, breaker or bulkhead policy. One transcription emits exactly one `transcribe` span through `types.TelemetryFrom(ctx)`, with `gohan.usage.audio_seconds` and `gohan.cost`; a bare adapter call emits no span.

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

### Requirement: HTTP 429 retry exception and media middleware ownership

The model retry requirement MUST state the explicit opt-in exception for same-endpoint HTTP 429 retries (`chains` `WithHTTP429Retry`), while keeping the default policy fail-over-only on `ClassRateLimited`. `model` MUST state that `EmbedFunc`, `EmbedMiddleware`, `TranscribeFunc`, and `TranscribeMiddleware` types are owned by `core/chains`, while `std` keeps compatibility aliases and ships the middleware constructors.

#### Scenario: Model retry and middleware ownership match chains and std
ID: `model.retry-exception-and-chains-ownership`
- **WHEN** `openspec/specs/model/spec.md` is read alongside `openspec/specs/chains/spec.md` and `core/chains`
- **THEN** the opt-in HTTP 429 retry exception matches `WithHTTP429Retry` and embedding/transcription middleware type ownership matches `core/chains`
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
