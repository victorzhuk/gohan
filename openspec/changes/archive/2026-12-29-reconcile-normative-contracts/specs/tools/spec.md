## ADDED Requirements

### Requirement: Unfenced Tool port and post-v1 deferral markers

`Tool`, `ToolSpec`, `Effect`, `EgressPolicy`, and `ErrToolName` MUST reside in normative Go code blocks without `(illustrative)` markers so `task spec:types` verifies `Tool`'s method set continuously. `tools.activation-persists-across-resume` and `tools.governed-while-deferred` MUST carry explicit `post-v1` deferral notes matching `openspec/scenarios.json`.

#### Scenario: Tool port verified by types index
ID: `tools.port-unfenced`
- **WHEN** `task spec:types` parses `openspec/specs/tools/spec.md`
- **THEN** `Tool` reports status `match` against `core/types`, and the two deferred scenarios state their `post-v1` deferral status
