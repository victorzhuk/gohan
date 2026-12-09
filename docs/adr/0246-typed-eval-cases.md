# ADR-0246: Typed eval cases and JSONL loading

Status: accepted

## Decision

`std/evals.Case` grows additively with `InputRaw` and `ExpectedRaw` of type `json.RawMessage` and `Meta map[string]any`. Decoding maps a JSON string `input` or `expected` onto the existing string fields and any other JSON value onto the raw fields. The typed seam is `evals.ShadowCaseFlow func(ctx context.Context, c Case) (ShadowOutcome, error)`, held on `Side` as an optional `CaseFlow`; `Shadow` drives a case whose `InputRaw` is set through it and refuses a structured case when the side has none. `LoadCasesJSONL` streams one case per non-empty line and fails the first malformed line with `CaseLineError{Path, Line, Err}`. `LoadCases` is unchanged, and both formats share the dataset hash and pin check.

A frozen JSONL export of real interactions arrives one record per line with structured inputs. The string-only `Case` and the whole-file array loader cannot replay it. Additive fields and a separate typed seam keep the frozen API compatible (`docs/design/compatibility.md`): existing datasets decode and hash byte-identically because the new fields are `omitempty`, and a text-only suite needs nothing new.

The dataset hash is SHA-256 over canonical case bytes — `ID`, the effective input and expected (string value or compacted raw JSON), and `Tags` — and never includes `Meta`: arrays that carried ignored `meta` keys keep their pre-change pins, and a case whose raw fields are not valid JSON is refused before any case runs instead of hashing empty bytes. A structured case marshals a raw field back under its original key, so decoding and re-encoding never moves the hash.

The keyed-literal rule applies to every module, `std` included. `evals.Case` and `evals.Side` are not comparable and take keyed literals. `task api:check` reports the growth as compatible.

## Consequences

`std/evals` gains two types, one error type and one function; no port changes. Structured cases require a `CaseFlow` on each side. `Row.Input` records the string input, or the compacted raw JSON for a structured case, so reports keep one input column. Custom dataset tooling that emits the array format is unaffected.
