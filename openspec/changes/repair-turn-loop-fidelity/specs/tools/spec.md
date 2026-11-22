## ADDED Requirements

### Requirement: Governed execution errors produce failed results

An ordinary governed execution error SHALL produce a tool result with `Outcome: Failed`. The persisted result, journal, public event and tool span SHALL agree on that outcome. Cancellation and control errors SHALL retain their existing propagation semantics.

#### Scenario: A governed call fails
ID: `tools.governed-error-outcome-failed`
- WHEN a governed tool execution returns an ordinary non-control error
- THEN its result is `Failed` in history, the journal and `ToolFinished`
- AND the tool span reports the same outcome
