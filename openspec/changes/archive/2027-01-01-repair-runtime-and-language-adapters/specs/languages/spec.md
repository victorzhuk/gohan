## ADDED Requirements

### Requirement: Adapter-owned conversion and materialization obey ExprBudget

`ExprLang` adapters (`adapter/cel`, `adapter/lispico`) MUST bound input and output conversion work and check context cancellation/deadline while materializing result lists and maps so large bindings cannot bypass `ExprBudget` duration limits. CEL byte accounting remains a build-time cost estimate per ADR-0258.

#### Scenario: Large container binding respects evaluation deadline
ID: `languages.adapter-conversion-bounded`
- **WHEN** a CEL or Lispico program returns or reads a large list/map under an expired or tight `ExprBudget`
- **THEN** evaluation stops promptly with a deadline or budget error without unbounded adapter-side copying
