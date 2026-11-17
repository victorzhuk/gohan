Risk depth: existing-service-strict.

## 1. Contracts

- [ ] 1.1 Register the delta's proposed scenario IDs in `openspec/scenarios.json` with `origin` = `m4-langfuse-prompts` and `deferred_to: "M4"`. There are no new IDs to register. Regenerate `docs/design/types.md` and sync the telemetry and release deltas. Verify `openspec validate m4-langfuse-prompts --strict` and `task spec:types`.
  Acceptance: existing scenario registry entries remain unchanged at admission. Strict validation passes and the types index has no unrelated changes.
- [ ] 1.2 Freeze the prompt port, reference, resolver, dataset and export shapes against the frozen contract and shipped record sink.
  Acceptance: the prompt port matches the telemetry contract exactly. Existing sink and evaluation record method sets remain unchanged.

## 2. Behavior

- [ ] 2.1 Implement prompt resolution, required fallback, TTL caching, sticky session selection, and prompt version attribution.
  Acceptance: `telemetry.prompt-source-outage` passes with fallback text, fallback version and the fallback metric. Cache expiry, sticky selection, and literal instructions are covered.
- [ ] 2.2 Bind the Langfuse convention and implement the HTTP prompt, skill, dataset, and evaluation adapter.
  Acceptance: `telemetry.langfuse-preset` passes with the prescribed attributes and content capture off. Remote skills remain untrusted, datasets return `[]evals.Case`, and evaluation export uses `types.SignalEval` through `types.RecordSink`.

## 3. Integration

- [ ] 3.1 Run the assigned scenarios and race checks for concurrent prompt resolution and export. Check source outage, cache expiry, unsupported evaluation destinations, and sink lifecycle behavior.
  Acceptance: `telemetry.langfuse-preset` and `telemetry.prompt-source-outage` pass as exact-ID subtests. Concurrent resolution and export pass race checks. Unsupported destinations fail with `types.ErrExportUnsupportedSignal`.
- [ ] 3.2 Verify `task lint`, `task spec`, `task test`, and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: all four targets pass and the changelog describes prompt resolution and Langfuse integration.
