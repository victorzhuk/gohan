# languages delta

## MODIFIED Requirements

### Requirement: Definitions and languages

`Build` MUST parse definitions with the declared front-end, validate and compile them, and refuse unadmitted languages. The definition model MUST be `core/flowdef` and MUST stay behavior-free and language-agnostic: it carries the `call`, `do`, `for`, `fork`, `switch`, `try`, `wait`, `listen`, `set` and `raise` verbs, and every step carries `input`/`output` expressions over the run-scoped `Data` object.

`Build` MUST resolve every `call` by name against the shipped definition registry: the definitions registered before `Build` through `WithDefinitions`, the tools the registered native and foreign flows declare, and the configured model profiles, all resolved by name. No `stack.RegisterFlow` surface exists, and no definition shape refers to one. A `call` name that resolves to nothing MUST fail, naming the step and the missing name. A `call` whose `Out` schema does not match the next step's declared `In` schema MUST fail, naming both steps. A `for` step without a mandatory positive `max` MUST be rejected.

`Build` MUST compile every expression with the configured `ExprLang` and MUST reject an expression that references a function outside the `ExprEnv` or that reaches a host call. `Build` MUST refuse an `ExprLang` whose declared capability set lacks `Deterministic + StepLimit`, and it MUST refuse the script role in v1. Both refusals MUST fail with `ErrLangNotAdmitted`. `std/flow.Compile` MUST produce a `gohan.Flow[flowdef.Data, flowdef.Data]` from a definition by mapping every step onto the `std/flow` recipes and the agent flow.

A `call` step that declares `approval: required` MUST force the gate to ask regardless of the tool's `Effect`, and the `ApprovalRequest` MUST name the definition and the step.

```go
// ErrLangNotAdmitted reports a Lang that Build refuses as an expression
// language because its declared capability set lacks Deterministic + StepLimit,
// and the script role, which v1 does not admit.
var ErrLangNotAdmitted = errors.New("gohan: language not admitted as an expression language")
```

#### Scenario: same definition, two front-ends
ID: `languages.same-definition-two-front-ends`
- WHEN the same flow is written as YAML and as Lisp
- THEN both parse to an identical canonical `flowdef.Definition` and the manifest hash is the same

#### Scenario: unknown call rejected
ID: `languages.unknown-call-rejected`
- WHEN a definition calls flow `pricing.v2` that is not registered
- THEN `Build` fails naming the step and the missing name

#### Scenario: schema mismatch rejected
ID: `languages.schema-mismatch-rejected`
- WHEN a `call` output does not match the next step's declared input schema
- THEN `Build` fails naming both steps

#### Scenario: expression cannot escape
ID: `languages.expression-cannot-escape`
- WHEN an expression references a function not in the `ExprEnv`
- THEN compilation fails at `Build`

#### Scenario: expression budget
ID: `languages.expression-budget`
- WHEN an expression's `Cost()` exceeds the flow's `ExprBudget`
- THEN `Build` rejects it; WHEN runtime evaluation exceeds the budget THEN the step fails `Permanent`

#### Scenario: language admission
ID: `languages.language-admission`
- WHEN a `Lang` without `StepLimit` is configured as `ExprLang`
- THEN `Build` fails with `ErrLangNotAdmitted`

#### Scenario: unbounded loop rejected
ID: `languages.unbounded-loop-rejected`
- WHEN a `for` step has no `max`
- THEN `Build` rejects the definition

#### Scenario: approval on a definition step
ID: `languages.approval-on-a-definition-step`
- WHEN a `call` step declares `approval: required`
- THEN the gate asks regardless of the tool's `Effect`, and the `ApprovalRequest` names the definition and step
