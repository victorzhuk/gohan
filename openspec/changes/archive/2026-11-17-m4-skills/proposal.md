# Proposal

## Why

The skills contract defines progressive disclosure and tool controls, but `std/skills` does not yet implement them. The contract names `gohan.ContextProvider`, while the interface currently lives in `core/types` without that alias. The frontmatter subset and metric registrations also need explicit boundaries.

## What Changes

- Implement the existing skills contract in `std/skills`, including the filesystem source and governed meta-tools.
- Add the `gohan.ContextProvider` alias without changing the interface.
- Parse restricted frontmatter through `std/internal/yamlmini` and reject unsupported input with an error.
- Register skill metrics and reuse the pinned-manifest drift surface.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `skills`: provider alias, restricted frontmatter and metric registrations.

## Impact

The implementation affects `std/skills`, `std/internal/yamlmini`, `std/telemetry` and the additive alias, the `SkillSet` port and `WithSkillSet` option in `core`. ADR-0192 records the package and parser decisions. Existing skill contracts and port method sets remain unchanged.
