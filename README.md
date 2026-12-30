<p align="center">
  <img src="assets/logo_wide.png" alt="gohan — a blue Go gopher with a rice bowl beside the project wordmark" width="760" style="max-width:100%;height:auto">
</p>

<h1 align="center">gohan</h1>

<p align="center">
  <a href="https://github.com/victorzhuk/gohan/actions/workflows/ci.yml"><img src="https://github.com/victorzhuk/gohan/actions/workflows/ci.yml/badge.svg" alt="CI: spec, lint, test, security, api-check, bench"></a>
  <a href="https://pkg.go.dev/github.com/victorzhuk/gohan/core"><img src="https://pkg.go.dev/badge/github.com/victorzhuk/gohan/core.svg" alt="Go Reference"></a>
  <img src="https://img.shields.io/badge/go-1.27.4-00ADD8?logo=go&logoColor=white" alt="Go 1.27.4">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache-2.0"></a>
</p>

<p align="center">Structure and governance for AI features in Go services — boundaries, identity, durability, approvals, telemetry — with loop execution and providers left to adapters.</p>

**Status:** Early development, not production ready. Core contracts, driver components, memory stores, governance building blocks, and offline examples are implemented. The public governed native-agent path (`Build` + `WithNativeAgent` + `NewNativeConversation`), `Stack.Explain`, and its HTTP surface `std.ExplainHandler` are implemented. Integration and compatibility review is open. See the [hardening review and next plan](openspec/changes/archive/2026-10-05-m0-hardening/plan.md). Requires Go 1.27.4.

## Install

Install root `v0.4.8` from an existing Go module.

```sh
go get github.com/victorzhuk/gohan/core@v0.4.8
```

Import `github.com/victorzhuk/gohan/core` for the framework and `github.com/victorzhuk/gohan/std` for defaults. Optional integrations are separate modules with independent versions. The root release does not publish them.

