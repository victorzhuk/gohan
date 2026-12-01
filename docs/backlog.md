# Backlog

Candidates raised after the capability freeze (ADR-0098). Each entry names the evidence and the seam it would touch; none is normative until promoted by an ADR.

| Candidate | Evidence | Seam |
|---|---|---|
| Detached children with push-based completion (Q25) | harness guides: push completion, kill by label | `subflows`, `suspension` |
| CaMeL-style planner over `flowdef`/`ExprLang` (Q26) | CaMeL, dual-LLM | `languages`, `taint` |
| Script tier for embedded languages (Q21/Q22) | WASM host-driven suspension | `languages` |
| `ToolProgress` event for long-running tools (`gohan.Progress(ctx, msg)`) | data-analyst UX | `tools`, `streams`, `agui` |
| Reconcile labelled Docker resources after ambiguous create errors | The surviving Docker row from the 2026-11-30 grill. A successful daemon create followed by a lost response can leave a resource behind. `Enumerate` and `CloseByRef` recover it today. | `adapter/docker` Open failure cleanup |
| Erase journal entries with the subject | `EraseSubject` does not remove journal entries. They expire under `DefaultJournalTTL`. | `redaction` |
| Use a dedicated erasure scope | Cross-subject erasure currently accepts `types.ScopeSessionRead`. A dedicated scope changes the authorization contract for existing erasers. | `identity`, `redaction` |
| Enforce the governance audit when exporting graphs | `FromWorkflow` and `FromRunnable` do not run `Check`. ADK marks governed nodes by name. | `adkflow`, `einoflow` |
| Map multimodal messages in Eino history | `toSchemaMessages` does not map image, audio, file, or document blocks. | `adapter/eino` |
| Narrow the telemetry spool lock | Caller redaction, diagnostics callbacks, and fsync run under the spool mutex. Define callback re-entrancy before changing the lock scope. | `telemetry` |
| Model authentication in OpenAPI | `api/gohan.yaml` has no security scheme. A generated security handler would change the API. | `httpapi` |
| Align Eino live and replay tool results | Live results cross the runtime boundary as envelope JSON. Replay retains the structured result. | `adapter/eino` |
| Report checkpoint marshal errors | `withCheckpoint` in both runtimes discards marshal errors. | `adapter/eino`, `adapter/adkgo` |
| Use the current ADK suspension payload | The ADK runtime can build a `SuspendError` from a stale `suspendPayload`. | `adapter/adkgo` |
| Make handoff control writes conditional | A model handoff can overwrite `ControlHuman` after takeover. | `flow`, session control |
| Remove the metadata row lock | PostgreSQL `Meta` still reads under `FOR UPDATE`. | `adapter/postgres` |
| Fence control and lease admission | A run can lease after takeover's control read and lookup. | `flow`, stores |
| Align PostgreSQL load authorization | A non-owner needs `session:read` for `Load`, while the identity contract admits writes on `session:write`. | `identity`, `adapter/postgres` |
| Fail closed for other absent erasers | Runs, events, checkpoints, outputs, notes and redaction maps can still skip absent erasers. | `redaction` |
| Report grants in HTTP erasure | The HTTP response omits `grants` until `adapter/httpapi` can pin a root with that field. | `adapter/httpapi` |
| Review PostgreSQL erasure evidence | Check whether `Stores.EraseSubject` discards checkpoint blob refs and omits `AuditErasure`. | `adapter/postgres` |
| Review cross-owner and held-child cascade erasure | Cascade-only sessions outside `Deleted` can lose runs without a record and retain events, checkpoints and notes. | `redaction`, stores |
| Fence run creation against session erasure | A `Start` committed after run deletion can leave a run and events for a removed session. Check session existence or add a foreign key. | `stores`, `adapter/postgres` |
| Separate recreated session erasure generations | Session completion can clear a newer pending record with the same session ID. | `redaction`, stores |
| Propagate context to memory cascade dependents | The memory cascade uses `context.Background()` for dependents. | `core/stores` |
| Remove events during ordinary session cascades | `Delete` and `Purge` leave events of cascade-deleted runs although `stores.delete-cascades` includes events. | `stores` |
| Guard PostgreSQL run ID reuse | PostgreSQL does not reject reuse of a run ID while its erasure record is pending. | `adapter/postgres` |
