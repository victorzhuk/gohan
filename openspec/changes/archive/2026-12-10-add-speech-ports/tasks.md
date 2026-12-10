## 0. Admission gate

- [x] 0.1 Resolve the synthesis gate against current provider documentation: no post-shutdown one-shot model serves `/v1/audio/speech`, so the `Speaker` port is dropped and the change ships the `Transcriber` port with `gpt-transcribe` declared (user approved 2026-12-10). Evidence and sources in the proposal, *Resolved gates*.

## 1. Transcription port

- [x] 1.1 Add `Transcriber`, `TranscribeRequest`, `Transcript` and `SpeechUsage` to `core/types` with the single-source, blob, URL and language rules, including reader-failure classification and the declared transcription model. Bind `model.transcribe-blob-resolved`, `model.transcribe-url-refused` and `model.transcribe-duration-usage`.
- [x] 1.2 Grow `Caps` with `SpeechCaps` and enforce the audio bound before transport against the effective cap (the adapter's declared default when zero). Bind `model.transcribe-audio-cap`.

## 2. Provider contract, telemetry and cost

- [x] 2.1 Apply the `ModelError` table and `ProviderKeySource` rules — no tenant or an empty tenant id under `TenantKey` refuses before key lookup with a platform credential available —; grow `Pricing` with `AudioSecond` and `Usage` and the run ledger with `AudioSeconds`; bind serving-version evidence (empty when unreported, `ClassVersionDrift` under `Caps.StrictVersion`) and the declared billing-unit rule. Bind `model.transcribe-error-classes`, `model.transcribe-tenant-key` and `model.transcribe-version-evidence`.
- [x] 2.2 Ship `TranscribeFunc`/`TranscribeMiddleware` with telemetry and cost steps in `std`; one `transcribe` span per wrapped call and none on a bare adapter call. Grow the run ledger additively so its charge path prices `AudioSeconds` at `Pricing.AudioSecond` through `chains.LimitsStateFrom(ctx)` and its snapshot exposes the unit total; verify charging on an actual run, not a mock ledger. Bind `model.transcribe-span-usage` and `model.transcribe-cost-run-ledger`.

## 3. OpenAI adapter

- [x] 3.1 Implement `Transcriber` in `adapter/openai` over `/v1/audio/transcriptions` with the adapter's endpoint, transport, credential resolution and redirect refusal, as an opt-in construction with its own profile and the blob byte reader injected into the `Transcriber` without changing the chat constructor's validation; declare `gpt-transcribe` only, omit empty hint fields, never send `CostTags`, and prove the wire negative contracts and exact `Retry-After` values. Bind `model.transcribe-openai-wire`, `model.transcribe-openai-error-classes` and `model.transcribe-openai-construction`.

## 4. Spec and release

- [x] 4.1 Sync the model, chains and telemetry Contracts, register the twelve scenarios, regenerate the types index, and record the CHANGELOG entries and API check. OpenAI `v0.1.2` shipped after root `v0.4.6`, using that published root. Commit `c2b1606` adds `TestTranscriberConformance` to the required isolated verification and is an ancestor of the tag. See [the release verification and public-proxy consumer evidence](../../repair-release-docs-drift/tasks.md#apply-evidence).
