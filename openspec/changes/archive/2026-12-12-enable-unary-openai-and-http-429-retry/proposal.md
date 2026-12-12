## Why

Clients using tool-free JSON completions need a governed OpenAI adapter without changing their provider requests. Clients with bounded HTTP 429 retries need the same endpoint to remain eligible when explicitly configured.

## What changes

- Add tool-free unary JSON completion handling to the OpenAI adapter.
- Add an opt-in retry option for classified HTTP 429 responses before the first chunk.

## Impact

Root retry policy and OpenAI adapter. Core port signatures and default streaming and rate-limit behavior stay intact.
