## ADDED Requirements

### Requirement: Audited graph export enforcement

`einoflow.FromRunnable` and `adkflow.FromWorkflow` MUST validate every reachable model and tool node using builder-owned component identity (not a global name table) and fail closed when governance cannot be verified or introspection is unavailable.

#### Scenario: Unaudited graph node rejected at export
ID: `runtime.graph-export-audited`
- **WHEN** a workflow or runnable containing an ungoverned model or tool node (or a same-named node from another graph) is passed to `FromWorkflow` or `FromRunnable`
- **THEN** export fails before execution begins
