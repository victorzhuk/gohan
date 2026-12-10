# Proposal

## Why

Services built on gohan need speech-to-text for voice input; the downstream svc-agent service is the first caller. gohan models audio as a message block but has no port that transcribes it, so a service wires a provider SDK directly and loses error classes, provider keys, telemetry, cost attribution and the blob discipline. Realtime bidirectional audio stays a non-goal (`docs/overview.md`); one-shot transcription is an ordinary provider call. Text-to-speech was proposed beside transcription and dropped at the admission gate's resolution (see *Resolved gates*).

## What Changes

- Add `types.Transcriber` with `TranscribeRequest`, `Transcript`, `SpeechUsage` and `SpeechCaps` to `core/types`. A new interface, not a method on the frozen `Model` port.
- Reuse the `messages` blob model for audio input: an `Audio` block carries inline `Data` or a `Blob` ref the adapter resolves through a caller-supplied byte reader; a `URL` is refused because fetching on the caller's behalf bypasses the egress policy.
- Bound input: `Caps` gains `Speech SpeechCaps{MaxAudioBytes}` (handle growth, not a port change); over-cap input fails `ClassPermanent` before transport.
- Classify failures with the existing `ModelError` classes, resolve credentials through `ProviderKeySource`, and record audio-second usage with cost priced from the new additive `Pricing.AudioSecond` field. Only models billing in audio seconds are supported; a token-priced model is refused by the declared-support rule.
- Grow `types.Usage` and the run ledger additively with `AudioSeconds`; the ledger snapshot exposes the unit total.
- `std` gains `TranscribeFunc`/`TranscribeMiddleware` with telemetry and cost steps.
- Implement the port in `adapter/openai` over `/v1/audio/transcriptions` with `gpt-transcribe` as the declared model.

## Capabilities

### New Capabilities

None. `docs/backlog.md` carries no speech candidate row. The capability freeze (ADR-0098) reads "New capability specs are frozen until M0 ships; candidates go to `docs/backlog.md`"; the freeze is restated without the retired M0 milestone: no new capability specs without an approved proposal; candidates go to `docs/backlog.md`. Speech-to-text is a provider-model operation, so under this approved proposal it lands as added requirements in the existing `model` capability rather than a new capability spec. No `docs/overview.md` capability-map or `docs/design/architecture.md` edit follows.

### Modified Capabilities

- `model`: the `Transcriber` port, its provider contract, telemetry and cost rules, and the OpenAI implementation.
- `chains`: the `TranscribeFunc`/`TranscribeMiddleware` declarations sync beside the embed pair.
- `telemetry`: the `transcribe` span name and the `gohan.usage.audio_seconds` attribute key sync into the span list and attribute table.

## Impact

`core/types` gains exported types; `Caps`, `Pricing` and `Usage` grow additively; `docs/design/types.md` regenerates. `adapter/openai` gains the implementation; root and `std` middleware additions stay additive. No migration. `task api:check` admits the growth.

## Resolved gates

- **Synthesis sunset — resolved 2026-12-10, negative.** Provider documentation fetched 2026-12-10: the `/v1/audio/speech` model enum is exactly `tts-1`, `tts-1-hd`, `gpt-4o-mini-tts` and `gpt-4o-mini-tts-2025-12-15`, all deprecated with shutdown on 2027-01-06. The recommended replacement `gpt-realtime-2.1-mini` serves only the Realtime API and is explicitly not a supported model for `/v1/audio/speech`; realtime bidirectional audio is a gohan non-goal. No one-shot synthesis model on the endpoint survives the release horizon, so the gate's prescribed resolution applies: the `Speaker` port is dropped from this change. The user approved the transcriber-only scope on 2026-12-10. Transcription is unaffected: `gpt-transcribe` is active on `/v1/audio/transcriptions`, billed at $0.0045 per minute of audio duration (`usage` type `duration`), and is the sole declared model. `whisper-1` (deprecated, shutdown 2027-02-26) is not declared. Sources: `developers.openai.com/api/docs/deprecations`, `/api/docs/guides/text-to-speech`, `/api/reference/resources/audio/subresources/speech/methods/create`, `/api/docs/models/gpt-transcribe`, `/api/reference/resources/audio/subresources/transcriptions/methods/create`.
