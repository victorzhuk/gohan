# ADR-0227: Skill file reads carry size caps

Status: accepted · Amended by ADR-0231 (serve cap, streaming hash, attestation instant) · Origin: final grill (2026-11-30)

## Decision

The filesystem skill source reads a `SKILL.md` through a 1 MiB cap and every hashed resource through a 64 MiB cap. A file above its cap fails the read with `skills.ErrFileTooLarge`, wrapped with the skill name.

## Context and evidence

`std/skills/fs.go` read the manifest and each hashed resource with `io.ReadAll` and no bound. Skill trees are operator-deployed but unbounded: one oversized file forced its whole content into memory to parse or hash it. The caps bound the per-file work; `Resource` streaming stays uncapped because its consumer reads through `MaxOutput`.

## Consequences

A skill with an oversized manifest or resource is rejected by name and never enters the catalog or a pinned hash. The skills spec records the bound as scenario `skills.source-refuses-oversized-files`.
