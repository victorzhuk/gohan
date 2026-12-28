## ADDED Requirements

### Requirement: Assembler function seam

The normative assembly seam SHALL be the function type `func(context.Context, AssembleInput) (ModelRequest, error)` carried by `NativeSpec.Assemble` and `runtime.AgentRun.Assemble`, matching the shipped registration and runtime APIs rather than an unshipped `Assembler` interface.

#### Scenario: Assembler function seam matches shipped registration
ID: `assembly.function-seam-contract`
- **WHEN** `task spec:types` compares `openspec/specs/assembly/spec.md` with `core/`
- **THEN** no unshipped `Assembler` interface port is declared and `NativeSpec.Assemble` / `AgentRun.Assemble` share the normative function signature
