# Proposal

## Why

`docs/design/compatibility.md:60` records the gap plainly: `task spec:types` "records the kind of every interface" but observes neither shipped method sets nor a change to one, so no gate fails today if a frozen port grows or loses a method (`docs/design/compatibility.md:70`). The generator `tools/gen_types_index.py` reads `openspec/specs/*/spec.md` only. It emits an `## Interfaces` table with a name, capability and kind, and never looks at a shipped package.

The tag-based gate does not cover this. `task api:check` compares a module against its own tag and only from `v1.0.0` (`tools/apicheck/main.go:134-160`), and it diffs two trees of one module, not the spec against the code. A port's method set can drift from the text that declares it while the tag comparison stays silent about the declaration, because the difference is between the spec and the shipped package, not between two tags of the package.

M2 recorded this as deliberately unimplemented and M4-facing (`openspec/changes/m2-api-freeze/design.md:24-26`, D1), whose Non-Goals list names the `spec:types` port-method-set generator clause as out of scope. This change implements it.

## What Changes

- `tools/apicheck` gains a `-dump-ports` mode. It reuses the shipped `loadPackages` type-checking path (`tools/apicheck/main.go:341-388`) and `packageSymbols` (`:594-640`), and prints one line per exported named interface type in the loaded module tree: the import path, the type name and the explicit method names from `interfaceShape` (`:803-826`). No comparison logic, no tag, no worktree.
- `tools/gen_types_index.py` parses the declared method set of every normative interface block in `openspec/specs/*/spec.md`, invokes `go run ./tools/apicheck -dump-ports` for the shipped sets, and emits a new `## Port method sets` table in `docs/design/types.md` with the declared set, the shipped set and a status per port.
- `task spec:types` fails when a port that ships both a declaration and a shipped interface loses or gains a method. The failure prints one named block per drifting port and exits nonzero, in the style the generator already uses for the error catalog and the collision checks.
- A normative port with no shipped declaration is reported as `not shipped` and does not fail. Such a port cannot have grown or lost a method; the M4 child that ships `PromptSource` moves that row to `match` from the first tree that carries the interface. `ForkSession` is a method on `Stores`, not an interface type, so it has no row.

**No requirement delta.** This change adds tooling over the existing specs. The first run found two normative interface blocks behind the shipped, frozen ports: `stores.Journal` omitted `Unknown` and `stores.SessionWorkspaceMeta` omitted `ImportWorkspaceMeta`, although both methods were already normative in the requirements' prose (`openspec/specs/stores/spec.md:418`, `:440`, and `func ImportWorkspaceMeta` at `:286`) and already ship. The change adds those two declaration lines and records the correction in ADR-0205. It writes no requirement text, changes no method set and adds no scenario id: the declaration correction restates what ships. The change therefore sets `skip_specs: true`, the pattern `m2-api-freeze`, `m2-sandbox-adapter-conformance` and `m2` use.

## Capabilities

### New Capabilities

- (none)

### Modified Capabilities

- (none)

The check adds no behaviour and no requirement. Every method set it compares is already normative: the port is frozen at v1 by `docs/design/compatibility.md:24` and the interface block that declares it. No capability boundary is crossed.

## Impact

Affected files: `tools/gen_types_index.py` (the port parser, the shipped-set join and the drift report), `tools/apicheck/main.go` and `tools/apicheck/main_test.go` (the `-dump-ports` mode), `docs/design/types.md` (the generated `## Port method sets` table), `docs/design/compatibility.md` (the two gap lines and the `spec:types` paragraph), and `openspec/specs/stores/spec.md` with `docs/adr/0205-declarations-sync-with-shipped-ports.md` (the two stale declaration lines the check found). No port method set and no scenario changes.

`task spec:types` gains a Go toolchain dependency: it runs `go run ./tools/apicheck -dump-ports`. A machine without the toolchain fails the task loudly rather than skipping the check.

No migration: the check reads what already ships. No frozen port gains or loses a method.

One ADR, `docs/adr/0203-port-method-set-check.md`, records the check, its failure mode and the fact that no frozen port changes.
