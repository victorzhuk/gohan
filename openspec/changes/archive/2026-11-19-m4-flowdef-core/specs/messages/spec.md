# messages delta

## MODIFIED Requirements

### Requirement: Error catalog

`ProblemOf` MUST be the only place a Go error becomes client-facing. The catalog is closed and versioned with the spec; every sentinel and typed error a spec defines has a row, and `spec:types` fails when one does not — except the three that never reach a transport: `*SuspendError`, the suspension signal, `ToolError`, tool-result data the model reads, and `ToolArgsError`, which becomes the same model-visible `Failed`/`Permanent` result. `Explain` prints the catalog.

```
| Code | Kind | HTTP | Source |
|---|---|---|---|
| `gohan.no_principal` | Permanent | 401 | `ErrNoPrincipal` |
| `gohan.session_forbidden` | Permanent | 403 | `ErrSessionForbidden` |
| `gohan.approver_not_eligible` | Permanent | 403 | `ErrApproverNotEligible` |
| `gohan.run_active` | Retryable (`RetryAfter` = lease remaining) | 409 | `ErrRunActive` |
| `gohan.run_not_active` | Permanent | 409 | `ErrRunNotActive` |
| `gohan.session_held` | Permanent | 409 | `ErrSessionHeld` |
| `gohan.mailbox_full` | Retryable (`RetryAfter` 1 s) | 429 | `ErrMailboxFull` |
| `gohan.resume_inside_run` | Permanent | 409 | `ErrResumeInsideRun` |
| `gohan.operation_exists` | Permanent (carries `run_id`) | 409 | `ErrOperationExists` |
| `gohan.token_consumed` | Permanent | 410 | `ErrTokenConsumed` |
| `gohan.token_expired` | Permanent | 410 | `ErrTokenExpired` |
| `gohan.token_mismatch` | Permanent | 422 | `ErrTokenMismatch` |
| `gohan.input_invalid` | Permanent | 422 | `ErrInputInvalid`, `ErrNotSuspendable` |
| `gohan.empty_history` | Permanent | 422 | `ErrEmptyHistory` |
| `gohan.session_handed_off` | Permanent | 409 | `ErrSessionHandedOff` |
| `gohan.blob_too_large` | Permanent | 413 | `ErrBlobTooLarge` |
| `gohan.limit_exceeded` | Permanent (carries `limit`) | 429 for quota pools, else 422 | `*LimitExceededError` |
| `gohan.shutting_down` | Retryable (`RetryAfter` 1 s) | 503 | `ErrShuttingDown` |
| `gohan.checkpoint_incompatible` | Permanent | 409 | `ErrCheckpointIncompatible` |
| `gohan.tool_denied` | Permanent (carries `tool`) | 403 | gate `DenyVerdict`, `TaintDenied`, `EgressDenied`, `ShadowSuppressed` |
| `gohan.guard_blocked` | Permanent (carries `stage`) | 422 | `GuardBlockedError` |
| `gohan.provider_key_missing` | Permanent | 422 | `ErrNoProviderKey` |
| `gohan.provider_key_rejected` | Permanent (carries `key_id`) | 422 | `ModelError{ClassAuth}` on a tenant key |
| `gohan.model_rate_limited` | Retryable (`RetryAfter` from provider) | 429 | `ModelError{ClassRateLimited}` after the chain gave up |
| `gohan.model_unavailable` | Retryable | 503 | `ModelError{ClassTransient}`, breaker open |
| `gohan.model_version_drift` | Permanent | 409 | `ModelError{ClassVersionDrift}` after every endpoint drifted |
| `gohan.context_overflow` | Permanent | 422 | `ModelError{ClassContextOverflow}` after the backstop |
| `gohan.content_policy` | Permanent | 422 | `ModelError{ClassContentPolicy}` |
| `gohan.aborted` | Permanent (carries `reason`) | 422 | `*AbortError` |
| `gohan.stream_interrupted` | Retryable | — (client-side) | stream closed without `done` or `error` |
| `gohan.configuration` | Permanent | 500 | build- and startup-time errors that reach a request only through misconfiguration: `ErrToolName`, `ErrToolCollision`, `ErrToolDescription`, `ErrManifestDrift`, `ErrToolSetDrift`, `ErrMemoryStoreRequired`, `ErrNoTokenEstimator`, `ErrSessionIndexRequired`, `ErrSchemaTooOld`, `ErrPartitionMissing`, `ErrShutdownIncomplete`, `ErrEgressPolicyRequired`, `ErrLangNotAdmitted` |
| `gohan.version_conflict` | Permanent | 409 | `ErrVersionConflict` |
| `gohan.structured_output` | Permanent | 422 | `ErrStructuredOutput` |
| `gohan.chain_step` | Permanent | 500 | `StepError` |
| `gohan.subflow_partial` | Permanent | 422 | `PartialError` |
| `gohan.outcome_unknown` | Retryable | 409 | `UncertainOutcomeError` |
| `gohan.export_refused` | Permanent (delivery-path diagnostic; surfaces through export diagnostics, never `ProblemOf`) | 500 | `ErrExportUnsupportedSignal`, `ErrIncompatibleReplay`, `ErrUnknownDestination`, `ErrExportQueueFull`, `ErrInstrumentLimit`, `ErrInstrumentConflict`, `ErrDimensionLimit`, `ErrSeriesLimit`, `ErrExportShutdown` |
| `gohan.spool_refused` | Permanent (delivery-path diagnostic; surfaces through spool diagnostics and returned errors, never `ProblemOf`) | 500 | `ErrSpoolLocked`, `ErrSpoolConfig`, `ErrSpoolQuota`, `ErrSpoolDiskFull`, `CorruptionError` |
| `gohan.internal` | Permanent | 500 | any other error, including `ErrSignalsPending` escaping the runtime (a bug) |
```

#### Scenario: every sentinel has a code
ID: `errors.every-sentinel-has-code`
- WHEN `spec:types` runs
- THEN every sentinel and typed error declared in a spec appears in the catalog, and a missing row fails the check
