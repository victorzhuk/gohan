# Design

## Context

The `languages` Contract declares the three tiers (`openspec/specs/languages/spec.md:18-22`), the ports (`:25-81`), the illustrative definition model (`:61-65`) and the `Build` paragraph (`:86`). The requirement that binds the behavior is `:93-135`, with eight scenarios.

None of it exists in Go. `core/flowdef`, `std/flowdef` and `std/flow.Compile` are absent. The `Build` sentence names `stack.RegisterFlow(name, flow)`, and no shipped package declares such a method: the shipped registration surface is `WithNativeAgent(NativeSpec)` (`core/native_options.go:53`) plus `WithForeignAgent(ForeignSpec)` (`core/native_options.go:100`), and `NativeSpec.Request` is a `FlowRequest` carrying the flow `Name` (`core/build.go:51-66`). Flows and the tools they declare are resolved by name at `Build`; registering two definitions with one flow name fails the build.

Six registered ids carry `deferred_to: M4` and belong to this change: `languages.unknown-call-rejected`, `languages.schema-mismatch-rejected`, `languages.language-admission`, `languages.unbounded-loop-rejected`, `languages.approval-on-a-definition-step`, `engines.definition-pinned-across-deploy`. Two further `languages` ids belong to other changes: `languages.expression-cannot-escape` and `languages.expression-budget` to the expression change, and `languages.same-definition-two-front-ends` to the Lisp front-end change, because that scenario needs two front-ends.

The definition tier is the only new core package in M4. ADR-0084 owns the model; ADR-0081 owns the pin (validated at `Build`, hashed into the manifest, version pinned per run); ADR-0085 owns the language port and its admitted capability set.

## Goals

- One language-agnostic, behavior-free definition model, declared in one package.
- One canonical shape every front-end parses into, `Explain` prints and the manifest hash covers.
- `Build` admission that covers every verb, every schema, both language refusals and the definition pin.
- The shipped registration surface, with no reference to a surface that does not exist.
- No frozen port method change, no new scenario id, no added dependency in `std`.

Non-goals: the expression languages themselves (`adapter/cel`, `adapter/lispico`), the Lisp definition front-end, and the scripts tier, which v1 does not admit.

## Decisions

### 1. Ports

`core/flowdef` carries `Capability`, `Lang`, `ExprLang`, `Data`, `Value`, `ExprEnv`, `CostEstimate`, `ExprBudget`, `Program`, `Definition` and `DefinitionParser` exactly as the Contract declares them (`openspec/specs/languages/spec.md:25-81`). They are not redeclared in the spec delta and no method is added to any of them.

`Definition` keeps its illustrative tier in the spec: the Contract block that declares it stays as it is, and the concrete shape below is fixed by ADR-0198 so both front-ends and the manifest agree on one form.

### 2. Concrete definition model

```go
package flowdef

// Data is the run-scoped data object every step's expressions read and write.
type Data map[string]any

type StepKind string

const (
	StepCall   StepKind = "call"
	StepDo     StepKind = "do"
	StepFor    StepKind = "for"
	StepFork   StepKind = "fork"
	StepSwitch StepKind = "switch"
	StepTry    StepKind = "try"
	StepWait   StepKind = "wait"
	StepListen StepKind = "listen"
	StepSet    StepKind = "set"
	StepRaise  StepKind = "raise"
)

type Definition struct {
	Name    string
	Version string
	Steps   []Step
}

// Step carries exactly one payload, the one its Kind names.
type Step struct {
	ID     string
	Kind   StepKind
	Input  string // expression over the run Data; empty reads the whole Data
	Output string // expression over the step result; empty writes the result
	Call   *CallStep
	Do     []Step
	For    *ForStep
	Fork   *ForkStep
	Switch *SwitchStep
	Try    *TryStep
	Wait   *WaitStep
	Listen *ListenStep
	Set    *SetStep
	Raise  *RaiseStep
}

type CallKind string

const (
	CallFlow  CallKind = "flow"
	CallTool  CallKind = "tool"
	CallModel CallKind = "model"
)

// Schema names the message schema a call consumes or produces: a registry
// schema name, or an inline JSON Schema document when Name is empty.
type Schema struct {
	Name string
	Doc  json.RawMessage
}

type CallStep struct {
	Kind     CallKind
	Name     string // registered flow, tool or model profile, selected literally
	In       Schema
	Out      Schema
	Approval bool // the definition declares approval: required
}

type ForStep struct {
	Max  int // mandatory and positive
	Body []Step
}

type OnError string

const (
	FailFast OnError = "failFast"
	Collect  OnError = "collect"
)

type ForkStep struct {
	Parallelism int // mandatory and positive
	OnError     OnError
	Body        []Step
}

type SwitchStep struct {
	Expr     string // exactly one of Expr and Classify is set
	Classify *ClassifyStep
	Cases    []Case
}

type ClassifyStep struct {
	Profile string
	Labels  []string
}

type Case struct {
	Match string // an expression result or a label
	Body  []Step
}

// TryStep catches a failing body step with the fallback body. Model and tool
// retries stay in the chains.
type TryStep struct {
	Body  []Step
	Catch []Step
}

type WaitStep struct {
	Duration time.Duration
}

type ListenStep struct {
	Event string
	Key   string // the correlation key
}

type SetStep struct {
	Expr string
}

type RaiseStep struct {
	Message string
}
```

