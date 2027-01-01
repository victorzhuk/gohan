# Backlog

Candidates raised after the capability freeze (ADR-0098). Each entry names the evidence and the seam it would touch; none is normative until promoted by an ADR.

| Candidate | Evidence | Seam |
|---|---|---|
| Detached children with push-based completion (Q25) | harness guides: push completion, kill by label | `subflows`, `suspension` |
| CaMeL-style planner over `flowdef`/`ExprLang` (Q26) | CaMeL, dual-LLM | `languages`, `taint` |
| Script tier for embedded languages (Q21/Q22) | WASM host-driven suspension | `languages` |
| `ToolProgress` event for long-running tools (`gohan.Progress(ctx, msg)`) | data-analyst UX | `tools`, `streams`, `agui` |
| Erase journal entries with the subject | `EraseSubject` does not remove journal entries. They expire under `DefaultJournalTTL`. | `redaction` |
| Declare `ClientBinder` in the egress contract | `docs/design/types.md:967` lists the exported `BindClient` interface with no normative spec declaration (grill6). Name it when the egress contract next changes. | `egress`, `notify` |
| Stream Exec overflow above 64 KiB to `OutputStore` | `adapter/docker/workspace.go:247` and `adapter/e2b/workspace.go:24` cap each stream at 64 KiB and drop later bytes; `std/sandbox` spills only the capped head, so output above 64 KiB is not retrievable by `Ref` (grill6). | `sandbox`, `outputs` |
