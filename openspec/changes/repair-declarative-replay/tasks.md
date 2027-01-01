# Tasks

## 1. Decision record and delta

- [ ] 1.1 Write `docs/adr/0262-declarative-replay-bounds.md` (numbering follows 0261) and sync the `runtime` delta: CallFlow admission rejects cyclic graphs. Register `runtime.callflow-cycle-rejected` in `openspec/scenarios.json`.

## 2. Replay and admission fixes

- [ ] 2.1 Route external listen delivery through Resume and Recover (`std/flow/defrun.go:630-658`); satisfaction persists with the suspension and the output rule runs on delivery (`core/resume.go:787,1296-1314`, `core/recover.go:491` read-only). Witness `runtime.listen-delivery-on-resume` (std-1).
- [ ] 2.2 Compose journal call IDs with run identity and a try-branch discriminator for body and catch steps (`std/flow/defrun.go:90-92,176-185,387-392,417-422`); a later run or shared catch/body ID cannot replay stale effects. Witness `runtime.journal-call-id-run-scoped` (std-2).
- [ ] 2.3 Bind tools reachable through `CallFlow` at admission (`core/definition_options.go:326-355,384-420`) so a child-declared tool resolves in the nested run (`std/flow/defrun.go:310-322,400-409`). Witness `subflows.nested-tool-admission` (std-3).
- [ ] 2.4 Reject cyclic `CallFlow` graphs at admission and enforce an invocation depth backstop (`core/definition_options.go:466-517`, `std/flow/defrun.go:101-116,310-322`). Witness `runtime.callflow-cycle-rejected` (std-4).

## 3. Integration check

- [ ] 3.1 Register the four scenario IDs in `openspec/scenarios.json` (confirm namespace uniqueness), regenerate `docs/design/types.md`, run `just lint`, `just spec`, `just test`, and the focused `-race` suites; record revision, commands, exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
