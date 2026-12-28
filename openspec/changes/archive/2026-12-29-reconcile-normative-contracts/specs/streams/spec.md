## ADDED Requirements

### Requirement: Constructor smoke check and scenario ID completeness

Every `#### Scenario:` block in `openspec/specs/streams/spec.md` MUST carry an explicit `ID:` line. The constructor smoke invariant previously tracked under the phantom capability `smoke` in `openspec/scenario_exceptions.json` SHALL be owned by `streams` under `streams.send-through-each-constructor`.

#### Scenario: Every conversation constructor delivers a send stream
ID: `streams.send-through-each-constructor`
- **WHEN** a caller constructs a `Conversation` through any shipped constructor and calls `Send`
- **THEN** the returned stream executes the governed turn and terminates with `Done` or an explicit error
