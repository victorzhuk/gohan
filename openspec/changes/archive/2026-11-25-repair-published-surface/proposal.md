# Proposal

## Why

Published documentation and several ownership boundaries drifted from the current tree.

- `README.md` describes six adapters, planned M3/M4 modules, a missing `std.ExplainHandler`, and a missing OpenAPI adapter. `go.work` lists 17 adapters. `std/explain_handler.go`, `api/gohan.yaml`, and `adapter/httpapi/gen` exist.
- `docs/design/architecture.md` describes provider deciders and PostgreSQL sqlc inputs that do not ship. Its examples rule also describes an expected lint rule as if it enforced service wiring.
- `CHANGELOG.md` presents a retired local `v1.0.0` draft as a release. ADR-0173 records root `v0.2.0` as published at that decision, not `v0.3.0`. The architecture document and README later name `v0.3.0`; publication and links require evidence at implementation time.
- `docs/design/scenarios.md` presents a nil model in its smoke snippet. `core/build.go` reads model profiles during `Build`. The quickstart instead uses a scripted model, `std.Defaults()`, and memory stores.
- The examples import boundary recorded in archived `repair-post-m4-grill` decision 14 is not enforced. Its proposed global deny list also denies an example's own subpackages. The rule must distinguish self imports from sibling imports.
- `RequirePrompts` uses a hand-written switch that omits `TitleInstruction`, although `chains.PromptFields` enumerates it. `std/prompts.go` describes its subset as every model-facing field.
- Breaker and fallback duplicate the same failover table. `ModelError.Retryable` is a different predicate and includes rate limits, while `std/retry` retries only transient errors before the first chunk.
- The two 64 KiB output defaults have separate owners. Archived decision 13 records an approved neutral internal baseline and public policy wiring, not an already implemented `std.DefaultToolDefaults`.

## What Changes

- Correct README inventory, adapter pins, implemented status, OpenAPI, quickstart, archived hardening link, and task targets against current sources.
- Correct the architecture adapter matrix and PostgreSQL dependencies. Correct rule 5 to distinguish service wiring guidance from the examples import boundary. `repair-native-run-limits` alone owns the separate §4.2b limits correction.
- Mark the `v1.0.0` changelog entry as a retired draft without fabricating a release URL. Preserve historical entries and distinguish ADR-0173's dated identity from later verified releases.
- Replace the unsafe smoke snippet with the executable quickstart contract. Correct its catalog row to match assertions.
- Enforce the examples boundary: reject imports of root `internal` and other examples, allow an example's own packages and shared `examples/testinfra`. Include positive and negative fixtures.
- Share the failover class table within `std/route` without changing its behavior. Document `Retryable` by its actual class set, not as the same-endpoint retry policy.
- Resolve requested prompt fields from one `chains.PromptFields` enumeration per validation. Preserve unknown and empty field refusals. Document the middleware's actual subset.
- Implement archived decision 13: one immutable internal default baseline, standalone `NewTool` defaults, `std.DefaultToolDefaults` policy and preset wiring. Preserve `outputs.DefaultMaxOutput` and existing override behavior.
- Preserve tracked and local content. Git ignore rules do not exclude packages from Go traversal. Do not delete `yield` or scratch files as incidental hygiene.

## Capabilities

### New Capabilities

None. The example import boundary enforces an existing repository architecture rule. Its [acceptance fixtures](acceptance.md) exercise the examples lint command, not the library.

### Modified Capabilities

None. Prompt validation, failover behavior, and tool defaults implement existing contracts. Their regression tests preserve those contracts.

## Impact

`README.md`, `CHANGELOG.md`, `docs/overview.md`, `docs/design/{architecture,scenarios}.md`, `examples/.golangci.yml`, examples lint fixtures, `std/route`, `core/types/errors.go`, `core/native_flow.go`, `std/prompts.go`, `internal/tooldefaults`, `core/tool.go`, `std/outputs`, and `std` preset policy.

`std.DefaultToolDefaults` is a new public policy surface. Its exact representation must follow the archived decision without changing existing public contracts.
