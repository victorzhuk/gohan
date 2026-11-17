# Design

## Context

`task spec:types` runs `python3 tools/gen_types_index.py` (`Taskfile.yml:9-12`). The generator walks `openspec/specs/*/spec.md`, reads every fenced `go` block, and writes `docs/design/types.md`: a `## Types` table, `## Functions`, `## Constants`, `## Sentinel errors`, `## Interfaces`, and the invariant sections that fail the run (`## Undefined identifiers`, `## Duplicate definitions`, the error-catalog coverage check, the package collision check).

The `## Interfaces` table is the port inventory. The generator classifies each interface block by name: `Conversation` and `Flow` are `handle`, every other name is `port` (`tools/gen_types_index.py`, `HANDLES`). `docs/design/compatibility.md:24-25` states the rule the table exists for: "a *port* is implemented by users or adapters and is frozen at v1 (new capability comes as an optional interface); a *handle* is implemented by gohan only and may gain methods."

The generator records the port's *name* and stops. `docs/design/compatibility.md:60` records the consequence: `task spec:types` "fails when a port's method set changes (not yet implemented — the generator reads the capability specs, not the shipped packages)". Line `:70` states it without hedging: "No gate would fail today if a frozen port grew or lost a method."

`tools/apicheck` already type-checks a module tree and extracts method sets. `loadPackages` walks the tree, parses every package and type-checks the graph (`tools/apicheck/main.go:341-388`). `packageSymbols` returns one `symbol` per exported object, keyed `type <Name>` for a named type and `method (<Recv>) <M>` for each exported method of a named type (`:594-640`). `interfaceShape` renders a named interface's explicit methods sorted by name, and deliberately omits embedded interfaces ("embedded interfaces contribute no textual member, matching their structural satisfaction by implementers", `:803-826`). That render is what `shapeSymbol` stores on the `type <Name>` symbol.

The gap this change closes is a join: the spec declares the method set, the shipped package carries it, and nothing compares the two.

## Goals / Non-Goals

Goals:

- A `## Port method sets` table in `docs/design/types.md`, one row per normative port, carrying the declared and the shipped method sets side by side in shipped order.
- `task spec:types` exits nonzero when a port that has both a declaration and a shipped interface gains or loses an explicit method.
- One named, readable failure block per drifting port, in the generator's existing failure style.
- Extraction reuses `tools/apicheck`'s shipped type-checking path; no second Go type walker.

Non-Goals:

- No comparison of method signatures. The spec renders illustrative shape; the frozen property at v1 is method-set membership, and `task api:check` already fails a signature change against the port's tag (`tools/apicheck/main.go:134-160`, `docs/design/compatibility.md:55`).
- No new scenario id and no requirement change: the change observes existing declarations and corrects the two interface blocks that lag them (`docs/adr/0205-declarations-sync-with-shipped-ports.md`).
- No change to any frozen port's method set, no new optional interface and no adapter code.
- `task api:check` and its tag comparison are untouched. `-dump-ports` takes no tag and creates no worktree.

## Decisions

### D1 — A `-dump-ports` mode on `tools/apicheck`, reusing `loadPackages`

`run` gains a boolean flag `-dump-ports` (`tools/apicheck/main.go:39-41`). When set, the flag short-circuits before the `-tag` requirement: the command calls `loadPackages(*dir, modModeReadOnly)` and prints one tab-separated line per exported named interface type in the loaded tree, then returns. `-dir` keeps its default `.`.

The extraction walks the loaded packages' scopes. For each `*types.TypeName` whose type is a named interface, the mode prints the package's import path, the type name and the explicit method names from `it.ExplicitMethod(i)`, sorted, matching the sorted order `interfaceShape` uses (`tools/apicheck/main.go:803-826`). Embedded interfaces contribute no member, exactly as `interfaceShape` renders them, so the shipped set and the apicheck render agree by construction.

The mode is a printer, not a comparator: it loads one tree, applies no `apiExceptions` entry and reports no breakage. Its output is stable across runs because the scope iteration and the method list are both sorted.

### D2 — The generator reads the normative interface blocks

The declared method sets come from the same scan that fills the `## Interfaces` table: the declarations matched by `^type (\w+)(?:\[[^\]]*\])? interface \{` inside the fenced `go` blocks of `openspec/specs/*/spec.md` (`tools/gen_types_index.py`, the `ifaces` loop). The extractor reads the block body up to its closing brace and takes the method lines, in declaration order, skipping comment lines and lines that name an embedded interface or a non-interface declaration.

Two filters apply:

- **Tier.** A block whose text carries `(illustrative)` is skipped, the same marker the generator uses to set the tier of every row. `docs/design/compatibility.md:68` states the reason: illustrative-tier types may still change before the freeze.
- **Kind.** A name in `HANDLES` (`Conversation`, `Flow`) is a handle and is skipped, because a handle may gain methods (`docs/design/compatibility.md:25`).

A port's declaration is therefore the explicit method names in its normative interface block, keyed by the type name. The existing `## Duplicate definitions` check guarantees the name is unique across specs, so the type name is the join key.

### D3 — The join and the table

