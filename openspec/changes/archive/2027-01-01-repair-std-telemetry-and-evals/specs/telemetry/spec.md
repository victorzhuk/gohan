## ADDED Requirements

### Requirement: Crash-safe spool framing and bounds

`Spool` MUST bounds-check frame lengths before allocating on recovery, preserve segment append offsets across rollbacks, truncate partial writes unconditionally, and avoid resurrecting pre-roll records.

#### Scenario: Rollback and partial write leave segment valid
ID: `telemetry.spool-rollback-safe`
- **WHEN** a multi-record spool append fails mid-batch or encounters a partial write before segment sync
- **THEN** subsequent appends and restarts decode cleanly with no zero-filled gap, torn bytes, or resurrected pre-roll records

#### Scenario: Corrupt huge body length fails recovery without OOM
ID: `telemetry.spool-bounds-body-len`
- **WHEN** a segment header declares a `bodyLen` exceeding remaining file size or frame limit
- **THEN** `scanSegment` reports framing corruption or repairs the tail without allocating `bodyLen` bytes

### Requirement: Deadlock-free spool erasure and shutdown safety

`Spool` MUST keep strict lock order (`s.mu -> dd.mu -> st.mu`) without holding `s.mu` across caller redaction, diagnostics, or fsync (per ADR-0255), remove parked/expired IDs and acked erased `SignalEval` records, and keep repeated `Shutdown` safe while closing segment files.

#### Scenario: Concurrent erasure and append do not deadlock
ID: `telemetry.spool-no-deadlock-erasure`
- **WHEN** `EraseSubjects`, `Append`, `Flush`, and delivery `reclaim` execute concurrently under `-race`
- **THEN** all operations complete without deadlock or data race

#### Scenario: Spool erasure removes parked IDs and acked eval records
ID: `telemetry.spool-erasure-complete`
- **WHEN** `EraseSubjects` matches a subject across `SignalEval`, parked/expired deliveries, and acked segments
- **THEN** matching records and IDs are removed from disk and health reports

### Requirement: Export accounting and SignalEval redaction

`Pipeline` MUST include in-flight exports in `UnresolvedWork`, enforce `MaxInstruments`, and redact `SignalEval` reasons. `Metrics.Gauge` MUST ignore unregistered metrics.

#### Scenario: Pipeline counts in-flight exports on shutdown timeout
ID: `telemetry.export-unresolved-includes-inflight`
- **WHEN** `Pipeline.Shutdown` grace expires while an export batch is in flight
- **THEN** `UnresolvedWork` includes the in-flight records rather than reporting zero

#### Scenario: Eval reasons are redacted before export
ID: `telemetry.eval-reason-redacted-before-export`
- **WHEN** an eval result contains a reason matching the configured redaction policy
- **THEN** the exporter receives the redacted reason and no original matched text