Before v1, breaking changes are possible. See the [v0.4.8 release notes](CHANGELOG.md#048---2026-12-13), [v0.4.7 release notes](CHANGELOG.md#047---2026-12-11), [v0.4.6 migration notes](CHANGELOG.md#046---2026-12-10), [v0.4.5 release notes](CHANGELOG.md#045---2026-12-03), [v0.4.4 release notes](CHANGELOG.md#044---2026-12-03), [v0.4.3 migration notes](CHANGELOG.md#043---2026-12-01), [v0.4.2 migration notes](CHANGELOG.md#042---2026-11-30), [v0.4.1 migration notes](CHANGELOG.md#041---2026-11-29), [v0.4.0 migration notes](CHANGELOG.md#040---2026-11-28), and [compatibility policy](docs/design/compatibility.md).

- [Quickstart](#quickstart)
- [What is implemented](#what-is-implemented)
- [Adapter status](#adapter-status)
- [Modules](#modules)
- [Recipes](#recipes)
- [Where to read](#where-to-read)
- [Compatibility review: pending](#compatibility-review-pending)

## Quickstart

Run the quickstart from a repository checkout with Go 1.27.4 or newer. A cold build may need module proxy access to fetch dependencies. Once built, the example needs no network, API key or provider account. It appends a user message to a memory session log, drives one scripted turn through `gohan.Drive`, streams text deltas and persists the assistant reply.

```
timeout 2m go -C examples run ./quickstart
```

Expected output: `Hello, quickstart!`

The same run is asserted in CI by `TestQuickstartOffline` in `examples/quickstart/main_test.go`. The run registers a flow definition with `gohan.WithNativeAgent` and drives it through the conversation returned by `gohan.NewNativeConversation` — the shipped governed native path, not a hand-written `runtime.Stepper`.

## What is implemented

M0 task-list scope, in the root module unless noted:

- **Driver** — `Build`, `Stack`, `Drive`/`DriveResume`, `NewTool`, recovery, inspection, health probes and shutdown. Construction and governance integration remain under review.
- **Value types and ports** — messages and blocks, `Principal` and scopes, run trees, events, error classes, and the store ports. `core/types` holds the shared types; `core` holds the driver; `std` holds the recommended behavior.
- **Flow seams** — `Flow[In, Out]`, `FlowFunc` and `Conversation`, with attach/detach runs, steer, continue and mailbox delivery.
- **Runtime contract** — the `Stepper`/`Runtime` interface, the governed native execution path (`WithNativeAgent` registration, `NewNativeConversation`, per-run ledger, sequential approvals), plus batch and schedule execution helpers. A service registers a flow definition; the driver runs it.
- **Governance** — the permission gate and approval round-trip in `core/permission`; in `std`: the canonical model and tool chains with gating, guards, journal, shield, structured output with validate/repair, prompts, and presets (`Interactive`, `Agentic`, `Batch`). These pieces are wired into the driver's governed native execution path: a definition registered with `Build` resolves its chains, prompts, tool definitions and limits once, `NewNativeConversation` returns a `Conversation` over that resolution, and `Stack.Explain` projects it without spending a run.
- **Durability and recovery** — run leases with generation ownership, checkpoints as a versioned envelope, `Replay` resume, and the memory stores for sessions, checkpoints, journal, runs, audit log and event log.
- **Telemetry** — a dependency-free emission port in `core/types` and backend mappings in `std/telemetry`. `adapter/otel` implements OpenTelemetry export. Other adapters may depend on OpenTelemetry APIs through their generated transport, as `adapter/httpapi` does. Core and std import no third-party package.
- **Testing** — `testkit/gohantest` (scripted model, cassettes, fakes, fault injection, leak checks), `testkit/conformance` and `testkit/storetest` suites.

Current boundaries: `std/flow.Extract` and `Classify` do more than a bare model call: each derives a strict schema, decodes, validates through `std/structured`, and spends a bounded repair turn (`WithRepairs`, one by default) before failing — `Extract` returns the typed value only after validation passes, and `Classify` fails as a permanent model error once the label set is missed. What they do not carry is the full documented governance seam: each resolves a governed model call from the Stack and the named profile (`Stack.RecipeModel` returns the `RecipeCall`); `flow.WithFlow` selects a flow whose model chain, instruction, output ceiling and limits govern the call through `Stack.RecipeModelFor`. Each recipe takes its repair instruction from the resolved prompt set (`chains.PromptSet.RepairInstruction`, overridable per stack), but the recipe runs a bare model call — no journal, guard, shield or permission step, and no tool is offered to the call. `Stack.Explain` projects the resolved configuration — profile, chains' steps, limits, prompts, release — from a flow name or handle with zero provider calls. `std.ExplainHandler` serves that projection over HTTP.

## Adapter status

No adapter module remains planned: all listed adapters are on disk. Release status is determined per adapter; see [architecture](docs/design/architecture.md#43-adapter-roles) for roles and limitations. Release readiness is three separate facts per adapter: the root version its `go.mod` pins, the root version `just adapters-verify` requires, and the verifier's status. `just adapters-verify -- -list` prints the status, and [architecture §5](docs/design/architecture.md#5-repository-layout-and-modules) records all three.

## Modules

`go.work` contains the root module, 17 adapter modules and `examples/`. Core and std are in the root module and have only standard-library dependencies. Each adapter has its own module and third-party dependencies.

The latest root release is [`v0.4.8`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.8). Adapter tags use their module-directory prefix and release independently. [Architecture §5](docs/design/architecture.md#5-repository-layout-and-modules) tracks checkout pins and verifier status. Examples remain a development workspace consumer.

These published adapter versions built in fresh modules using the public Go proxy. ADK Go, Anthropic, Eino and OpenAI require root `v0.4.6`, and the other listed releases require `v0.4.1`.

OpenAI `v0.1.4` adds unary completions, streaming usage observation, and negative reported token count handling on top of the `v0.1.2` stream wire repair. See the [publication history](docs/design/compatibility.md#versions-and-timeline).

Eino `v0.1.2` adds `NewForeignModel` and upgrades the Eino dependency to `v0.9.23`. Wrapped models must end their streams when the call context is cancelled. See the [adapter guide](docs/design/adapters.md).

| Adapter | Install |
|---|---|
| ADK Go (requires root `v0.4.6`) | `go get github.com/victorzhuk/gohan/adapter/adkgo@v0.1.2` |
| AG-UI | `go get github.com/victorzhuk/gohan/adapter/agui@v0.1.1` |
| Anthropic (requires root `v0.4.6`) | `go get github.com/victorzhuk/gohan/adapter/anthropic@v0.1.2` |
| CEL | `go get github.com/victorzhuk/gohan/adapter/cel@v0.1.1` |
| Docker | `go get github.com/victorzhuk/gohan/adapter/docker@v0.1.1` |
| Eino (requires root `v0.4.6`) | `go get github.com/victorzhuk/gohan/adapter/eino@v0.1.2` |
| HTTP API | `go get github.com/victorzhuk/gohan/adapter/httpapi@v0.1.1` |
| Jev | `go get github.com/victorzhuk/gohan/adapter/jev@v0.1.0` |
| Langfuse | `go get github.com/victorzhuk/gohan/adapter/langfuse@v0.1.0` |
| Lispico | `go get github.com/victorzhuk/gohan/adapter/lispico@v0.1.0` |
| MCP | `go get github.com/victorzhuk/gohan/adapter/mcp@v0.1.2` |
| OpenAI (requires root `v0.4.6`) | `go get github.com/victorzhuk/gohan/adapter/openai@v0.1.4` |
| OpenFeature | `go get github.com/victorzhuk/gohan/adapter/openfeature@v0.1.0` |
| OpenTelemetry | `go get github.com/victorzhuk/gohan/adapter/otel@v0.1.1` |
| Redis | `go get github.com/victorzhuk/gohan/adapter/redis@v0.1.0` |

All 15 listed adapter versions passed public Go proxy consumer builds across their respective release waves. PostgreSQL is withheld after its isolated migration test timed out in hosted CI. E2B is withheld because conformance needs a live credential and network transport.

## Recipes

Install [`just`](https://just.systems/) 1.60.0. CI uses `extractions/setup-just@v4` to install that version. The `justfile` is the command inventory. Run `just` or `just --list` to list recipes.

```
just spec             # spec-types, then spec-ledger, then spec-gate
just spec-types       # regenerate docs/design/types.md; fails on duplicate or undefined identifiers
just spec-coverage    # scenarios without a subtest, and subtests named like an unregistered ID
just spec-gate        # coverage gate across every module in the workspace; defaults to M4
just api-check        # check generated HTTP API and compare modules with their newest reachable stable tags before HEAD
just adapters-verify  # verify isolated adapters without tagging or publishing
just lint             # golangci-lint, examples import-boundary check, postgres and redis legs
just test             # short tests across root, adapters and examples
just examples-test    # the examples module only
just test-race        # -race, -timeout 10m
just tools-test       # the Python gate tools' own unittest suite
just examples-run     # run each shipped example main offline
just bench            # benchmarks once each
just bench-gate       # base/head performance regression gate
```

Pass recipe arguments by position. For example, `just spec-gate M1` selects a milestone, `just test TestFoo ./core/...` sets the test filter and root package, `just test-properties 50` sets the draw count, and `just bench-gate main HEAD` sets the base and head. Put forwarded flags after `--`, as in `just lint -- --fix`, `just spec-coverage -- --registry path/to/scenarios.json`, or `just adapters-verify -- -mod adapter/otel`.

A scenario ID is the exact subtest name that covers it. `just spec-coverage` reports both directions: a registered scenario with no subtest, and a subtest named like an unregistered ID.

## Where to read

- [docs/overview.md](docs/overview.md) — purpose, principles, capability map, milestones, open questions
- [docs/design/architecture.md](docs/design/architecture.md) — layering, the core budget rule, repository layout, release rules
- [docs/design/types.md](docs/design/types.md) — generated index of every normative type, function and sentinel error
- [docs/design/api-review-m0-5.md](docs/design/api-review-m0-5.md) — the M0.5 review record and the v1-candidate declaration
- [docs/design/compatibility.md](docs/design/compatibility.md) — normative compatibility policy
- [docs/design/scenarios.md](docs/design/scenarios.md) — reference scenarios and the example catalog
- [openspec/specs/&lt;capability&gt;/spec.md](openspec/specs/) — the contracts, with scenario IDs that are also test names
- [docs/adr/](docs/adr/) — the architecture decision records
- [AGENTS.md](AGENTS.md) — how to work in this repository, for humans and agents alike
- [CHANGELOG.md](CHANGELOG.md) — released changes, Keep a Changelog format

## Compatibility review: pending

The v1-candidate declaration is a shape decision, not a passed gate. Read it as pending review in three specific ways.

- **HTTP API schema and generated code must agree.** `just api-check` regenerates `adapter/httpapi/gen` from `api/gohan.yaml` and fails on divergence. This check does not publish the adapter.
- **A module with no tag before HEAD is skipped, not compared.** `just api-check` prints that it skipped the module. The recipe exits 1 when no module was compared, and a release run exits 1 when the released module has an earlier tag but no baseline.
- **Workspace success is not release verification.** `just adapters-verify` checks published dependencies and runs full conformance on isolated adapter copies with `GOWORK=off`. CI's `release-verify` job runs the sweep with Docker fixtures. The recipe reports pending and blocked modules separately and creates no tag or publication.

## A note on exactly-once

Tool effects are deduplicated through the journal and the store contracts: a `CallKey` fingerprint, a journal reservation, and a store whose concurrency guarantees are part of the port contract, not of this README. The guarantees a deployment actually gets depend on the store implementation it supplies and on how the two compose — the ports state the obligation, the implementation discharges it. `testkit/storetest` is the suite that checks a store against that obligation.

## License

Apache-2.0. See [LICENSE](LICENSE).
