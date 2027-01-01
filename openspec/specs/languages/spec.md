# Embedded languages and definitions

Capability: `languages` · Spec v1.0 baseline (restructured from gohan-spec v0.13; ADR-0085 owns the Lang port and capability set) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `languages` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 7.9 Embedded languages: definitions, expressions, scripts

Three tiers, one contract each:

| Tier | What it is | v1 | Requirement on the language |
|---|---|---|---|
| Definitions | `core/flowdef` data model, compiled by `std/flow.Compile` into recipes | yes | a parser producing `flowdef.Definition` |
| Expressions | routing and transforms over run `Data`, evaluated by an `ExprLang` | yes | `Deterministic + StepLimit` (+ `TypeCheck` preferred) |
| Scripts | Turing-complete programs calling governed components via injected host functions, resumable across suspension | later | `Hermetic` + (`Deterministic` for replay over journaled host calls, or `Snapshot` / `Continuations` for native suspension) |

```go
type Capability uint

const (
	Deterministic Capability = 1 << iota
	StepLimit
	MemoryAccounting
	TypeCheck
	Hermetic
	Snapshot
	Continuations
)

type Lang interface {
	Name() string
	Capabilities() Capability
}

type ExprLang interface {
	Lang
	Compile(src string, env ExprEnv) (Program, error)
}

type Data map[string]any
type Value any

type ExprEnv struct {
	Vars  map[string]string
	Funcs []string
}

type CostEstimate struct {
	Steps int
	Bytes int
}

```

```go
// (illustrative) the flowdef data model; step vocabulary is prose below
type Definition struct {
	Name    string
	Version string
	Steps   []map[string]any
}
```

```go

type ExprBudget struct {
	Steps    int
	Bytes    int
	Duration time.Duration
}

type Program interface {
	Eval(ctx context.Context, data Data, budget ExprBudget) (Value, error)
	Cost() CostEstimate
}

type DefinitionParser interface {
	Lang
	Parse(src []byte) (flowdef.Definition, error)
}
```