The generator joins the declared set to the shipped set from `go run ./tools/apicheck -dump-ports` on the type name. It accepts `--port-dump <file>` to read dump text instead of running the command; `task spec:types` uses the default path. `tools/package_map.json` maps a capability to its leaf package (for example `runtime` to `runtime`, `stores` to `stores`), which locates the shipped package for the report; the join itself is by name.

A shipped name can appear in more than one package: `Waker` ships in `core` and in `std/permission`. The join prefers the candidate whose import-path basename matches the capability's `package_map` entry, then the shallowest import path, then lexicographic order. It never disambiguates by method-set equality, which would hide the drift it exists to find.

`docs/design/types.md` gains a `## Port method sets` section after `## Interfaces`:

| Port | Capability | Spec methods | Shipped methods | Status |
|---|---|---|---|---|
| `Runtime` | `runtime` | `Drive`, `Resume` | `Drive`, `Resume` | match |

Status is one of three values:

- `match` — both sets are present and equal.
- `not shipped` — the spec declares the port but the loaded tree carries no interface type of that name. Such a port has neither grown nor lost a method. The M4 child that ships `PromptSource` moves that row to `match` from the first tree that carries the interface; `ForkSession` is a method on `Stores`, not an interface type, so it has no row.
- `drift` — both sets are present and differ. This status fails the run.

### D4 — The failure mode

`task spec:types` fails when any row is `drift`. The generator prints one block per drifting port and exits 1, the shape the error-catalog and collision checks already use:

```
port method-set drift: Runtime (capability runtime)
  spec    openspec/specs/runtime/spec.md: Drive, Resume
  shipped github.com/victorzhuk/gohan/core/types: Drive, Resume, Cancel
  shipped but not declared: Cancel
```

A member present in the spec and absent from the shipped tree is printed as `declared but not shipped: <name>`. Both directions print. The final summary line the generator already prints gains a `port-drift:` key listing the drifting port names, so a CI log tail carries the names without the blocks.

The check is silent on the `spec` and `api:check` legs beyond the nonzero exit: `task spec` runs `spec:types` then `spec:gate` (`Taskfile.yml`, the `spec` task), and `spec:types` alone carries the drift gate.

### D5 — Shipped sets come from the root module

`-dump-ports` defaults its `-dir` to `.`, the root module, which is where every port interface type is declared. An adapter module implements a port; it does not redeclare the interface, so its method sets add nothing to the frozen set. The task invokes the mode once for the root module.

## Frozen contracts

The shapes this change freezes, for task 1.2:

- **The `-dump-ports` line format.** `<import path>\t<TypeName>\t<comma-separated sorted method names>`, one line per exported named interface type, no header, no trailing blank line. The generator parses exactly this.
- **The join key.** The spec interface type name. Names stay unique across specs; a duplicate fails the existing `## Duplicate definitions` check before the join runs.
- **The failure text.** `port method-set drift: <Name> (capability <cap>)`, then the `spec` line with the spec file path and the declared names, then the `shipped` line with the import path and the shipped names, then one `shipped but not declared:` or `declared but not shipped:` line per differing name.
- **The status vocabulary.** `match`, `not shipped`, `drift`. Only `drift` fails.
- **No port method change.** Every method set this change compares is frozen at v1 as it ships. The change adds a printer and a comparison; it adds, removes and retypes no method.

The change corrects two declaration blocks to match shipped code; it adds no requirement, no scenario id and no delta, and carries ADR-0205 as its amendment pointer.

## Risks

- **`task spec:types` gains a Go dependency.** The task was pure Python. A tree that does not type-check, or a machine without the toolchain, now fails `spec:types` instead of skipping the check. This is the intended direction: a loud failure beats a silent pass. The `-dump-ports` mode reports a load error the way `run` already reports one.
- **A never-shipped normative port stays `not shipped`.** The membership check cannot fail a port that has no shipped interface, so a deleted shipped port escapes it. `task api:check` covers that case: a removed interface type is a removal against the port's tag (`tools/apicheck/main.go:249-284`). The two gates are complementary, and the design states the division rather than widening `spec:types` into a removal check.
- **A port retyped to a non-interface also reads `not shipped`.** `-dump-ports` prints interface types only, so a shipped port retyped to a struct or alias produces no line and the row reads `not shipped` rather than `drift`. The same `task api:check` removal check covers it from the tag on; the dump format does not grow a non-interface marker for this case.
- **Signature drift is not caught here.** A port whose method keeps its name and changes its signature is `match` in this table and a break in `task api:check` from the tag on. Stated in the Non-Goals so a reader does not read the `match` status as a full compatibility claim.
- **Brittle spec parsing.** The method-line extractor reads a hand-written block. A block that writes a method across lines, or an embedded interface named on a line, must be handled or reported, never dropped. The extractor prints a `port parse:` line and exits 1 when a normative interface block's body carries a line it cannot classify.

## Migration Plan

No migration. The check reads the shipped tree and the existing specs. `docs/design/compatibility.md` records the clause as implemented: the `spec:types` paragraph at `:60` and the *v1-candidate* bullet at `:70` change from "not yet implemented" to the check and its failure mode, and the `api/gohan.yaml` gap at `:69` is untouched.

Scenario registration is empty: the change proposes no id, so task 1.1 regenerates `docs/design/types.md` and runs `task spec:types` without a registry write.
