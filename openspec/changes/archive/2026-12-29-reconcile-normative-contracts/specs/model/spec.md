## ADDED Requirements

### Requirement: HTTP 429 retry exception and media middleware ownership

The model retry requirement MUST state the explicit opt-in exception for same-endpoint HTTP 429 retries (`chains` `WithHTTP429Retry`), while keeping the default policy fail-over-only on `ClassRateLimited`. `model` MUST state that `EmbedFunc`, `EmbedMiddleware`, `TranscribeFunc`, and `TranscribeMiddleware` types are owned by `core/chains`, while `std` ships the middleware constructors.

#### Scenario: Model retry and middleware ownership match chains and std
ID: `model.retry-exception-and-chains-ownership`
- **WHEN** `openspec/specs/model/spec.md` is read alongside `openspec/specs/chains/spec.md` and `core/chains`
- **THEN** the opt-in HTTP 429 retry exception matches `WithHTTP429Retry` and embedding/transcription middleware type ownership matches `core/chains`
