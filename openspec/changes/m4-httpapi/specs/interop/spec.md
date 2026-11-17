# interop delta

## ADDED Requirements

### Requirement: Generated HTTP API document and divergence check

`api/gohan.yaml` (OpenAPI 3.1) MUST be the source of truth. The server MUST be generated with ogen v1.25.0 and the generated code committed. Handlers MUST only translate requests and responses. `task api:check` MUST fail when the document and the generated server diverge, including a missing artifact or a generation failure; it retains the existing tagged-module comparison.

#### Scenario: OpenAPI matches handlers
ID: `interop.http-openapi-matches-handlers`
- WHEN `task api:check` runs with a route added to the server but not to `api/gohan.yaml`, or the committed generated server differs from a fresh regeneration
- THEN the check fails naming the route or the divergent generated file, and `api/gohan.yaml` enumerates exactly these resources: `POST /sessions/{id}/runs` (`Send`; `mode=stream|background|wait`), `POST /sessions/{id}/continue`, `POST /runs/{id}/resume`, `POST /runs/{id}/cancel`, `GET /runs/{id}/events?after=<seq>` (SSE, `id:` = `Seq`, `Last-Event-ID` reattaches), `GET /runs/{id}` (`Inspect`), `GET /sessions`, `PATCH /sessions/{id}` (`UpdateSession`), `POST /sessions/{id}/fork`, `DELETE /sessions/{id}`, `POST /feedback`, `POST /sessions/{id}/control/{takeover|handback|message}`, `PUT`/`DELETE /sessions/{id}/hold`, `GET /flows/{name}/explain`, `POST /flows/{name}/invoke`, `DELETE /subjects/{id}` (`EraseSubject`), `GET /memory/{subject}`, `GET /healthz`, `GET /readyz`

### Requirement: HTTP operation semantics

The HTTP adapter MUST implement streaming and reattachment, multitask handling, idempotency and problem responses. `Idempotency-Key` becomes `WithIdempotencyKey`. A background run's webhook override passes `EgressPolicy`. Without a multitask header, a live run answers `409 gohan.run_active`. The adapter MUST NOT queue requests server-side.

#### Scenario: stream and reattach
ID: `interop.http-send-stream-reattach`
- WHEN a client streams `POST /sessions/{id}/runs?mode=stream`, drops after event 17 and calls `GET /runs/{id}/events` with `Last-Event-ID: 17`
- THEN events from `Seq` 18 arrive without gap or duplicate

#### Scenario: multitask header
ID: `interop.http-multitask-header`
- WHEN a `Send` arrives during a live run with `X-Gohan-Multitask: steer`
- THEN the message is applied through `Steer` and the response is `202` with the run id; without the header the response is `409 gohan.run_active` with `Retry-After`

#### Scenario: problem json
ID: `interop.http-problem-json`
- WHEN `DELETE /sessions/{id}` hits a held session
- THEN the response is `409 application/problem+json` with `type: https://gohan.dev/problems/gohan.session_held`

### Requirement: HTTP health bindings

`GET /healthz` MUST answer 200 while the process runs. `GET /readyz` MUST return the JSON report from `Stack.Health(ctx)`, with status 200 when `Ready` is true and 503 otherwise. The existing runtime readiness scenarios MUST have subtests in `adapter/httpapi`.

#### Scenario: readiness false on schema skew
ID: `runtime.readyz-false-on-schema-skew`
- WHEN the Postgres schema is older than the release supports
- THEN `Health` reports `postgres` not OK naming `ErrSchemaTooOld`, `Ready` is false and `/readyz` answers 503

#### Scenario: readiness false during shutdown
ID: `runtime.readyz-false-during-shutdown`
- WHEN `Shutdown` has begun while runs drain
- THEN `/readyz` answers 503 and `/healthz` still answers 200 until the process exits
