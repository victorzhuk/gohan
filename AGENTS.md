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
- **Scenario binding**: a scenario is covered by a subtest whose name is exactly its ID — `t.Run("flow.plain-invoke", …)`. No comments, no tags. By default that subtest is the only owner; an approved multi-owner entry in `openspec/scenario_bindings.json` (`CONTEXT.md`) lists the packages and test paths that may also carry the ID. `task spec:coverage` matches `openspec/scenarios.json` against `go test -json` subtests across the nineteen workspace legs that `tools/spec_legs.py` runs. `task spec:gate` runs the same matching as a gate at milestone `M4` by default (`GATE=` overrides).
- **Types index**: after editing any spec run `task spec:types`; it fails on duplicate or undefined identifiers.
- **Changes**: work is organised as OpenSpec changes under `openspec/changes/<name>/` (`proposal.md`, `design.md`, `tasks.md`). A task is done when its listed scenario IDs pass, `task lint`, `task spec` (types index, ledger, then the `M4` gate) and `task test` (`-short`) are green. CI runs the same nineteen legs under the race detector through `task test:race`.
- **Compatibility**: `docs/design/compatibility.md` — ports are frozen at v1 and grow only through optional interfaces; handles may grow; `task api:check` gates releases.
- **Spec edits** require an ADR under `docs/adr/` (next number) and a regenerated `docs/design/types.md`.
- **New capability specs** require an approved proposal. Record candidates in the [backlog](docs/backlog.md). The temporary ADR-0098 freeze ended at M4 ([ADR-0244](docs/adr/0244-embedding-port.md)).
- **Code conventions**: Go 1.27.4 (`docs/design/go-baseline.md`), `log/slog` only, functional options, small interfaces, `errors.AsType`, no comments except *why* (and `// Deprecated:`), short error wraps (`"create user: %w"`), Conventional Commits. Never reference AI tooling, rule names or spec IDs in code or commit messages; scenario IDs appear only as subtest names.

## Commands

`Taskfile.yml` is the command inventory: `task --list` prints every target with its description. The definition of done names three of them.

```
task lint   golangci-lint across the workspace (depguard enforces the core budget)
task spec   spec:types, then spec:ledger, then spec:gate (M4 by default, GATE= overrides)
task test   go test -short across the root module, every adapter and examples
```

`task spec:gate` runs the nineteen workspace legs. It needs Docker for the PostgreSQL and Redis full lanes and the disposable engines from `task live:engines` for the live witnesses (`docs/design/testing.md`).

## Module

`github.com/victorzhuk/gohan`, Apache-2.0. Adapters: `github.com/victorzhuk/gohan/adapter/<name>`.
