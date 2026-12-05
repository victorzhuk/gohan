## MODIFIED Requirements

### Requirement: Structured output hardening

`Extract` MUST validate decoded output against the effective schema — a pinned `WithSchema` override when set, otherwise the tag-derived schema — on both the constrained and the fallback path before any value reaches business code. Schema-valid refusals MUST be classified `ContentPolicy` by whole-string match against the frozen phrase set, `FinishRefusal` MUST refuse the extraction, and `ReasonFirst` is removed, so every constrained attempt carries `ResponseSchema`.

#### Scenario: bounds validated after constrained decoding
ID: `structured-output.bounds-validated-after-constrained-decoding`
- WHEN a constrained provider returns `quantity: 0` for a schema with `minimum: 1`
- THEN `Extract` returns `ErrStructuredOutput` (or repairs under `ValidateRepair`) and the value never reaches business code

#### Scenario: refusal as JSON
ID: `structured-output.refusal-as-json`
- WHEN the model returns `{"answer": "I cannot assist with that"}` matching the schema, or the same value differing only by surrounding whitespace, letter case or trailing punctuation (`.` `!` `?`)
- THEN the call is classified `ContentPolicy` with no repair turn spent and `gohan.model.refusal_as_json` increments exactly once for that invocation

#### Scenario: truncated tool args
ID: `structured-output.truncated-tool-args`
- WHEN a `ToolUse` arrives with `Finish == max_tokens`
- THEN the tool is not executed, the model receives a truncation result carrying the tool call ID, and the turn is retried exactly once with a larger `MaxTokens`

#### Scenario: reason first
ID: `structured-output.reason-first`
- WHEN an `Agentic` flow uses `Constrained` output
- THEN each attempt carries the response schema and Explain reports the selected constrained strategy

#### Scenario: strict schema
ID: `structured-output.strict-schema`
- WHEN `NewTool` derives a schema and the OpenAI adapter assembles the fallback tool definition into a request
- THEN the derived schema contains `additionalProperties: false` and an explicit `required` list, the request carries `strict: true` inside `tools[].function`, and a derived shape the provider's strict mode cannot represent follows the `Schema representation failure classes` rule instead of a silently unsupported wire form

#### Scenario: bounds single tag source
ID: `structured-output.bounds-single-tag-source`
- WHEN a type declares min or max tags on a number, string, slice or map
- THEN schema generation renders the bound with the kind's own keywords (`minimum`/`maximum` for numbers, `minLength`/`maxLength` for strings, `minItems`/`maxItems` for slices, `minProperties`/`maxProperties` for maps), local validation enforces the same rule, and a value exactly at either inclusive limit passes both sides

#### Scenario: tool args schema validated
ID: `structured-output.tool-args-schema-validated`
- WHEN tool arguments or a constrained payload omit a nested required field, add an undeclared field, or violate an enum or pattern of the effective schema
- THEN validation rejects the original JSON before typed decode on both the constrained and the fallback path, and keys under a map-typed field stay allowed

#### Scenario: repair fresh decode
ID: `structured-output.repair-fresh-decode`
- WHEN the first attempt fails validation and the repair returns a value omitting an optional field the first attempt set
- THEN exactly two decodes run and the returned value contains only the repaired fields

#### Scenario: repair attempts exhausted
ID: `structured-output.repair-attempts-exhausted`
- WHEN every attempt including the last repair fails validation
- THEN `Extract` returns `ErrStructuredOutput` with no decoded value, and the attempt count equals one plus the configured repairs

#### Scenario: refusal exact match
ID: `structured-output.refusal-exact-match`
- WHEN a string holds one of the frozen phrases `I cannot assist with that`, `I can't assist with that`, `I cannot help with that`, `I can't help with that` inside a longer answer
- THEN that substring alone does not classify the result as a refusal, while a value equal to a frozen phrase after trimming surrounding whitespace, case-folding and ignoring trailing punctuation (`.` `!` `?`) still classifies

#### Scenario: finish refusal refused
ID: `structured-output.finish-refusal-refused`
- WHEN a stream ends with FinishRefusal after a schema-valid payload
- THEN Extract returns ClassContentPolicy, discards the payload, and runs no typed decode and no repair on that attempt

### Requirement: Partial results

`Partial` MUST apply the same post-decode validation as `Extract`, `PartialView` MUST return an unvalidated deep-partial view, and `Done.Result` MUST carry only the value `Extract` validated.

#### Scenario: result delta partial
ID: `structured-output.result-delta-partial`
- WHEN `Extract[Invoice]` streams `{"total": 12, "lines": [{"sku": "A"`
- THEN `PartialView` over the accumulated deltas yields `Total: 12` and one line with `SKU: "A"`

#### Scenario: partial never validated
ID: `structured-output.partial-never-validated`
- WHEN the streamed JSON is cut off by `max_tokens`
- THEN no partial value is returned in `Done.Result`, the turn follows the truncation rule, and clients that consumed `ResultDelta` receive the failure in `Done`

#### Scenario: partial validates parsed value
ID: `structured-output.partial-validates-parsed-value`
- WHEN the accumulated text parses as the declared type but violates a bound, enum or pattern of that type
- THEN `Partial` returns `ErrStructuredOutput` and the value never reaches the caller
