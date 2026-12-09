## ADDED Requirements

### Requirement: Typed case fields

`Case` SHALL accept structured data: `input` and `expected` decode a JSON string into the string fields, JSON `null` into empty strings, and any other JSON value into `InputRaw` and `ExpectedRaw`; an omitted key leaves both fields zero. `Meta` carries metadata the runner ignores; callers that receive the `Case` read it. When a raw field is non-empty it takes precedence over the string field in every rule of this delta.

#### Scenario: structured input decodes beside the string form
ID: `release.case-structured-fields`
- **WHEN** either loader reads cases where `input` and `expected` hold, across records, an object, a number, an array, an empty string, JSON `null`, or are omitted, and one record carries `"meta": {"source": "prod"}`
- **THEN** a JSON string or `null` decodes into the string field as today, a non-string value decodes into the raw field, and an omitted key leaves both fields zero
- **AND** the object case decodes into `InputRaw` with `Meta` filled, while `"input": "book a flight"` decodes into `Input` with `InputRaw` empty
- **AND** the array loader and `LoadCasesJSONL` produce identical `Case` values for the same records
- **AND** a case with a string input and a structured expected keeps its string input

#### Scenario: raw fields win on a hand-built case
ID: `release.case-field-precedence`
- **WHEN** a caller builds a case with both `Input` and `InputRaw` set, and both `Expected` and `ExpectedRaw`, with an empty `ID`
- **THEN** the raw fields rule the case everywhere: it drives `CaseFlow`, the hash covers the compacted raw values, the fallback ID derives from the compacted `InputRaw`, and `Row.Input` records the compacted `InputRaw`

### Requirement: Typed shadow seam

`Side` MAY hold `CaseFlow` (`evals.ShadowCaseFlow`) beside `Flow`. Selection keys on the effective input alone: a case whose `InputRaw` is set SHALL drive `CaseFlow`; a case whose effective input is the string field SHALL keep driving `ShadowFlow` even when `ExpectedRaw` is set. Before any case runs, a suite that needs a seam a side does not provide SHALL fail with `ErrShadowConfig`.

#### Scenario: structured case drives the typed flow
ID: `release.case-text-flow`
- **WHEN** a side sets `CaseFlow` and the dataset holds one structured case and one text-only case
- **THEN** the structured case drives `CaseFlow` with the decoded `Case` and the text-only case drives `Flow` with its string input
- **AND** a structured case against a side without `CaseFlow` fails with `ErrShadowConfig` before any case executes
- **AND** a text-only case against a side with only `CaseFlow` set fails with `ErrShadowConfig` before any case executes

### Requirement: Dataset hash stability

Both loaders SHALL feed one dataset hash and pin check. The hash is SHA-256 over canonical case bytes: `ID`, the effective input and expected (string value or compacted raw JSON), and `Tags`; `Meta` never enters it, so datasets that carried ignored `meta` keys keep their recorded pins. A `Case` SHALL marshal back to those bytes, a raw field re-emitting under its original key, so decoding and encoding never move the hash.

#### Scenario: one hash across formats and round trips
ID: `release.case-hash-stable`
- **WHEN** the same ordered cases load from an array and from independently written JSONL fixtures, and a structured case is decoded and then re-encoded
- **THEN** both formats hash identically and accept one pin, and the round trip re-emits each raw field under its original key byte-for-byte
- **AND** changing the effective input, the effective expected, or `Tags` breaks the pin before any side executes, while changing only `Meta` keeps it

### Requirement: Unhashable case refusal

A case whose canonical bytes cannot be produced SHALL be refused before any case executes: a raw field that is not valid JSON fails decoding at load time and fails the run's hash for a case built in code. The refusal is an error naming the case, never a hash substituted over empty bytes. `Meta` cannot make a case unhashable because it stays outside the hash.

#### Scenario: invalid raw JSON refused before any run
ID: `release.case-unhashable-refused`
- **WHEN** a dataset line carries `"input": {"a":}` that is not valid JSON, or a caller builds a case whose `InputRaw` bytes are not valid JSON with a valid pin
- **THEN** the loader fails the decode with path and line, and the built case fails the run before any case executes with an error naming it
- **AND** no hash over empty bytes is substituted for the uncomputable one

### Requirement: JSONL case loading

`LoadCases` SHALL keep its JSON array behavior. `LoadCasesJSONL` SHALL stream one case per non-empty line through a bounded scan that holds one line at a time with no line-length cap, and fail the first bad line with `CaseLineError{Path, Line, Err}`, `Line` the 1-based physical line counting blank lines. Both formats SHALL share the dataset hash and pin check.

#### Scenario: array loading unchanged
ID: `release.cases-array-unbroken`
- **WHEN** `LoadCases` reads a JSON array of cases with string inputs
- **THEN** every case decodes with its string `Input`, `Expected` and `Tags`, and the run's dataset hash matches the hash recorded before structured fields existed

#### Scenario: JSONL loads one case per line
ID: `release.cases-jsonl-lines`
- **WHEN** `LoadCasesJSONL` reads a 10 000 line export with blank lines interleaved and one line holding a case far larger than any fixed scan-buffer cap
- **THEN** it returns one case per non-empty line, reading the file as a stream that holds one line at a time with no line-length cap
- **AND** loading the same ordered cases from an array produces the same dataset hash and accepts the same pin
- **AND** changing a structured input with the original pin causes both formats to fail the pin check before any side executes

#### Scenario: malformed line named
ID: `release.cases-jsonl-line-error`
- **WHEN** the third physical line of a JSONL file, preceded by one blank line, does not decode into a case
- **THEN** loading stops with `CaseLineError` naming the path and line 3 counted over physical lines, returning zero cases with the error and no case run
- **AND** the decode cause stays reachable by unwrapping `CaseLineError.Err`
- **AND** a file with no case lines yields zero cases, which the run refuses before any case executes
