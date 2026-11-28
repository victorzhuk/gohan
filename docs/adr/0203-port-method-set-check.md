# ADR-0203: Port method-set check from the spec interface blocks

Date: 2026-11-17
Status: Proposed (m4-spec-types-portcheck)

## Context

`docs/design/compatibility.md:60` states what `task spec:types` is supposed to do: it "records the kind of every interface; after the freeze tag it fails when a port's method set changes". The parenthetical records the truth: "not yet implemented — the generator reads the capability specs, not the shipped packages". `docs/design/compatibility.md:70` states the consequence without hedging: "No gate would fail today if a frozen port grew or lost a method."

`tools/gen_types_index.py` walks `openspec/specs/*/spec.md`, reads every fenced `go` block and writes `docs/design/types.md`. Its `## Interfaces` table carries a port's name, capability and kind, and nothing else. The declared method set sits in the same block the generator already parses; the shipped method set sits in the module tree; nothing joins them.

`task api:check` does not cover the gap. It diffs one module against its own tag and fails only from `v1.0.0` (`tools/apicheck/main.go:134-160`). Its two inputs are two trees of the same module, so a spec that declares a method the shipped interface lacks is outside its comparison.

`m2-api-freeze` recorded the check as deliberately unimplemented and M4-facing (`openspec/changes/archive/2026-11-17-m2-api-freeze/design.md:24-26`, D1); its Non-Goals name "the `spec:types` port-method-set generator clause (`docs/design/compatibility.md:38`, M4-facing)". This records the implementation.

## Decision

### The check reads the normative interface blocks and the shipped tree

The declared method set comes from the `type <Name> interface { ... }` declarations inside the normative fenced `go` blocks of `openspec/specs/*/spec.md` — the same scan that fills the `## Interfaces` table. Illustrative blocks are skipped, because illustrative-tier types may still change before the freeze (`docs/design/compatibility.md:68`). The handles `Conversation` and `Flow` are skipped, because a handle may gain methods (`docs/design/compatibility.md:25`).

The shipped method set comes from `tools/apicheck`, which already type-checks a module tree and extracts method sets. A new `-dump-ports` mode reuses `loadPackages` (`tools/apicheck/main.go:341-388`) and prints one line per exported named interface type: import path, type name and the sorted explicit method names from `interfaceShape` (`:803-826`). Embedded interfaces contribute no member, matching the shipped render.

### `task spec:types` fails on drift

`tools/gen_types_index.py` emits a `## Port method sets` table into `docs/design/types.md` with the declared set, the shipped set and a status per port. `match` means both sets are present and equal, `not shipped` means the spec declares a port the tree does not ship, and `drift` means both are present and differ. Only `drift` fails.

A `drift` run prints one named block per port — the capability, the spec file and its declared names, the shipped import path and its names, then one `shipped but not declared:` or `declared but not shipped:` line per differing name — and exits 1, the style the error-catalog and collision checks already use.

### No frozen port changes

Every method set the check compares is frozen at v1 as it ships. The change adds a printer to `tools/apicheck` and a join to the generator. It adds, removes and retypes no port method, introduces no optional interface and touches no adapter.

## Consequences

- `docs/design/compatibility.md:60` and `:70` change from "not yet implemented" to the implemented check and its failure mode. The `api/gohan.yaml` gap at `:69` is untouched.
- `task spec:types` gains a Go toolchain dependency: it runs `go run ./tools/apicheck -dump-ports`. A tree that does not type-check, or a machine without the toolchain, fails the task loudly instead of skipping the check.
- A normative port that ships no interface reads `not shipped` and stays green; the M4 children that ship `PromptSource` and `ForkSession` move those rows to `match` from the first tree that carries the interface.
- A removed shipped port escapes the membership check and stays `not shipped`; `task api:check` covers that case as a removal against the port's tag. The two gates divide the work: membership here, removal and signature drift at the tag.
- `task spec`, which runs `spec:types` then `spec:gate`, carries the drift gate through `spec:types` alone. `task api:check` output is unchanged by the new mode.

## References

- `docs/design/compatibility.md:60` — the gap this closes.
- `docs/design/compatibility.md:55`, `:60`, `:69`, `:70` — the `api:check` tag comparison, the `spec:types` clause and the two recorded gaps.
- `tools/gen_types_index.py` — the `ifaces` scan and the `HANDLES` classification the declared-set extractor extends.
- `tools/apicheck/main.go:341-388`, `:594-640`, `:803-826` — `loadPackages`, `packageSymbols` and `interfaceShape`, the machinery `-dump-ports` reuses.
- `tools/package_map.json` — the capability-to-package map used to locate the shipped package in the drift report.
- `openspec/changes/archive/2026-11-17-m2-api-freeze/design.md:24-26` — D1, which recorded the clause as unimplemented and M4-facing.
