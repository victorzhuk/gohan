# Design

## Context

The skills contract specifies the source, provider, meta-tools and trust controls. `types.ContextProvider` exists, but `core/aliases.go` does not expose the name used by the contract. The twelve existing skills scenarios are already registered with `deferred_to: M4`. This change proposes four additional scenario ids.

## Goals

- Implement progressive disclosure and the existing trust, guard, manifest and sandbox rules.
- Expose the existing context provider interface under the specified alias.
- Reject unsupported frontmatter instead of silently losing data.
- Register and emit the specified metrics.

## Decisions

The shared parser lives in `std/internal/yamlmini` and serves skills and the definition frontend. Skill frontmatter accepts flat `key: value` scalars and the string-list key `required_tools`, including the inline list form in the skills specification. Reject malformed or unsupported syntax, unsupported keys, duplicate keys and non-string list entries with an error identifying the skill and the offending input. Do not silently ignore input. This subset does not imply support for arbitrary YAML.

Owned existing scenarios: this change owns all twelve `skills.*` rows registered with `deferred_to: M4`, binding the shipped scenario names:

- `skills.catalog-prefix-stable` — catalog in prefix.
- `skills.body-on-demand` — body on demand.
- `skills.body-clearable` — body clearable.
- `skills.resource-to-store` — resource via store.
- `skills.untrusted-no-scripts` — untrusted is instructions-only.
- `skills.script-sandboxed` — scripts only in sandbox.
- `skills.description-guarded` — injected description excluded.
- `skills.body-guarded` — body guarded.
- `skills.required-tool-missing` — missing required tool.
- `skills.no-widening` — loading never widens.
- `skills.manifest-drift` — skill drift.
- `skills.explain-lists` — explain lists skills.

Proposed scenarios:

- `skills.frontmatter-inline-tools`: WHEN frontmatter contains an inline required-tool list, THEN the source returns the declared tool.
- `skills.frontmatter-rejected`: WHEN frontmatter contains unsupported nested YAML, THEN the source returns an identifying error.
- `skills.metric-emission`: WHEN a skill loads, a description is rejected, or a resource is read, THEN the corresponding registered metric records the operation.
- `skills.manifest-drift-metric`: WHEN a pinned skill hash changes, THEN the skill is disabled and the manifest-drift metric increments with `source="skill"`.

## Frozen contracts

**3. Skills (`m4-skills`).**

- `std/skills` implements the normative contract at `openspec/specs/skills/spec.md:13-46` unchanged: `SkillMeta`, `Skill`, `SkillSource`, `New`, the filesystem source and rules L1–L3, trust, required tools, manifest and prompt hygiene.
- `core/aliases.go` gains `type ContextProvider = types.ContextProvider`; the alias is additive and makes the spec name `gohan.ContextProvider` resolve.
- Frontmatter parsing uses a restricted YAML subset: flat `key: value` scalars plus one string-list key `required_tools`. ADR-0192 records the subset and its failure mode.
- `std/telemetry/metrics.go` gains `gohan.skill.loaded`, `gohan.skill.rejected` and `gohan.skill.resource_reads` beside the existing registrations. `gohan.tool.manifest_drift{source="skill"}` reuses the pinned-manifest surface in `std/manifest.go`.
- Core gains the `SkillSet` floor port (`SkillHashes`, `RequiredTools`) and the `WithSkillSet` Build option: Build validates required tools for flows registering `load_skill`, fills `ReleaseManifest.Skills`, and `Explain` lists the registered catalog. The growth is additive and opt-in.

**9. flowdef (`m4-flowdef-core`).**

- One restricted-YAML parser serves both `std/skills` and `std/flowdef` from `std/internal/yamlmini`; ADR-0192 and ADR-0198 both record it.

## Risks

- Valid YAML outside the subset fails. The error identifies the input rather than dropping it.
- Resource paths and script execution cross trust boundaries. The existing containment and sandbox rules remain mandatory.
- A shared parser must preserve each consumer's accepted input without widening the skills subset.

## Migration Plan

Implement the package and additive alias against the existing contract. Register the four proposed scenarios at admission and sync the skills delta. The twelve existing registry rows retain their identity and origin. Remove their M4 deferral only when their exact acceptance subtests pass.