### 3. Validation

Validation runs at `Build`, in this order, and every failure names the step it came from:

| Rule | Failure |
|---|---|
| `Definition.Name` non-empty, `Steps` non-empty | definition rejected, naming the field |
| every `Step.ID` non-empty and unique in its body scope | definition rejected, naming the duplicate id |
| `Kind` is one of the ten verbs and exactly its payload is set | definition rejected, naming the step and the kind |
| `call.Name` non-empty and resolvable by name in the registry | rejected, naming the step and the missing name |
| `call.In` matches the producing step's `Out` schema | rejected, naming both steps |
| a `call` names a message schema absent from the configured schema registry | rejected, naming the step and the schema |
| `for.Max` present and positive | rejected, naming the step |
| `fork.Parallelism` present and positive; empty `onError` defaults to `failFast` | rejected, naming the step |
| `switch` sets exactly one of `Expr`, `Classify`; `Cases` non-empty; `Classify.Labels` non-empty | rejected, naming the step |
| `try.Catch` non-empty | rejected, naming the step |
| `wait.Duration` positive | rejected, naming the step |
| `listen.Event` and `listen.Key` non-empty | rejected, naming the step |
| `set.Expr` non-empty | rejected, naming the step |
| `raise.Message` non-empty | rejected, naming the step |
| every `Input`/`Output` and verb expression compiles with the configured `ExprLang`, references only `ExprEnv` names, and reaches no host call | compilation fails |
| no step selects a flow, tool or model by a tainted value; `call.Name` is a literal | rejected under the taint rule |

Name resolution is the only place the registry is read: a `flow` name resolves against the definitions registered before `Build`, a `tool` name against the tools those flows declare, and a `model` name against the configured profiles.

### 4. `std/flowdef` and the shared restricted YAML reader

`std/flowdef` parses canonical JSON with `encoding/json` and YAML with the restricted reader in `std/internal/yamlmini`, which the skills package also uses for frontmatter; one reader, two callers, no third-party YAML dependency in `std`. The accepted subset is: block mappings, block sequences, plain, single-quoted and double-quoted scalars, integers, booleans, `null`, and `#` comments. Anchors, aliases, tags, merge keys, multi-document streams, flow collections and block scalars are rejected rather than approximated. A rejected document fails with an error naming the line and the construct; a key is never dropped in silence. The subset and its failure mode are recorded in ADR-0192 and ADR-0198.

The front-end is a `DefinitionParser`: `Parse(src []byte) (flowdef.Definition, error)`. It is deterministic and language-agnostic, and its output is the canonical form `Explain` prints and the manifest hashes.

### 5. `std/flow.Compile`

```go
func Compile(def flowdef.Definition, opts ...CompileOption) (gohan.Flow[flowdef.Data, flowdef.Data], error)
```

