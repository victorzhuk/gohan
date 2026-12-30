# ADR-0260: Keep one workspace command inventory

Status: accepted

## Context

Contributors and CI need the same workspace commands. The runner migration changes how users invoke those commands, not what the checks cover.

## Decision

1. **Use one root `justfile`.** Use `just` 1.60.0 locally and pin the same version in CI. Run `just` or `just --list` to see the recipes.
2. **Use hyphens in compound recipe names.** For example, run `just spec-types` or `just api-check`.
3. **Pass overrides as positional arguments.** For example, `just spec-gate M1` selects milestone `M1`. Use `--` before flags passed to the underlying command, as in `just lint -- --fix`.

## Consequences

- Current instructions use the new commands. Archived docs, released changelog entries, and recorded verification evidence retain the commands used at the time.
- The migration does not change module APIs or data schemas.
