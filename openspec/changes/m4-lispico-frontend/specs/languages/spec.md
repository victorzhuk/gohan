# languages delta

## ADDED Requirements

### Requirement: Lispico definition front-end and restricted expressions

`adapter/lispico` SHALL parse Lisp s-expressions into the same canonical `flowdef.Definition` the JSON/YAML front-end produces, and SHALL declare `Deterministic|StepLimit`. Its `ExprLang` SHALL evaluate over a fail-closed empty-base dialect with no host bindings, and SHALL map `ExprBudget.Steps` and `ExprBudget.Bytes` onto evaluation resource limits.

#### Scenario: same definition, two front-ends
ID: `languages.same-definition-two-front-ends`
- WHEN the same flow is written as YAML and as Lisp
- THEN both parse to an identical canonical `flowdef.Definition` and the manifest hash is the same
