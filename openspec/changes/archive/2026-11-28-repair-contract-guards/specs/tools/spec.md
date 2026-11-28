## ADDED Requirements

### Requirement: Effect declaration is explicit

`NewTool` SHALL require an explicit effect and continue deriving default risk from that effect. Explicit risk SHALL remain effective before or after `WithEffect`.

#### Scenario: New tools declare their effects
ID: `tools.effect-declaration-required`
- WHEN `NewTool` is called without `WithEffect`
- THEN it returns an error naming the tool, and the same tool with `WithEffect(types.ReadOnly)` builds

## MODIFIED Requirements

### Requirement: Tool author contract

`NewTool` MUST derive a JSON schema from `In` at construction. It MUST pass `[]Block` and valid `ToolResult` values through unchanged. It MUST refuse `ToolResult` with `Succeeded` and non-nil `Error`. It MUST pass `Failed` with non-nil `Error` unchanged. It MUST map a `string` to one `Text` block and marshal other values to JSON.

#### Scenario: schema from tags
ID: `tools.schema-from-tags`
- WHEN `In` has `Currency string \`json:"currency" desc:"ISO code" enum:"EUR,USD"\`` and `Nights int \`json:"nights,omitempty" min:"1" max:"30"\``
- THEN the derived schema has `currency` required with the enum and description, `nights` optional with the bounds, and `additionalProperties: false`

#### Scenario: untyped args rejected
ID: `tools.untyped-args-rejected`
- WHEN `In` contains a `map[string]any` field and the tool is not built with `WithRawArgs()`
- THEN `Build` fails naming the tool and the field

#### Scenario: out passthrough
ID: `tools.out-passthrough`
- WHEN `fn` returns `[]Block{Image{...}, Text{...}}`
- THEN the tool result carries those blocks unchanged and no JSON wrapping occurs

#### Scenario: panic recovered
ID: `tools.panic-recovered`
- WHEN `fn` of a `SideEffect` tool panics after starting an external call
- THEN the run continues with `Outcome: Unknown`, the stack is in the audit record only, and `gohan.tool.panic` increments

#### Scenario: default timeout by effect
ID: `tools.default-timeout`
- WHEN a `ReadOnly` tool without `WithTimeout` blocks for 11 s
- THEN it is cancelled at 10 s and the result is `Failed(Retryable)`

#### Scenario: An errored success is refused
ID: `tools.result-error-without-outcome-refused`
- WHEN a tool returns `Succeeded` with a non-nil `Error`
- THEN the call fails with the refusal error
- AND a `Failed` result with a non-nil `Error` passes through unchanged
