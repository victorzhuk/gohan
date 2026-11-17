# skills delta

## MODIFIED Requirements

### Requirement: Progressive disclosure

The catalog MUST render byte-stable in the static prefix, and skill bodies MUST load only through `load_skill`. The name `gohan.ContextProvider` MUST be an alias of `types.ContextProvider`.

#### Scenario: catalog in prefix
ID: `skills.catalog-prefix-stable`
- WHEN 30 skills are registered and the same flow runs twice
- THEN the static prefix contains 30 name/description lines in sorted order and is byte-identical across runs

#### Scenario: body on demand
ID: `skills.body-on-demand`
- WHEN the model calls `load_skill("refund-dispute")`
- THEN the body enters history as a tool result with `Origin.Name == "skill/refund-dispute"` and no other skill body is in context

#### Scenario: body clearable
ID: `skills.body-clearable`
- WHEN a loaded skill body is older than the last `Keep` tool uses under `ClearToolResults`
- THEN it is cleared like any re-fetchable result

#### Scenario: resource via store
ID: `skills.resource-to-store`
- WHEN `read_skill_resource` returns content above `MaxOutput`
- THEN the result is a head excerpt plus `Ref`

## ADDED Requirements

### Requirement: Restricted skill frontmatter

The filesystem source MUST parse skill frontmatter with the shared `std/internal/yamlmini` parser. It MUST accept flat `key: value` scalars and a string list for `required_tools`, including inline lists. It MUST reject unsupported keys, duplicate keys, malformed syntax, non-string list entries and other unsupported YAML with an error identifying the skill and offending input. It MUST NOT silently discard input.

#### Scenario: inline required tools
ID: `skills.frontmatter-inline-tools`
- WHEN a skill frontmatter contains `required_tools: [create_refund]`
- THEN the filesystem source returns the declared tool in the skill metadata

#### Scenario: unsupported frontmatter
ID: `skills.frontmatter-rejected`
- WHEN a skill frontmatter contains unsupported nested YAML
- THEN the source returns an error identifying the skill and offending input

### Requirement: Skill metric registrations

The standard telemetry registrations MUST include `gohan.skill.loaded{name}`, `gohan.skill.rejected{reason}` and `gohan.skill.resource_reads`. Skill manifest drift MUST reuse the pinned-manifest surface and increment `gohan.tool.manifest_drift{source="skill"}` when a pinned skill hash changes.

#### Scenario: skill metric emission
ID: `skills.metric-emission`
- WHEN a skill loads, a description is rejected, or a resource is read
- THEN the corresponding registered skill metric records the operation with its specified labels

#### Scenario: skill manifest drift metric
ID: `skills.manifest-drift-metric`
- WHEN a source yields a different hash for a pinned skill
- THEN the skill is disabled and the existing manifest-drift metric increments with `source="skill"`
