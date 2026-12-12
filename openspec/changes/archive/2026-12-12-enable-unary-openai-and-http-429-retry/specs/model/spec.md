## ADDED Requirements

### Requirement: Tool-free OpenAI unary completion

The OpenAI adapter SHALL offer an explicit `Config.UnaryOnly` mode for profiles without streaming, tool or constrained-output capabilities. Unary requests MUST set `stream` to false and omit `stream_options`. The adapter MUST refuse tool specifications and tool history before transport. It MUST bound each JSON response to 8 MiB and preserve typed provider errors, cancellation, reported usage and the served model. A refusal MUST yield only a refusal terminal chunk.

#### Scenario: unary completion carries ordinary provider text and usage
ID: `model.openai-unary-completion`
- **WHEN** a caller uses the unary profile for a tool-free request
- **THEN** the adapter requests one JSON completion, emits the result and reported usage, and refuses a request with tools before transport

#### Scenario: unary refusal withholds assistant text
ID: `model.openai-unary-refusal`
- **WHEN** a unary completion reports a refusal with assistant content
- **THEN** the adapter emits a refusal terminal chunk without the content

### Requirement: Malformed OpenAI usage

The OpenAI adapter SHALL treat any usage block with a negative input, output, cached input, or cache-write token count as absent. A malformed trailing block MUST preserve the earlier valid report. Clean completions with no valid report MUST use estimated accounting.

#### Scenario: negative OpenAI usage falls back to estimated accounting
ID: `model.openai-negative-usage-estimated`
- **WHEN** a unary or streaming response reports negative token counts or a stream ends with a malformed usage block after a valid report
- **THEN** the adapter estimates usage when every report is invalid and preserves any earlier valid report

## MODIFIED Requirements

### Requirement: OpenAI streaming request wire

Every streaming OpenAI chat-completions request MUST carry `"stream": true` and `stream_options: {"include_usage": true}`. `stream_options` is governed. `types.GovernedModelOptionKeys` keeps its signature. Membership uses `types.IsGovernedModelOptionKey`. Both keys are sent on the streaming path.

#### Scenario: request asks for a stream with usage
ID: `model.openai-stream-request-fields`
- **WHEN** the adapter assembles a streaming chat-completions request
- **THEN** the body carries `"stream": true` and `stream_options: {"include_usage": true}` for a native OpenAI profile and for a gateway profile that declares no extra caps
- **AND** a static `Extra` naming either key fails `Build` with `types.ErrExtraGovernedKey`, and a dynamic `Extra` naming either key returns `ClassPermanent` before transport

#### Scenario: request-sensitive endpoint proves the switch
ID: `model.openai-stream-wire-witness`
- **WHEN** an HTTP endpoint returns one JSON body unless `stream` and `stream_options.include_usage` are both present, and SSE with a terminal usage block only when they are
- **THEN** the adapter consumes SSE deltas and reports the wire totals with `Estimated` false; the JSON body is never observed

#### Scenario: wire usage wins over the estimate
ID: `model.openai-stream-usage-reported`
- **WHEN** the stream's final frames carry a usage block with a nonzero input or output total
- **THEN** `Usage` reports the wire totals with `Estimated` false and the estimator is not consulted

#### Scenario: usage totals are authoritative only when reported
ID: `model.openai-stream-usage-zero`
- **WHEN** the final frames carry a usage block with every detail field, a block with only `prompt_tokens` and `completion_tokens`, a block with nonzero input and zero output, an all-zero block, or a nonzero report followed by a trailing all-zero block
- **THEN** the first three are reported as served, absent detail fields stay zero and are not estimated, the all-zero block is treated as absent so the estimator fills `Usage` with `Estimated` true, and a trailing all-zero block leaves the earlier nonzero report in place
