## 1. Single bounds source

- [x] 1.1 Read `min`/`max` in `Validate` and enforce value and length bounds after decode with the kind's own keywords (`minimum`/`maximum`, `minLength`/`maxLength`, `minItems`/`maxItems`, `minProperties`/`maxProperties`), accepting values exactly at either inclusive limit on both schema and validator sides; delete the `bounds` tag and move `std/flow/judge.go` and the examples to `min`/`max`: `structured-output.bounds-single-tag-source`, `structured-output.bounds-validated-after-constrained-decoding`.

## 2. Value rules app-side

- [x] 2.1 Reject missing nested required keys and undeclared keys before typed decode, keeping map-typed field keys allowed. Enforce `enum` and `pattern` from the effective schema — the `WithSchema` override when pinned, otherwise the builder's tags — on both the constrained and the fallback path: `structured-output.tool-args-schema-validated`.
- [x] 2.2 Mark the OpenAI fallback tool definition `strict: true` inside `tools[].function` on assembled requests, and route derived shapes the provider's strict mode cannot represent through the `Schema representation failure classes` rule: `structured-output.strict-schema`.
- [x] 2.3 Apply the same post-decode validation in `Partial` while keeping `PartialView` unvalidated: `structured-output.partial-validates-parsed-value`.

## 3. Fresh decode and refusal handling

- [x] 3.1 Decode every attempt into a fresh `Out`, return only the passing attempt's value with decode and attempt counts observed, and return `ErrStructuredOutput` with no decoded value once the attempts are exhausted: `structured-output.repair-fresh-decode`, `structured-output.repair-attempts-exhausted`.
- [x] 3.2 Match refusals by exact whole-string comparison — trimmed, case-folded, trailing punctuation ignored — against the enumerated frozen phrases; verify the classified recipe result, no repair turn, and exactly one `gohan.model.refusal_as_json` increment on the same invocation, with every phrase a positive and longer answers negative: `structured-output.refusal-exact-match`, `structured-output.refusal-as-json`.
- [x] 3.3 Refuse the extraction when the stream ends `FinishRefusal`, running no typed decode and no repair on that attempt: `structured-output.finish-refusal-refused`.
- [x] 3.4 Preserve `structured-output.truncated-tool-args` through the recipe change: a scripted truncation observes no tool execution and exactly one retry whose tool result carries the truncation content and a larger `MaxTokens`.

## 4. ReasonFirst removal

- [x] 4.1 Delete `ReasonFirst`, its strategy registration and the `Extra["reason_first"]` wire; the strategy registration is the only deletion and the `structured-output.reason-first` scenario row stays registered. Replace the old `ReasonFirst` acceptance test with a request-and-`Explain` test asserting every attempt carries `ResponseSchema` and `Explain` reports the selected constrained strategy; carry the strategy-contract edits in this change's `build` and `structured-output` deltas: `structured-output.reason-first`, `build.reason-first-strategy-removed`.

- [x] 4.2 Document both removals under Breaking. Show callers how to retain the response schema and migrate bounds tags. Run `task api:check` and verify the reported symbol removals against the released root module.

## 5. Spec sync

- [ ] 5.1 Register the new scenario IDs in `openspec/scenarios.json`, run `task spec:types` and `task spec:ledger`, and confirm the M4 gate with `task spec`.
