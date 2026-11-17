# ADR-0192: Skills package and frontmatter

Date: 2026-11-17
Status: Proposed (`m4-skills`)

## Context

The skills contract places `SkillSource` and the filesystem source in `std/skills`. It requires progressive disclosure, guarded content and pinned hashes. Its constructor names `gohan.ContextProvider`, but the existing interface is `types.ContextProvider`.

The filesystem source needs a defined frontmatter subset. The definition frontend also needs restricted YAML parsing.

## Decision

Implement the existing skills contract in `std/skills`. Add `type ContextProvider = types.ContextProvider` in `core`. Keep the existing interface methods and skills contract unchanged.

Use one standard-library parser at `std/internal/yamlmini` for skills and the definition frontend. Skill frontmatter accepts flat `key: value` scalar entries and the single string-list key `required_tools`. The list accepts the inline form `required_tools: [create_refund]`. Skill metadata keys are `name`, `description` and optional `required_tools`.

Reject unsupported keys, duplicate keys, malformed syntax, non-string list entries and unsupported YAML. Return an error identifying the skill and offending input. Never silently discard an input entry.

Register `gohan.skill.loaded{name}`, `gohan.skill.rejected{reason}` and `gohan.skill.resource_reads` in standard telemetry. Reuse the pinned-manifest surface for `gohan.tool.manifest_drift{source="skill"}`.

Build consumes skills through the `SkillSet` floor port registered with `WithSkillSet`; required-tool validation, release-manifest hashes and Explain's skill list read that port. No existing port changes.

## Consequences

The root module needs no YAML dependency. Frontmatter outside the specified subset fails even if a general YAML parser accepts it. Skill source and tool controls retain their existing trust and containment rules. The parser serves both consumers without widening the skills grammar.

## References

- `openspec/specs/skills/spec.md:13-46` defines the skills source, provider, filesystem layout and controls.
- `openspec/specs/skills/spec.md:48` specifies the skill metrics.
- `openspec/specs/skills/spec.md:53-75` defines progressive disclosure.
- `docs/adr/0094-skills.md` records the skills controls.
- `docs/adr/0098-core-budget-and-verify.md` places `SkillSource` in `std/skills`.
