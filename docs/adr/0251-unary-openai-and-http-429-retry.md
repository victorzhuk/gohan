# ADR-0251: Unary OpenAI completions and opt-in HTTP 429 retry

Status: accepted

## Context

Some governed clients already use ordinary, tool-free chat completions. Their providers can expose different behavior for the JSON and SSE request paths. Some clients also have a bounded policy for retrying an HTTP 429 before switching endpoints.

## Decision

Add an explicit unary OpenAI adapter mode. It uses the same governed request fields, credential checks and error classification, then decodes one bounded JSON response. A unary profile declares no streaming, tools or constrained output.

Expose an opt-in for same-endpoint retry when the provider classifies the failure as rate limited and reports HTTP status 429. Apply it only before any chunk and within the existing backoff and retry count.

## Consequences

Negative token totals or details are ignored on both OpenAI request paths. An earlier valid streaming report is preserved. Usage is estimated when the provider supplies no valid report.

Clients choose unary or streaming when constructing the OpenAI profile. A caller that wants one total attempt count across retries and fallbacks admits each provider call against its own operation budget. Existing clients retain the same stream wire format and rate-limit policy.
