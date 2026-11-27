## ADDED Requirements

### Requirement: Retry-After parsing preserves fallback

Providers and the webhook sink SHALL accept positive delay seconds and future HTTP dates. Invalid values SHALL include expired dates, nonpositive seconds and duration overflow. OpenAI SHALL try its reset headers when `Retry-After` is absent or invalid. The webhook SHALL use its injected clock for dates.

#### Scenario: Valid retry metadata produces a delay
ID: `model.retry-after-valid-delay`
- WHEN `Retry-After` is seven seconds or a future HTTP date
- THEN each consumer reports the corresponding positive delay
- WHEN the value is absent, malformed, expired, nonpositive or overflows a duration
- THEN it is invalid and OpenAI may use a valid reset header

### Requirement: Missing usage uses the shared estimator

OpenAI and Anthropic SHALL estimate missing usage from the original request and output. They SHALL preserve reported usage, resolved credential identity and each provider's model version. Provider-tool counts SHALL survive fallback initialization.

#### Scenario: Estimate matching token counts
ID: `model.usage-estimate-parity`
- WHEN both providers stream the same content for the same request without reported usage
- THEN their estimated input and output token counts match and `Estimated` is true
- AND each usage record retains its own credential identity and model version

### Requirement: Provider streams use complete SSE frames

SSE SHALL join data by LF, strip one optional space, accept CRLF, flush queued EOF data, cap frames at 8 MiB and stop on consumer exit. Anthropic needs a known reason then `message_stop`. OpenAI commits at `[DONE]` or clean EOF with a known reason, retaining trailing usage once. Reasonless `[DONE]` adds no reason. At EOF or OpenAI `[DONE]`, unfinished calls truncate to `FinishMaxTokens` without execution. Other premature EOF, unknown reasons and malformed frames fail before commit.

#### Scenario: Multiline frames and stream boundaries
ID: `model.sse-frame-decoding`
- WHEN a frame contains multiple data lines or ends at EOF without a final blank line
- THEN the consumer receives the complete joined data once
- WHEN a frame exceeds the aggregate limit
- THEN the frame reader returns an error

## MODIFIED Requirements

### Requirement: Provider tool streams complete each call independently

Argument previews MUST carry their call identity. Indexed calls MUST NOT share argument accumulation. Anthropic MUST validate all completed argument sets at the terminal message decision before emitting any executable call or successful finish. A valid batch MUST produce one executable `ToolUse` per completed block in block-index order. Forced structured-output mapping MUST retain its existing text behavior, and unfinished arguments MUST remain non-executable.

#### Scenario: Anthropic returns multiple tool blocks
ID: `model.anthropic-complete-tool-blocks`
- WHEN an Anthropic response streams two indexed tool blocks with separate argument fragments
- THEN both complete calls retain their own ID, name and arguments and execute through the native conversation as authorized

#### Scenario: Provider arguments stream before completion
ID: `model.provider-argument-preview-identity`
- WHEN either provider streams tool argument fragments
- THEN previews carry the corresponding call identity and exactly one complete block is admitted per completed call in a valid batch

#### Scenario: Forced output and unfinished arguments
ID: `model.forced-output-and-tool-truncation`
- WHEN a response uses forced structured output or ends before tool arguments complete
- THEN forced output retains its text mapping and incomplete arguments are not executed

#### Scenario: A malformed call prevents batch emission
ID: `model.invalid-tool-args-refuse-batch`
- WHEN a stream completes one valid tool call and another with invalid arguments
- THEN no executable call or successful finish is emitted and the stream fails `ClassPermanent`
