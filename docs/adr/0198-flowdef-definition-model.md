# ADR-0198: The `flowdef` definition model, its concrete step shape, the shipped registration surface for definitions, and `ErrLangNotAdmitted`

Date: 2026-11-17
Status: Proposed (m4-flowdef-core)

## Context

ADR-0084 owns the behavior-free, language-agnostic definition model, and ADR-0081 owns the pin it feeds: a definition is validated at `Build`, hashed into the manifest in canonical form, pinned per run, and an old version is retained while a pending run needs it. ADR-0085 owns the `Lang` port and its admitted capability set.

The `languages` Contract declares the model only as illustrative (`openspec/specs/languages/spec.md:61-65`) and describes the ten verbs in prose. Two front-ends must parse into one identical shape, and the manifest hash covers that shape, so the concrete form has to be fixed once. Its `Build` paragraph also says `Build` validates every call against the registry "(`stack.RegisterFlow(name, flow)`, tools by name)" (`:86`). No shipped package declares that method: definitions are registered before `Build` through `WithNativeAgent(NativeSpec)` (`core/native_options.go:53`), externally driven flows through `WithForeignAgent(ForeignSpec)` (`:100`), and the flow name reaches both through `NativeSpec.Request` (`core/build.go:51-66`), with the tools a definition declares resolved by name and a duplicate flow name failing the build.

The sentinel `ErrLangNotAdmitted` appears in a scenario (`openspec/specs/languages/spec.md:124-126`) but no spec code block declares it, and no catalog row names it, so the closed catalog at `openspec/specs/messages/spec.md:228-277` would reject a row that named an undeclared error.

## Decision

### The model

`core/flowdef` carries the ports the Contract declares, unchanged: `Capability`, `Lang`, `ExprLang`, `Data`, `Value`, `ExprEnv`, `CostEstimate`, `ExprBudget`, `Program` and `DefinitionParser`. The model is behavior-free: it holds data and no execution logic. `Definition` keeps its illustrative tier in the spec.

### The step shape

One `Definition` holds ordered `Step` values, and a `Step` holds exactly one payload, the one its `Kind` names:

```go
type Definition struct {
	Name    string
	Version string
	Steps   []Step
}

type Step struct {
	ID     string
	Kind   StepKind
	Input  string
	Output string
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
```

`StepKind` is one of `call`, `do`, `for`, `fork`, `switch`, `try`, `wait`, `listen`, `set`, `raise`. `CallStep` names a registered `flow`, `tool` or `model` literally, carries its `In`/`Out` schema reference and the `approval: required` flag. `ForStep` carries the mandatory positive `Max`. `ForkStep` carries the mandatory positive `Parallelism` and an `OnError` of `failFast` (default) or `collect`. `SwitchStep` carries either an expression or a `ClassifyStep` with a profile and labels, plus its cases. `TryStep` carries a body and a fallback body. `WaitStep` carries a duration, `ListenStep` an event and a correlation key, `SetStep` an expression, `RaiseStep` a message. `Input`/`Output` are expressions over the run-scoped `Data`, and no step selects a flow, tool or model by a tainted value.

`Build` validates the shape: ids present and unique in their scope, kind and payload agree, every call name resolves in the registry, adjacent schemas match, every declared bound is present and positive, every switch picks exactly one mechanism, every expression compiles and reaches no host call, and a `call` step that declares approval forces the gate to ask and names the definition and step in its `ApprovalRequest`. `std/flow.Compile` turns a validated definition into one `gohan.Flow[flowdef.Data, flowdef.Data]` by mapping the verbs onto the `std/flow` recipes and the agent flow. `std/flowdef` parses canonical JSON and YAML and shares the restricted YAML reader in `std/internal/yamlmini` with `std/skills`, so `std` gains no third-party dependency.

### Registration

A definition's calls resolve against the shipped registry: definitions registered through `WithNativeAgent` and `WithForeignAgent` before `Build`, their declared tools by name, and model profiles. No `stack.RegisterFlow` surface is introduced, because the definitions a build resolves are the ones its options registered, and that set is what the manifest covers. The languages spec's `Build` sentence is corrected to name the shipped options.

### The sentinel

`core/types` declares `ErrLangNotAdmitted`. `Build` returns it when the configured `ExprLang` lacks `Deterministic + StepLimit` and when the script role is offered, which v1 does not admit. The `messages` catalog names the sentinel in its existing `gohan.configuration` row beside the other build- and startup-time errors: the refusal happens before any run exists, and a new public problem code would describe a condition no client can observe. The languages delta declares the sentinel in a code block so the catalog names an error a spec declares.

## Consequences

- Both front-ends parse into one shape, and the manifest hash covers that shape, so `regenerate`, `Explain` and the pin agree.
- The step vocabulary is bounded by the ten verbs. A new verb is a languages spec change before it is a struct field.
- The definition registry is the build option set; there is no runtime registration surface and none is promised.
- `ErrLangNotAdmitted` is a build-time refusal with a catalog row and no new problem code.
- The restricted YAML reader rejects documents a full parser accepts, and a rejection is loud and line-named. `std/flowdef` and `std/skills` share it.

## References

- `openspec/specs/languages/spec.md:24-89`: Contract ports, the illustrative model and the `Build` paragraph this decision makes concrete and corrects.
- `openspec/specs/languages/spec.md:93-135`: the requirement and its eight scenarios, including `languages.language-admission`.
- `openspec/specs/messages/spec.md:228-277`: the closed error catalog the sentinel joins.
- `core/native_options.go:53` and `:100`, `core/build.go:51-66`: the shipped definition registration surface and the flow name it resolves.
- `docs/adr/0081-definitions-are-deployment-pinned-validated-at-build-hashed.md:7`.
- `docs/adr/0084-core-flowdef-a-behavior-free-language-agnostic-definition.md:7`.
- `docs/adr/0085-lang-port-with-a-declared-capability-set-deterministic.md:7`.
