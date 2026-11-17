# Tasks

Risk depth: existing-service-strict.

## 1. Contracts

- [ ] 1.1 Regenerate `docs/design/types.md` and confirm the new `## Port method sets` table renders one row per normative port. No scenario id is registered: this change proposes none. Verify `openspec validate m4-spec-types-portcheck --strict` and `task spec:types`.
  Acceptance: strict validation and `task spec:types` pass on the unchanged tree; the table lists every normative port with its declared and shipped method sets; no id is added to `openspec/scenarios.json`.
- [ ] 1.2 Freeze the `-dump-ports` line format, the name join key, the status vocabulary (`match`, `not shipped`, `drift`) and the drift failure text against the frozen contract in `design.md`.
  Acceptance: review confirms the format, the join key, the vocabulary and the failure text match the change's *Frozen contracts* section; no port method is added, removed or retyped; `task api:check` output is unchanged.

## 2. Behavior

- [ ] 2.1 Implement `-dump-ports` in `tools/apicheck`: load the root module tree through `loadPackages`, print one tab-separated line per exported named interface type (import path, type name, sorted explicit method names), return before the `-tag` requirement. No comparator, no worktree.
  Acceptance: `go run ./tools/apicheck -dump-ports` prints one stable line per exported named interface type in the root module; a second run prints byte-identical output; embedded interfaces contribute no member.
- [ ] 2.2 Implement the declared-method-set extractor and the join in `tools/gen_types_index.py`: read the normative interface blocks, skip handles and illustrative blocks, invoke `-dump-ports`, emit the `## Port method sets` table with the `match` / `not shipped` / `drift` status.
  Acceptance: the regenerated `docs/design/types.md` carries the table; a normative port absent from the tree reads `not shipped`; a `Conversation` or `Flow` block is absent from the table.
- [ ] 2.3 Implement the drift failure: print one `port method-set drift:` block per drifting port naming the spec file, the declared names, the shipped import path and the shipped names, with a `shipped but not declared:` or `declared but not shipped:` line per differing name; exit 1. Print an unclassifiable block line as `port parse:` and exit 1.
  Acceptance: `task spec:types` exits nonzero against a fixture port that ships one extra method; the printed block names the port, the capability, the spec path and the extra method; the unchanged tree exits 0.

## 3. Integration

- [ ] 3.1 Exercise the check end to end: a fixture interface block whose declared set diverges from a shipped interface type, both directions, and a `not shipped` normative port that stays green.
  Acceptance: `task spec:types` fails on the divergent fixture with the named block and passes on the unchanged tree; a removed shipped method fails and an added shipped method fails.
- [ ] 3.2 Run `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: all four targets pass; `task api:check` output is unchanged by the new mode; the changelog describes the port method-set check and the `spec:types` Go dependency.
