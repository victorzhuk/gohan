# ADR-0223: YAML front end decodes JSON numbers

Status: accepted · Origin: readiness grill (2026-11-29)

## Decision

The flow YAML decoder returns an unquoted fraction or exponent form that matches the JSON number grammar as `json.Number`, preserving the original text. JSON integral spellings stay `int64`. Other numeric-looking scalars, including `.5`, `+1.5`, `1_000`, `01` and `.inf`, decode as strings.

## Context and evidence

`parseScalar` in `std/internal/yamlmini/decode.go` returned the string `"0.5"` for `0.5`. The YAML path in `std/flowdef/frontend.go` then emitted `{"minimum":"0.5"}` in a schema document. The JSON path kept a number. Preserving the numeric text removes this difference without routing the value through `float64` or adopting the broader YAML number grammar.

## Consequences

Quote intended strings, such as `"1.5"`, in string fields. Drop leading zeros from integers intended as numbers. `Decode` documents `json.Number` alongside the existing scalar types. The front matter parser keeps its separate grammar.
