# gohan — working in this repository

gohan is a Go library for building AI agent harnesses: core contracts, `std` policies, adapters (eino, adk-go, OpenAI, Anthropic, Postgres, Redis, MCP, …). The specification is the source of truth; code implements it scenario by scenario.

## Read in this order

1. `docs/overview.md` — purpose, principles, capability map, milestones, open questions.
2. `docs/design/architecture.md` — layering, core budget rule (§4.2a), repository layout.
3. `docs/design/types.md` — every normative identifier and the capability that defines it (generated).
4. The capability spec for the task at hand: `openspec/specs/<capability>/spec.md`.
5. The ADRs the spec cites (`docs/adr/`), only when the *why* matters for the change.

The archived monolith `docs/archive/gohan-spec-v0.13.md` is history, not a source.

## Rules

- **Core budget** (`architecture.md` §4.2a): `core/` holds ports, types, events, errors and the driver; defaults, matchers, presets and policy values live in `std/` except for the prescribed defaults and recorded exceptions in §4.2a; anything with a third-party dependency lives in `adapter/<name>/` as its own module. `core` is a package tree — `core/` is the driver package `gohan`, `core/types` is the floor (ADR-0139).
- **Contract tiers**: code blocks in a spec's *Contract* section are normative unless marked `(illustrative)`; prose rules are normative; requirements are normative.
- **Scenario binding**: a subtest covers a scenario when its name is exactly the ID: `t.Run("flow.plain-invoke", …)`. No comments, no tags. That subtest is the only owner by default. An approved multi-owner entry in `openspec/scenario_bindings.json` (`CONTEXT.md`) lists other packages and test paths that may carry the ID. `just spec-coverage` matches `openspec/scenarios.json` against `go test -json` subtests across the nineteen workspace legs in `tools/spec_legs.py`. `just spec-gate` gates the same matching at `M4` by default. Use `just spec-gate M1` to select `M1`.
- **Types index**: run `just spec-types` after editing any spec. It fails on duplicate or undefined identifiers.
- **Changes**: organise work as OpenSpec changes under `openspec/changes/<name>/` (`proposal.md`, `design.md`, `tasks.md`). A task is done when its listed scenario IDs, `just lint`, `just spec` and `just test` pass. CI runs the same nineteen workspace legs under the race detector through `just test-race`.
- **Compatibility**: `docs/design/compatibility.md` defines the v1 freeze. Ports grow only through optional interfaces. Handles may grow. `just api-check` gates releases.
- **Spec edits** require an ADR under `docs/adr/` (next number) and a regenerated `docs/design/types.md`.
- **New capability specs** require an approved proposal. Record candidates in the [backlog](docs/backlog.md). The temporary ADR-0098 freeze ended at M4 ([ADR-0244](docs/adr/0244-embedding-port.md)).
- **Code conventions**: Go 1.27.4 (`docs/design/go-baseline.md`), `log/slog` only, functional options, small interfaces, `errors.AsType`, no comments except *why* (and `// Deprecated:`), short error wraps (`"create user: %w"`), Conventional Commits. Never reference AI tooling, rule names or spec IDs in code or commit messages; scenario IDs appear only as subtest names.

## Commands

Use `just` 1.60.0. CI installs it with `extractions/setup-just@v4`. The `justfile` is the command inventory. Run `just` or `just --list` to list recipes and descriptions.

```
just lint   # golangci-lint across the workspace (depguard enforces the core budget)
just spec   # spec-types, then spec-ledger, then spec-gate at M4
just test   # go test -short across the root module, every adapter and examples
```

`just spec-gate` runs the nineteen workspace legs. Docker runs the PostgreSQL and Redis full lanes. `just live-engines` starts disposable engines for the live witnesses (`docs/design/testing.md`).

## Module

`github.com/victorzhuk/gohan`, Apache-2.0. Adapters: `github.com/victorzhuk/gohan/adapter/<name>`.
