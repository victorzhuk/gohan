## MODIFIED Requirements

### Requirement: Attributes, labels and logging

Spans MUST carry the canonical `gohan.*` attribute keys, a metric registered with a label outside the allow-list MUST fail `Build`, and log records MUST never contain message content, tool arguments or credentials. The allow-list admits `version` on cache-hit metrics carrying the cached prompt version; `version` on any other metric MUST fail registration.

#### Scenario: canonical keys on spans
ID: `telemetry.canonical-keys`
- WHEN a run executes one model call and one tool call
- THEN every span carries the keys the attribute table places on it, the run, model and tool spans carry `gohan.flow`, `gohan.session_id`, `gohan.run_id`, `gohan.root_run_id`, `gohan.parent_run_id` and `gohan.turn`, and the `GenAI` convention maps `gohan.model.profile` to `gen_ai.request.model`

#### Scenario: forbidden label rejected
ID: `telemetry.forbidden-label`
- WHEN a metric is registered with a `session_id` label
- THEN `Build` fails naming the metric and label

#### Scenario: no content in logs
ID: `telemetry.no-content-in-logs`
- WHEN a run logs at `Debug` with content capture enabled
- THEN no log record contains message text, tool arguments, tool results or credential values

#### Scenario: Cache hit version label passes registration
ID: `telemetry.cache-hit-version-label`
- **WHEN** a cache-hit metric carries the cached prompt `version` label
- **THEN** registration and emission admit it, and the same label on any other metric fails registration
