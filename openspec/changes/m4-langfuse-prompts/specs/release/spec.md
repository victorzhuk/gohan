# release delta

## MODIFIED Requirements

### Requirement: Evaluation provenance is durable

Results MUST retain evaluator versions, evidence references, sampling probability and release identity. Retried exports MUST preserve evaluation IDs. Evaluation export MUST use the shipped `types.RecordSink` and `types.SignalEval` records. The Langfuse adapter MUST translate `ExportRecord.Eval` to its ingestion API without introducing a new sink or record shape. A destination that does not admit `SignalEval` MUST fail with `types.ErrExportUnsupportedSignal`.

#### Scenario: Result export resumes
ID: `release.online-provenance`
- WHEN a sampled result is exported after an outage and restart
- THEN its identity, provenance and independent scores survive without identity metric labels
