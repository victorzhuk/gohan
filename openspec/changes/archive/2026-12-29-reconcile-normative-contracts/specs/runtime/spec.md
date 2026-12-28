## ADDED Requirements

### Requirement: Foreign progress, effect callbacks, and unfenced runtime ports

`Runtime` and `Stepper` MUST reside in normative Go code blocks without `(illustrative)` markers. Normative `State` MUST declare `Foreign *ForeignProgress` (ownership, serialization, version handling, and replay semantics), and `AgentRun` MUST declare `ModelEffect` and `BatchEffect` callbacks with their invocation requirements. The misplaced `v0.2.0` release/apicheck requirements and their 6 ID-less scenarios move to `release`.

#### Scenario: Runtime ports and state fields match shipped code
ID: `runtime.ports-and-foreign-state-parity`
- **WHEN** `task spec:types` compares `openspec/specs/runtime/spec.md` with `core/runtime/runtime.go`
- **THEN** `Runtime` and `Stepper` report `match`, `State.Foreign` is declared, and `AgentRun` declares `ModelEffect` and `BatchEffect`

#### Scenario: Runtime execution leaks no goroutines
ID: `runtime.no-goroutine-leak`
- **WHEN** `conformance.Runtime` completes, cancels, or breaks early from a governed run
- **THEN** no runtime-started goroutine survives past iterator teardown
