# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the context and model deltas. Register each new ID below once with origin `repair-provider-store-parity` and the named owner. Preserve inherited IDs and their existing bindings. Do not register inherited IDs again.
- [x] 1.2 Record the decisions in ADR-0217. Regenerate `docs/design/types.md` with `task spec:types`.

## 2. Scenario ownership and witnesses

- [x] 2.1 `context.compaction-refusal-sentinels` — owner `core/stores`: assert `errors.Is` for malformed and conflicting publication and no `types.ErrVersionConflict` match. Exercise identical retry. Add ordinary regression tests for memory and PostgreSQL session and audit stores, plus memory, PostgreSQL and Redis event stores.
- [x] 2.2 `model.retry-after-valid-delay` — owner `core/types`: test positive seconds, future and expired dates, zero, negative, malformed and overflow values. Add adapter regressions for OpenAI reset-header fallback and webhook date parsing with its injected clock.
- [x] 2.3 `model.usage-estimate-parity` — owner `adapter/anthropic`: compare estimated input and output counts and `Estimated` against OpenAI using common fixtures or isolated runs, not a sibling-adapter dependency. Verify each provider's resolved key ID and model version independently. Verify provider-tool counts survive fallback and reported usage remains intact.
- [x] 2.4 `model.invalid-tool-args-refuse-batch` — owner `adapter/anthropic`: test two valid calls in index order and a valid call followed by invalid arguments. Assert no executable call or successful finish escapes the invalid batch. Cover incomplete blocks, identity-only previews and forced text output.
- [x] 2.5 `model.sse-frame-decoding` — owner `adapter/internal/sse`: test multiline data, optional space, CRLF, queued EOF frame, aggregate 8 MiB limit and early iterator exit. Add adapter-owned termination tests for the exact provider rules in `design.md`, including premature EOF, unknown reasons and pending-call truncation.
  - OpenAI: a `tool_calls` finish followed by valid trailing usage commits the call, finish and one reported usage record at `[DONE]` or clean EOF. The same finish followed by a malformed frame yields an error with no executable call or successful finish. Text and identity-only previews may have streamed.
- [x] 2.6 Preserve `model.retry-after-parsed` and `model.usage-estimated` and their existing `TestModelConformance` bindings in both provider adapters. Preserve `model.anthropic-complete-tool-blocks`, `model.provider-argument-preview-identity` and `model.forced-output-and-tool-truncation`. The latter two retain `TestProviderComposition` bindings in both adapters. The first has an Anthropic composition witness but no entry in `openspec/scenario_bindings.json`. Do not invent or reassign a binding.

## 3. Store and provider changes

- [x] 3.1 Export shared compaction sentinels and migrate all seven store implementations. Keep conformance checks and `errors.Is` assertions.
- [x] 3.2 Extract PostgreSQL renewal mechanics with `ctx`. Keep state, token and generation guards at each caller.
- [x] 3.3 Preserve inherited `stores.checkpoint-expiry-store-clock`, owned by `core/stores`. Add an ordinary `adapter/postgres` regression for fixed clock and TTL, explicit expiry override, zero TTL and refusal at expiry.
- [x] 3.4 Share retry parsing across OpenAI, Anthropic and webhook. Preserve reset-header fallback and webhook's injected clock.
- [x] 3.5 Align missing usage estimation and preserve reported usage. Stage and validate Anthropic completed calls before terminal emission.
- [x] 3.6 Share SSE frame parsing in `adapter/internal/sse` between OpenAI and Anthropic. Retain provider-specific dispatch, termination and iterator cancellation.

## 4. Closure

- [x] 4.1 Run the targeted short tests and both full-tag storage lanes in `design.md` with a working container runtime. Require actual execution, not skips.
- [x] 4.2 Run `task lint`, `task spec` and `task test`. Keep this row open until all gates pass.
- [x] 4.3 Record a root release for the shared frame package and root symbols, plus adapter pin updates, as follow-on release prerequisites. Verify standalone pinned modules with `GOWORK=off` and no replacement before consumer releases.
