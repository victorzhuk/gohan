# ADR-0262: Declarative replay bounds

Status: accepted

## Context

The declarative flow runtime (`std/flow/defrun.go`) replays suspensions by step path, but four seams break under composition: external listen delivery is dropped on Resume/Recover, journal call IDs collide across runs and try branches, a nested definition cannot call a tool declared only by the child, and recursive `CallFlow` graphs bypass workflow bounds.

## Decision

1. **Listen delivery on resume.** Satisfaction state persists with the suspension so Resume and Recover deliver the external event without `AgentRun.Input`; the step's output rule runs on delivery. The runtime routes delivery to the listen step, not only pending tool calls.
2. **Run-scoped journal IDs.** Call IDs compose definition, path, run identity, and a try-branch discriminator for both body and catch steps. A later run in the same session cannot replay an old effect; a catch step sharing a body step ID cannot collide.
3. **Nested tool admission.** Admission binds the union of tools reachable through `CallFlow`, so a child-declared tool resolves in the nested run.
4. **Cycle rejection and depth bound.** Admission rejects a cyclic `CallFlow` graph with a bounded error before execution. Invocation enforces a depth bound as a backstop so a malformed graph that escapes admission ends at a run limit instead of exhausting process resources.

## Consequences

- `runtime.callflow-cycle-rejected` is a new normative runtime requirement.
- Declarative replay preserves external events, effect isolation across runs, nested tool admission, and bounded recursion.