`flowdef.Definition` (borrowed from the Serverless Workflow vocabulary, trimmed to gohan's seams): `call` (flow | tool | model by registered name, typed `In`/`Out`, optional `approval: required` → forces `Ask`), `do`, `for` (with a mandatory `max`), `fork` (with a mandatory `parallelism` and an `onError: failFast | collect`, default `failFast`), `switch` (expression or `Classify`), `try` (step-level catch → fallback step; model/tool retries stay in the chains), `wait` (→ `Scheduled`), `listen` (→ `AwaitingExternal` with a correlation key), `set` (expression), `raise`. Each step has `input`/`output` expressions over a run-scoped `Data` object; a step may not select a tool, flow or model by a value that is tainted (`taint`). Steps map onto `std/flow` recipes (`Pipeline`, `MapReduce`, `Route`, …) and the agent flow; nothing in a definition or expression can call a tool, a model or `suspend` directly.

`Build`: parse with the declared front-end → validate every `call` against the registry (the definitions registered through `WithNativeAgent` and `WithForeignAgent` before `Build`, and the tools those definitions declare, resolved by name) including `In`/`Out` schemas → compile expressions with the configured `ExprLang` and reject any referencing host calls → hash the canonical JSON form into the manifest (ADR-0081) → `Explain` prints the compiled definition in canonical form. `Build` refuses an `ExprLang` lacking `Deterministic + StepLimit`, and a `ScriptLang` role entirely in v1.

Adapters: `adapter/cel` (default `ExprLang`; non-Turing-complete, linear evaluation, cost estimate and runtime cost limit, type-checked against the `Data` schema); `adapter/lispico` (definition front-end; `ExprLang` if go-lispico declares `Deterministic + StepLimit` for a restricted evaluation mode; the `Continuations` route for scripts is the natural Lisp option and is tracked in Q21); `std` ships the JSON/YAML front-end with no dependencies. `adapter/starlark`, `adapter/goja`, `adapter/wasm` are possible later under the same matrix and none is required.


## Requirements

### Requirement: Adapter-owned conversion and materialization obey ExprBudget

`ExprLang` adapters (`adapter/cel`, `adapter/lispico`) MUST bound input and output conversion work and check context cancellation or deadline while materializing result lists and maps so large bindings cannot bypass `ExprBudget`.

#### Scenario: Large container binding respects evaluation deadline
ID: `languages.adapter-conversion-bounded`
- **WHEN** a CEL or Lispico program returns or reads a large list/map under an expired or tight `ExprBudget`
- **THEN** evaluation stops promptly with a deadline or budget error without unbounded adapter-side copying

### Requirement: Definition model

`Build` MUST parse definitions with the declared front-end, validate and compile them, and refuse unadmitted languages. The definition model MUST be `core/flowdef` and MUST stay behavior-free and language-agnostic: it carries the `call`, `do`, `for`, `fork`, `switch`, `try`, `wait`, `listen`, `set` and `raise` verbs, and every step carries `input`/`output` expressions over the run-scoped `Data` object. A `for` step without a mandatory positive `max` MUST be rejected.

#### Scenario: unbounded loop rejected
ID: `languages.unbounded-loop-rejected`
- WHEN a `for` step has no `max`
- THEN `Build` rejects the definition

### Requirement: Call resolution

`Build` MUST resolve every `call` by name against the shipped definition registry: the definitions registered before `Build` through `WithDefinitions`, the tools the registered native and foreign flows declare, and the configured model profiles, all resolved by name. No `stack.RegisterFlow` surface exists, and no definition shape refers to one. A `call` name that resolves to nothing MUST fail, naming the step and the missing name.

#### Scenario: unknown call rejected
ID: `languages.unknown-call-rejected`
- WHEN a definition calls flow `pricing.v2` that is not registered
- THEN `Build` fails naming the step and the missing name

### Requirement: Language admission

`Build` MUST compile every expression with the configured `ExprLang` and MUST reject an expression that references a function outside the `ExprEnv` or that reaches a host call. `Build` MUST refuse an `ExprLang` whose declared capability set lacks `Deterministic + StepLimit`, and it MUST refuse the script role in v1. Both refusals MUST fail with `ErrLangNotAdmitted`.

```go
// ErrLangNotAdmitted reports a Lang that Build refuses as an expression
// language because its declared capability set lacks Deterministic + StepLimit,
// and the script role, which v1 does not admit.
var ErrLangNotAdmitted = errors.New("gohan: language not admitted as an expression language")
```

#### Scenario: language admission
ID: `languages.language-admission`
- WHEN a `Lang` without `StepLimit` is configured as `ExprLang`
- THEN `Build` fails with `ErrLangNotAdmitted`

### Requirement: Definition compilation

A `call` whose `Out` schema does not match the next step's declared `In` schema MUST fail, naming both steps. `std/flow.Compile` MUST produce a `gohan.Flow[flowdef.Data, flowdef.Data]` from a definition by mapping every step onto the `std/flow` recipes and the agent flow.

#### Scenario: schema mismatch rejected
ID: `languages.schema-mismatch-rejected`
- WHEN a `call` output does not match the next step's declared input schema
- THEN `Build` fails naming both steps

### Requirement: Approval on a definition step

A `call` step that declares `approval: required` MUST force the gate to ask regardless of the tool's `Effect`, and the `ApprovalRequest` MUST name the definition and the step.

#### Scenario: approval on a definition step
ID: `languages.approval-on-a-definition-step`
- WHEN a `call` step declares `approval: required`
- THEN the gate asks regardless of the tool's `Effect`, and the `ApprovalRequest` names the definition and step

### Requirement: CEL expression language

`adapter/cel` MUST implement the `ExprLang` port over `cel.dev/cel-go v0.33.2` and declare exactly `Deterministic|StepLimit|TypeCheck`. `Compile` MUST reject any reference outside the declared `ExprEnv`.

#### Scenario: expression cannot escape
ID: `languages.expression-cannot-escape`
- WHEN an expression references a function not in the `ExprEnv`, or attempts to call a tool, a model or `suspend`
- THEN compilation fails at `Build`, naming the offending identifier

### Requirement: CEL cost estimation and budget enforcement

`Cost()` MUST derive a `CostEstimate` from the compiled program's AST. `Build` MUST reject an expression whose `Cost()` exceeds the flow's `ExprBudget`. `Program.Eval` MUST enforce `ExprBudget` through the expression language's own cost limit and deadline.

#### Scenario: expression budget
ID: `languages.expression-budget`
- WHEN an expression's `Cost()` — `Steps` from the compiled AST node count, `Bytes` from its constant footprint — exceeds the flow's `ExprBudget`
- THEN `Build` rejects it, and a `Bytes` budget is compared at `Build` because the adapter declares no `MemoryAccounting`
- WHEN runtime evaluation exceeds `ExprBudget.Steps` or `ExprBudget.Duration`
- THEN the step fails `Permanent`, not as a retryable error

### Requirement: CEL budget validation and deadline classification

`Program.Eval` MUST refuse negative `Steps`, `Bytes` or `Duration` with `ErrInvalidBudget`. A zero field remains unbounded. A deadline set by the budget MUST report a budget overrun even when the caller cancels simultaneously. Only a caller deadline that has passed reports cancellation.

#### Scenario: negative budget refused
ID: `languages.negative-budget-refused`
- WHEN a budget has negative steps, bytes or duration
- THEN evaluation returns `ErrInvalidBudget`

#### Scenario: budget overrun classified
ID: `languages.budget-overrun-classified`
- WHEN a budget deadline expires as the caller cancels without an expired caller deadline
- THEN evaluation reports a budget overrun

### Requirement: Lispico definition front-end and restricted expressions

`adapter/lispico` SHALL parse Lisp s-expressions into the same canonical `flowdef.Definition` the JSON/YAML front-end produces, and SHALL declare `Deterministic|StepLimit`. Its `ExprLang` SHALL evaluate over a fail-closed empty-base dialect with no host bindings, and SHALL map `ExprBudget.Steps` and `ExprBudget.Bytes` onto evaluation resource limits.

#### Scenario: same definition, two front-ends
ID: `languages.same-definition-two-front-ends`
- WHEN the same flow is written as YAML and as Lisp
- THEN both parse to an identical canonical `flowdef.Definition` and the manifest hash is the same
