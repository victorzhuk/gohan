# ADR-0205: Interface declarations follow the shipped frozen ports

Date: 2026-11-17
Status: Proposed (m4-spec-types-portcheck)

## Context

The new port method-set check in `task spec:types` compared the normative interface blocks with the root module. It reported `Journal` missing `Unknown` and `SessionWorkspaceMeta` missing `ImportWorkspaceMeta`.

Both methods are already normative in prose. The journal contract lists a session's entries whose outcome is still `Unknown` (`openspec/specs/stores/spec.md:420`, formerly `:418`). The workspace metadata contract describes the legacy import (`openspec/specs/stores/spec.md:442`, formerly `:440`). The spec also declares `func ImportWorkspaceMeta` (`openspec/specs/stores/spec.md:287`, formerly `:286`). ADR-0168 records the import as part of the workspace metadata surface. The shipped interfaces are `core/stores/journal.go:56` and `core/stores/session.go:152`.

## Decision

Add `Unknown` to the `Journal` block and `ImportWorkspaceMeta` to the `SessionWorkspaceMeta` block. The declarations lagged the shipped ports. The prose was already complete.

This correction changes no port or signature. It adds no capability or scenario.

## Consequences

- Both rows read `match` in the `## Port method sets` table.
- `task spec:types` goes green on the unchanged tree.
- A future omission fails the task instead of passing silently.

## References

- `docs/adr/0203-port-method-set-check.md` - the port method-set check.
- `docs/adr/0168-sandbox-lifecycle-coordinator-fences-workspace-metadata.md` - the workspace metadata surface.
- `docs/design/compatibility.md` - the frozen port contract.
- `openspec/specs/stores/spec.md:420` (formerly `:418`) - journal recovery discovery.
- `openspec/specs/stores/spec.md:442` (formerly `:440`) - legacy workspace metadata import.
