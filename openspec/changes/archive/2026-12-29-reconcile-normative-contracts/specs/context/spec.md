## ADDED Requirements

### Requirement: Compaction fallback and publication exception promotion

The compaction guard-rejection fallback, measurement mismatch refusal, and durable publication rules SHALL be expressed directly as normative scenarios rather than entries in `openspec/scenario_exceptions.json`.

#### Scenario: Oversized fallback fails closed
ID: `context.compaction-fallback-oversized`
- **WHEN** the compaction fallback result still exceeds the resolved context budget
- **THEN** compaction fails closed without publishing an oversized summary

#### Scenario: Fallback requires non-nil estimator
ID: `context.compaction-fallback-required-nil-estimator`
- **WHEN** active compaction configures a fallback with a nil token estimator
- **THEN** construction or invocation fails closed

#### Scenario: Fallback requires positive budget
ID: `context.compaction-fallback-required-no-budget`
- **WHEN** active compaction configures a fallback with no resolvable token budget
- **THEN** construction or invocation fails closed

#### Scenario: Measurement mismatch fails closed
ID: `context.compaction-measure-mismatch-failclosed`
- **WHEN** pre-compaction and post-compaction token measurements disagree on the active estimator
- **THEN** compaction fails closed without mutating history

#### Scenario: Compaction publication survives crash
ID: `context.compaction-publication-survives-crash`
- **WHEN** a compaction publication is recorded durably and the process restarts before append completion
- **THEN** reconciliation preserves the publication identity and does not duplicate the compaction record

#### Scenario: Compaction stage publishes once
ID: `context.compaction-stage-publishes`
- **WHEN** the compaction stage accepts a summary under a publication identity
- **THEN** the publication record is persisted once before the session append completes
