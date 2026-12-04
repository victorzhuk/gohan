## 1. Streaming request wire

- [x] 1.1 Set `"stream": true` and `stream_options.include_usage` in `assembleBody` for every profile, and assert the body in the send tests, including a gateway profile with no extra caps: `model.openai-stream-request-fields`.
- [x] 1.2 Prove wire usage wins over the estimate when the final frames carry a usage block: `model.openai-stream-usage-reported`.
- [x] 1.3 Add `types.IsGovernedModelOptionKey` as the single membership source, deprecate `types.GovernedModelOptionKeys` with its `[9]string` signature unchanged, and migrate `core/native_resolve.go`, `adapter/openai/openai.go`, `adapter/openai/request.go` and `adapter/anthropic/request.go`; the set gains `stream_options` and `max_completion_tokens`: `model.extra-collision`, `model.openai-token-limit-collisions`.
- [x] 1.4 Add a request-sensitive HTTP witness that answers one JSON body unless both streaming keys are present and SSE with a terminal usage block only when they are: `model.openai-stream-wire-witness`.
- [x] 1.5 Make a nonzero wire report authoritative, keep a nonzero-input zero-output report at zero output, and treat an all-zero block as absent so the estimator applies: `model.openai-stream-usage-zero`.

## 2. Stream frame classification

- [x] 2.1 Decode in-stream error frames and classify them by code, then type, through the adapter's code table; an unrecognized frame stays `ClassTransient`: `model.openai-in-stream-error`.
- [x] 2.2 Cover context-overflow, retired-model, type-fallback and unrecognized in-stream errors, each one terminal error with no later success, finish or usage chunk: `model.openai-in-stream-error-classes`.
- [x] 2.3 Map `delta.refusal` to `FinishRefusal`, abandon pending tool arguments, ignore a later finish reason and retain trailing usage once: `model.openai-refusal-finish`.

## 3. Cancellation classification

- [x] 3.1 Yield the context error when `Transport.Do` fails under cancellation in the OpenAI adapter and when the Anthropic send path or entry sees a cancelled context; assert with the assembled route that retry and failover skip it and a breaker holding a nonzero failure count keeps it, with no success or failure recorded: `model.caller-cancel-not-retryable`.
- [x] 3.2 Preserve `context.Cause` for a pre-cancelled entry, a caller deadline and a custom cause, and keep a provider first-chunk timeout classified as `ClassTransient`: `model.caller-cancel-entry-and-cause`.

## 4. Token-limit field and collisions

- [x] 4.1 Add `Config.MaxTokensField` with the `max_tokens` default, the `max_completion_tokens` opt-in, construction refusal on any other value, exclusive emission of the selected key, and static and dynamic `Extra` collision checks for both field names under either setting: `model.openai-token-limit-field`, `model.openai-token-limit-collisions`.
- [x] 4.2 Refuse `Extra["metadata"]` as `ClassPermanent` before transport for a static and a dynamic value, and never forward or merge it: `model.extra-metadata-collision`.
- [x] 4.3 Add the `adapter/openai` `#### Breaking` row in `CHANGELOG.md` for `Config.MaxTokensField` at implementation; it is not an immediate edit.
- [x] 4.4 Correct `docs/design/adapters.md`: a `PriorityField` collision is refused in body assembly before transport, not at construction; name the required streaming keys with no endpoint capability gate, the token-limit selection, and the cost-tag `metadata` refusal.

## 5. Spec sync

- [x] 5.1 Register the new scenario IDs in `openspec/scenarios.json`, run `task spec:types` and `task spec:ledger`, and add `stream_options` and `max_completion_tokens` to the pass-through enumeration.
- [ ] 5.2 Confirm the M4 gate with `task spec`. The last run did not pass the live performance scenarios or `tools.activation-persists-across-resume`.