Compilation maps each verb onto the shipped recipes and the agent flow. A `call` becomes a governed call (a flow invocation, a gated tool call, or a model call through the flow's chains); `do` composes its body sequentially; `for` compiles its body once and runs it under the mandatory bound; `fork` compiles its body under the parallelism and error policy; `switch` becomes a route over the expression result or a classification over the declared labels; `try` composes its body with the fallback body as the catch branch; `wait` suspends as scheduled; `listen` suspends as awaiting an external event under its correlation key; `set` writes `Data`; `raise` fails the step with a permanent error naming its message. Steps that declare `approval: required` compile to a call that forces `Ask`, and the `ApprovalRequest` carries the definition name and the step id.

A definition compiles to one flow over `flowdef.Data`, so a compiled definition can be registered like any other flow and can be a route target of another definition. Compilation itself performs the validation of decision 3; nothing is deferred to run time except expression evaluation.

### 6. Registration surface

`Build` resolves a definition's calls against the shipped registry: the definitions registered through `WithNativeAgent` and `WithForeignAgent` before `Build`, and the tools those flows declare, resolved by name. A `stack.RegisterFlow(name, flow)` surface is not part of the shipped API and no definition shape refers to it. The `languages` delta replaces the Contract sentence that names it, and the replacement names the shipped options instead.

### 7. `ErrLangNotAdmitted`

`core/types` gains `ErrLangNotAdmitted`. `Build` returns it for an `ExprLang` whose declared capability set lacks `Deterministic + StepLimit`, and for the script role, which v1 does not admit. The `messages` catalog records the sentinel in the existing `gohan.configuration` row beside the other build- and startup-time errors rather than under a new public problem code: the refusal happens at `Build`, before any run exists, and no new code is needed for it. The catalog requirement keeps its prose, its fenced table and its scenario; only that row's source list changes, and the `languages` delta declares the sentinel in a code block so the catalog names a declared error.

### 8. Delta shape

The change proposes no new scenario id, and the `languages` requirement that owns this behavior already exists with eight scenarios. A delta requirement owns at least one scenario, so new normative text for the model, the front-end, `Compile` and admission lands in the body of that existing requirement, which the delta restates in full with all eight scenarios unchanged. Ownership of the assertions is unaffected: this change asserts the five `languages` ids and `engines.definition-pinned-across-deploy`; `languages.expression-cannot-escape`, `languages.expression-budget` and `languages.same-definition-two-front-ends` stay with the changes that own them.

### 9. Registration, retention and the pinned version

`WithDefinitions(DefinitionSource)` registers definitions with `Build`. A source carries either a parsed `flowdef.Definition` or a `flowdef.DefinitionParser` with source bytes, so `Build` parses through the declared front-end while `core` stays free of `std`. `WithDefinitionCompiler` carries the compilation floor (`std/flow.Compiler()`); `Build` fails when a definition is registered without one. `WithSchemas` supplies the named message-schema registry, `WithExprLang` and `WithExprEnv` supply the expression language, and `WithScriptLang` exists only to refuse the script role in v1 with `ErrLangNotAdmitted`.

`Build` validates every definition under decision 3 before compiling it, retains each admitted version on the `Stack`, and registers each admitted definition as a flow through the existing foreign-resolution path, so `Conversation`, checkpoints and resume serve definitions with no new registration surface. `Stack.DefinitionFlow(name)` returns the compiled `gohan.Flow[flowdef.Data, flowdef.Data]`.

Two adjacent steps in one body compare schemas by resolution: a named schema resolves through `WithSchemas` (an unknown name fails the build), an inline `Doc` is used as written, and two constrained sides must be canonically equal. Equality, not subsumption, is the v1 rule.

The release manifest keys definitions `name@version` over `flowdef.CanonicalJSON`, so every admitted version reaches the release identity. A run stamps `RunInfo.DefinitionVersion` with the definition's current version; suspension copies it into the checkpoint inside the existing `run` object, and resume selects exactly that retained version and emits `gohan.definition.version`. A pinned version the deployment no longer registers refuses resume with `ErrCheckpointIncompatible`, naming the definition and the version, rather than silently upgrading.

A `call` step that declares `approval: required` executes under `types.StepApproval` carried on the context; the gate forces `Ask` after hard denies, live control and taint denial — before the grant check and the decider — so no grant or policy bypasses a step-declared approval, and the `ApprovalRequest` carries the definition and the step through suspension.

## Frozen contracts

1. `core/flowdef` declares the ports exactly as `openspec/specs/languages/spec.md:25-81` carries them. No method is added to `Lang`, `ExprLang`, `Program` or `DefinitionParser`.
2. `Definition` stays illustrative in the spec; the concrete shape is decision 2 of this document and ADR-0198.
3. `Compile(def flowdef.Definition, opts ...CompileOption) (gohan.Flow[flowdef.Data, flowdef.Data], error)` in `std/flow`.
4. `std` gains no third-party dependency; `std/internal/yamlmini` is the only YAML reader and serves `std/flowdef` and `std/skills`.
5. The registry is the shipped one: `WithNativeAgent`, `WithForeignAgent`, flow and tool names, model profiles. No `RegisterFlow` surface is introduced.
6. `ErrLangNotAdmitted` is a sentinel in `core/types`, catalogued in the `gohan.configuration` row.
7. The script role is refused in v1 with `ErrLangNotAdmitted`.
8. No scenario id is added, moved or re-registered by this change; the six asserted ids keep their `capability`, `origin` and `deferred_to` values in `openspec/scenarios.json`.
9. English only; artifacts carry no tooling or process references.

## Risks

- **Model growth.** The step vocabulary is the spec's ten verbs. A verb that is not in the spec is a spec change first, not a struct field.
- **Restricted YAML.** The subset rejects documents a full parser accepts. The failure must be loud and named, never a silently dropped key, and the two callers must agree on the grammar.
- **Schema checking at the boundary.** `In`/`Out` compatibility is checked between adjacent steps only; a schema a definition names but the registry does not declare fails the build rather than passing as an opaque name.
- **Compile breadth.** One compiled flow per definition keeps the model simple; a definition that needs per-step parallelism beyond `fork` would push toward generated flows, which this change does not do.
- **Model calls replay on resume.** A resumed definition re-executes from its start; tool calls replay from their journaled call identity, so a granted approval is not re-asked, but `call model` steps run again. A definition whose later approvals depend on model text is therefore sensitive to that drift until model calls carry a per-step journal identity.

## Migration Plan

Additive. `core/flowdef`, `std/flowdef`, `std/internal/yamlmini` and `std/flow.Compile` are new; `ErrLangNotAdmitted` is a new sentinel; the `languages` and `messages` deltas sync at admission and replace one existing requirement in each. `types.RunInfo`, `permission.ApprovalRequest`, `permission.ToolInvocation`, `types.SuspendError`, `chains.Explanation` and the checkpoint approvals gain additive fields; `checkpointEnvelopeVersion` stays 2. Nothing shipped changes shape, so no caller migrates. Registration of the deltas and the types index regeneration happen in task 1.1, and the behavior lands with an exact-id subtest per scenario.
