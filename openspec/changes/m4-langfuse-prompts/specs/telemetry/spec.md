# telemetry delta

## ADDED Requirements

### Requirement: Versioned prompt resolution

`core/types` MUST declare `PromptSource{Prompt(ctx context.Context, name, label string) (Prompt, error)}` and `Prompt{Name, Label, Version, Text string}`, as `openspec/specs/telemetry/spec.md:55-65` declares. `AgentSpec.Instruction` MUST accept a literal or `gohan.PromptRef{Name, Label}`, and `WithPromptSource(src)` MUST bind the source. The resolver MUST cache with a TTL, require embedded fallback text, select a variant by session hash, and stamp the resolved version.

#### Scenario: prompt source outage
ID: `telemetry.prompt-source-outage`
- WHEN the `PromptSource` is unreachable and the cache is empty
- THEN the run uses the embedded fallback text, stamps `version=fallback`, and `gohan.prompt.fallback` increments

### Requirement: Langfuse adapter surfaces

`adapter/langfuse` MUST implement `PromptSource` over the prompt-management HTTP API with the standard library client, a `SkillSource` returning `Untrusted` skills, evaluation export through `types.RecordSink` accepting `SignalEval`, and a dataset provider returning `[]evals.Case`. The `Langfuse` convention MUST map the resolved prompt version with content capture off.

#### Scenario: Langfuse preset
ID: `telemetry.langfuse-preset`
- WHEN the `Langfuse` convention is active and content capture is off
- THEN spans carry `langfuse.session.id`, `langfuse.release` and `langfuse.prompt.version`, and no `langfuse.observation.input`
