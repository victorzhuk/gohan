# Design

## Context

The `messages` capability already defines `Audio{MIME, Data, URL, Blob}` and the rules around it: blobs live once in `OutputStore`, and a `URL` in a non-user block is fetched by the harness under the egress policy, never forwarded. Speech ports are called by services directly, outside a run's assembly path, so blob resolution and URL refusal must be restated for the speech call path rather than assumed. `OutputStore.Get(ctx, ref) ([]byte, error)` is the byte reader shape services already hold.

OpenAI transcription is a unary multipart call. The declared model `gpt-transcribe` is active, billed per minute of audio duration, and answers with a JSON transcript carrying detected languages and a duration usage block. The endpoint documents no request-metadata channel, so cost tags stay unsent under the existing provider-metadata rule. The synthesis half originally proposed here was dropped at the admission gate's resolution: every `/v1/audio/speech` model shuts down on 2027-01-06 and the only replacement is a Realtime model unsupported on that endpoint (see the proposal, *Resolved gates*).

## Contract

The following declarations belong to `core/types`.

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

type SpeechCaps struct {
	MaxAudioBytes int64
}
```

`Caps` gains `Speech SpeechCaps`. `Pricing` gains `AudioSecond float64`. `Usage` gains `AudioSeconds float64`.

## Decisions

- One port. `Transcriber.Transcribe` is unary: providers return the whole transcript. The `Speaker` port is dropped by the gate resolution; no synthesis type, middleware or scenario ships.
- Audio input reuses the `messages.Audio` block, which MUST carry exactly one source: nonempty `Data`, or a `Blob` ref alone; both together, or neither, fail `ClassPermanent` before transport. `Data` carries bytes inline up to the effective cap; a `Blob` ref resolves through a byte reader the adapter is constructed with (the `OutputStore.Get` signature), so services that keep audio in the harness store pass the store directly. A ref with no reader fails `ClassPermanent` before transport; a reader failure surfaces as `*ModelError` with `ClassTransient`, wrapping the reader error, with no request sent. `URL` is always refused `ClassPermanent` before transport and before any blob read, alone or combined with other fields: fetching on the caller's behalf would bypass the egress policy (`messages`, URLs are never forwarded on the model's behalf).
- `Language` is a hint. `gpt-transcribe` takes the `languages` array rather than the singular `language` field, so the adapter sends `languages: [Language]` when the hint is nonempty and omits the field when empty, as an empty `Prompt` is omitted. `Transcript.Language` reports the first detected language code the provider returns and stays empty when the response reports none. `Transcript.Duration` and `Usage.AudioSeconds` come from the response's duration usage block; a response without one reports zero `Duration` and zero usage, and nothing is charged. The adapter declares the transcription models it supports; a profile naming a model outside the declaration fails `ClassPermanent` before transport.
- Billing units are fixed by declaration: the adapter declares only `gpt-transcribe`, billed in audio seconds. A token-priced model is never declared, so a profile naming one is refused `ClassPermanent` by the declared-support rule; a response reporting token usage instead of duration usage fails `ClassPermanent`. The port records no token accounting and no estimate: absent provider usage charges nothing.
- Bounds live on the profile handle: `Caps` grows `Speech SpeechCaps{MaxAudioBytes int64}` and `Pricing` grows `AudioSecond float64`. Handles may grow; no port changes. A zero bound means the adapter's declared default (25 MiB, the provider's documented file limit), and a profile value may lower it, never raise it; the effective cap governs the refusal. Audio is measured in bytes. Over-cap input fails `ClassPermanent` before transport; input exactly at the effective cap passes.
- The multipart file part carries an extension-bearing filename and the block's MIME as the part content type, mapping `Audio.MIME` onto the provider's documented input formats (`flac`, `mp3`, `mp4`, `mpeg`, `mpga`, `m4a`, `ogg`, `wav`, `webm`). A MIME outside the documented set fails `ClassPermanent` before transport.
- Error classes, key resolution and fail-closed tenant behaviour are identical to the embedding and chat contracts: the provider error table applies with its specific classes taking precedence over the residual `ClassPermanent`, credentials come from `ProviderKeySource`, and under `TenantKey` a principal with no tenant or an empty tenant id fails `ClassPermanent` before any key lookup, the platform credential never consulted. `Usage.KeyID` carries the credential id and the token is never logged or exported.
- The serving version is the model identifier the provider response reports; a response without one leaves `ModelVersion` empty — the requested alias is never recorded as served — and a `Caps.StrictVersion` profile fails `ClassVersionDrift` when the reported version differs from the profile's or none is reported.
- Telemetry and cost mirror the embedding decision: `std` gains `TranscribeFunc`/`TranscribeMiddleware` with telemetry and cost steps. Spans are named `transcribe`, exactly one per wrapped call and none on a bare adapter call, with `gohan.usage.audio_seconds` (a new additive constant) and `gohan.cost`. The cost step resolves the run ledger through `chains.LimitsStateFrom(ctx)`; the run ledger grows additively so its charge path prices `AudioSeconds` at the new rate and its snapshot exposes the unit total. A call under a run context charges it exactly once per operation; a call without one charges nothing.
- Construction is opt-in: `adapter/openai` gains a transcription construction bound to its own profile, with the blob byte reader injected into the `Transcriber` — the audio input path. Building it MUST NOT require chat streaming or `Caps.Fidelity` declarations, and the chat constructor's validation stays unchanged.

## Verification

`openspec validate add-speech-ports --strict` passes. Unit tests bind every scenario ID as exact subtest names; `adapter/openai` gains recorded-response fixtures for transcription and error classes, and the shared conformance suite gains a transcribe entry point. `task spec:types` regenerates the types index; `task api:check` confirms the growth is additive.
