# ADR-0245: Speech-to-text port in the model capability

Status: accepted

## Decision

`core/types` gains one port, specified as added requirements in the existing `model` capability: `Transcriber` (unary audio-to-text). Audio input reuses the `messages.Audio` block: inline bytes, or a `Blob` ref resolved through a caller-supplied byte reader with the `OutputStore.Get` signature; a `URL` is always refused because fetching on the caller's behalf would bypass the egress policy. Bounds live on the profile handle (`Caps.Speech.MaxAudioBytes`), cost prices from the new additive `Pricing.AudioSecond` field, and errors and keys follow the provider contract unchanged. `adapter/openai` implements the port over `/v1/audio/transcriptions` with `gpt-transcribe` as the sole declared model, billed in audio seconds. Realtime bidirectional audio remains a non-goal.

The change originally proposed a `Speaker` (streaming text-to-audio) port beside the `Transcriber`. The synthesis admission gate resolved negative on 2026-12-10: every model on `/v1/audio/speech` (`tts-1`, `tts-1-hd`, `gpt-4o-mini-tts` and its snapshot) is deprecated with shutdown on 2027-01-06, and the only recommended replacement serves the Realtime API, explicitly unsupported on that endpoint. No one-shot synthesis model survives the release horizon, so the `Speaker` port, its types, middleware and scenarios are dropped; the user approved the transcriber-only scope. `whisper-1` is deprecated with shutdown on 2027-02-26 and is not declared. Evidence and sources are recorded in the change proposal, *Resolved gates*.

## Consequences

Transcription calls get the same error classes, credential resolution, telemetry and run-ledger cost as chat calls. `Model` stays frozen; `Caps`, `Pricing` and `Usage` grow additively, which `task api:check` admits as handle growth. Services that fetch audio from URLs do so under their own egress policy and pass bytes or a blob ref. Custom transcription adapters must implement both refusal paths (URL, over-cap input) before transport. A future synthesis port needs a provider whose one-shot models survive the release horizon; the dropped `Speaker` design stays in the change history, not in the spec.
