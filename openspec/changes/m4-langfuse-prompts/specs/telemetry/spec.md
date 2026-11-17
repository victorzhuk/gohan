# telemetry delta

## MODIFIED Requirements

### Requirement: Telemetry conventions and prompts

`Stack.Feedback` MUST record each signal through `stores.FeedbackStore`, append the `feedback` audit record and the `FeedbackRecorded` event, and emit `gohan.feedback`. The metric MUST be registered with the labels `name` and `flow` only; the metric layer stamps `release` and `variant`, so the observed series is exactly `gohan.feedback{name, flow, release, variant}`.

`core/types` MUST declare `PromptSource{Prompt(ctx context.Context, name, label string) (Prompt, error)}` and `Prompt{Name, Label, Version, Text string}`. A flow definition's instruction MAY be a literal (`NativeSpec.Instruction` / `ForeignSpec.Instruction`) or a `gohan.PromptRef{Name, Label}` (`NativeSpec.PromptRef` / `ForeignSpec.PromptRef`); setting both fails Build. `WithPromptSource(src)` MUST bind the source the reference resolves through at run start. The resolver MUST cache with a TTL, require embedded fallback text so an unavailable source never blocks a run, select an A/B variant by a sticky session hash, and stamp the resolved `Version` on the run span and the audit record. `adapter/langfuse` MUST implement `PromptSource` over the prompt-management API, a `SkillSource` returning `Untrusted` skills, evaluation export through `types.RecordSink` accepting `SignalEval`, and a dataset provider returning `[]evals.Case`. The `Langfuse` convention MUST map the resolved prompt version with content capture off.

#### Scenario: rename is config
ID: `telemetry.rename-is-config`
- WHEN the `GenAI` convention maps `gohan.model.version` to a new attribute name
- THEN no core package changes and existing spans carry the new name after redeploy

#### Scenario: Langfuse preset
ID: `telemetry.langfuse-preset`
- WHEN the `Langfuse` convention is active and content capture is off
- THEN spans carry `langfuse.session.id`, `langfuse.release` and `langfuse.prompt.version`, and no `langfuse.observation.input`

#### Scenario: prompt source outage
ID: `telemetry.prompt-source-outage`
- WHEN the `PromptSource` is unreachable and the cache is empty
- THEN the run uses the embedded fallback text, stamps `version=fallback`, and `gohan.prompt.fallback` increments

#### Scenario: replay strictness
ID: `telemetry.replay-strictness`
- WHEN a cassette was recorded with `Version: v1` and the profile now pins `v2`
- THEN `Strict` replay fails naming the version mismatch; `ByTurn` replays with a warning
