Risk depth: existing-service-strict.

## 1. Contracts

- [ ] 1.1 Register the four proposed delta scenario ids in `openspec/scenarios.json` with `origin: "m4-skills"` and `deferred_to: "M4"`. Preserve the twelve existing skills rows. Regenerate `docs/design/types.md`, sync the skills delta, and verify `openspec validate m4-skills --strict` and `task spec:types`.
  Acceptance: all four proposed rows are registered without duplicates, the delta is synced, strict validation passes, and the types index is current.
- [ ] 1.2 Freeze the alias, frontmatter subset, parser failure behavior and metric registrations against the frozen contract and ADR-0192.
  Acceptance: the existing skills port and progressive disclosure contracts remain unchanged.

## 2. Behavior

- [ ] 2.1 Implement the stable catalog, guarded on-demand body, clearable results and resource overflow.
  Acceptance: `skills.catalog-prefix-stable`, `skills.body-on-demand`, `skills.body-clearable` and `skills.resource-to-store` pass.
- [ ] 2.2 Enforce trust, sandbox execution and description and body guards.
  Acceptance: `skills.untrusted-no-scripts`, `skills.script-sandboxed`, `skills.description-guarded` and `skills.body-guarded` pass.
- [ ] 2.3 Enforce required tools, filtering, pinned hashes and explain output.
  Acceptance: `skills.required-tool-missing`, `skills.no-widening`, `skills.manifest-drift` and `skills.explain-lists` pass.
- [ ] 2.4 Implement the shared restricted frontmatter parser, alias and metric registrations.
  Acceptance: `skills.frontmatter-inline-tools`, `skills.frontmatter-rejected`, `skills.metric-emission` and `skills.manifest-drift-metric` pass.

## 3. Integration

- [ ] 3.1 Run all assigned scenarios and race checks for concurrent source access and metric emission.
  Acceptance: all sixteen assigned scenarios pass and race checks pass for affected packages.
- [ ] 3.2 Run `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: all four targets pass and the entry describes the skills package and its controls.
