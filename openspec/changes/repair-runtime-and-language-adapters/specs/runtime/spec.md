## ADDED Requirements

### Requirement: Audited graph export enforcement

`einoflow.FromRunnable` and `adkflow.FromWorkflow` MUST validate every reachable model and tool node using builder-owned component identity (not a global name table) and fail closed when governance cannot be verified or introspection is unavailable.

#### Scenario: Unaudited graph node rejected at export
ID: `runtime.graph-export-audited`
- **WHEN** a workflow or runnable containing an ungoverned model or tool node (or a same-named node from another graph) is passed to `FromWorkflow` or `FromRunnable`
- **THEN** export fails before execution begins

## REMOVED Requirements

### Requirement: ADK check entry seeding and probe deadline

**Reason**: `adkflow.Check` is a static constructor-time audit, so it runs no execution probe and takes no entry seed.

**Migration**: Build workflows through `adkflow.NewWorkflow`. `adkflow.Check` accepts the trailing arguments but ignores them.

#### Scenario: ADK check entry input
ID: `runtime.adkflow-check-entry-input`
- **WHEN** a check receives an entry input
- **THEN** it probes the entry with that input

#### Scenario: ADK check probe deadline
ID: `runtime.adkflow-check-probe-deadline`
- **WHEN** a probe node ignores cancellation
- **THEN** the check returns at its deadline with a diagnostic
