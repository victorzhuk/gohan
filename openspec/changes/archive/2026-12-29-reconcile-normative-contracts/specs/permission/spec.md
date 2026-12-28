## ADDED Requirements

### Requirement: Unfenced GrantStore port

`GrantStore` and its associated approval policy types MUST reside in a normative Go code block without an `(illustrative)` marker so `task spec:types` verifies `GrantStore`'s method set continuously.

#### Scenario: GrantStore verified by types index
ID: `permission.grantstore-unfenced`
- **WHEN** `task spec:types` parses `openspec/specs/permission/spec.md`
- **THEN** `GrantStore` is reported with status `match` against `core/permission`
