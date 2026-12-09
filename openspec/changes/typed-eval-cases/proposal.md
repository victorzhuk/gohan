# Proposal

## Why

`std/evals.Case` takes only a string input and `LoadCases` reads only a whole-file JSON array. A frozen JSONL export of real interactions cannot be replayed: its records carry structured inputs, and a large export should stream with line-numbered errors.

## What Changes

- Add `Case.InputRaw json.RawMessage`, `Case.ExpectedRaw json.RawMessage` and `Case.Meta map[string]any`. Decoding maps a JSON string `input` or `expected` onto the existing string fields (`null` stays an empty string) and any other value onto the raw fields, so existing datasets and callers are unchanged.
- On a hand-built case with both forms set the raw field wins everywhere: hashing, flow routing, fallback ID and `Row.Input`.
- Add `evals.ShadowCaseFlow`, the typed seam a case with structured input drives. `Side` gains an optional `CaseFlow`; a text-only case keeps driving `ShadowFlow`, and a suite missing a seam its cases need fails with `ErrShadowConfig` before any case runs.
- Add `LoadCasesJSONL(path)`: one case per non-empty line, read as a bounded stream, first malformed line fails with `CaseLineError{Path, Line, Err}`. `LoadCases` keeps its array behavior.
- The dataset hash is SHA-256 over canonical case bytes (`ID`, effective input and expected, `Tags`), excluding `Meta`; a case whose raw fields are not valid JSON is refused before any case runs. Both formats share the hash and pin check.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `release`: typed case fields, a typed shadow seam and JSONL loading for eval datasets.

## Impact

`std/evals` only: struct growth plus one type, one error type and one function. Additive; the struct growth is listed under *Breaking* with the unkeyed-literal note while the keyed-literal rule widens to every module. No port, stored shape or migration changes. The datasets bullet in the release Contract is updated at sync.
