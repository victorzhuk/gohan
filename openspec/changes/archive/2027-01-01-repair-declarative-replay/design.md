# Design

## Context

The declarative frontend (`defRuntime`) replays suspensions by step path, but four seams break under composition: listen satisfaction reads only live input, journal IDs lack run identity, admission binds only own-step tools, and the call graph is never checked for cycles. Grill 6 verified each against current source; no runtime evidence was collected.

## Decisions

- **Listen delivery on resume (std-1):** satisfaction state persists with the suspension so Resume and Recover deliver the external event without `AgentRun.Input`; the step's output rule runs on delivery. The runtime routes delivery to the listen step, not only pending tool calls.
- **Run-scoped journal IDs (std-2):** call IDs compose definition, path, run identity, and a try-branch discriminator for both body and catch steps. A later run in the same session cannot replay an old effect; a catch step sharing a body step ID cannot collide. The governed wrapper and journal keying stay unchanged.
- **Nested tool admission (std-3):** admission binds the union of tools reachable through `CallFlow`, so a child-declared tool resolves in the nested run. The parent's `AgentRun` carries the admitted set.
- **Cycle rejection and depth bound (std-4):** admission rejects a cyclic `CallFlow` graph with a bounded error before execution (ADR-0262, runtime delta). Invocation enforces a depth bound as a backstop so a malformed graph that escapes admission ends at a run limit instead of exhausting process resources.

## Verification

Focused `-race` witnesses (`timeout 2m go test -timeout 2m -race -p 2 -parallel 2 ./std/flow/... ./core/...` scoped to the definition admission tests), then `just lint`, `just spec`, `just test`. Driver-requested witnesses: external listen delivery through Resume and Recover, independent and catch-branch tool effects, nested tool admission, cycle rejection.
