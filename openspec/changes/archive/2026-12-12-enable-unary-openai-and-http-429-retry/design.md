## Design

Share OpenAI request assembly, transport and error normalization across both wire modes. Unary mode sets the wire stream flag to false, omits stream options, bounds and decodes the JSON body, and yields text, finish and usage through the existing iterator.

Retry HTTP 429 only when the caller enables the option and the error carries the rate-limit class. Apply the existing backoff and retry count before any emitted chunk.

See [ADR-0251](../../../docs/adr/0251-unary-openai-and-http-429-retry.md).
