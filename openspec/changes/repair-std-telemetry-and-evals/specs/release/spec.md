## ADDED Requirements

### Requirement: Online evaluation redaction identity, window rollover, and calibration bounds

`Online` workers MUST attach `RunInfo` to each job context before redacting evidence, track live in-flight jobs separately from per-window `Rates.Unknown` so window rollover cannot drive `Unknown` negative, count synchronous `Ingest` errors as unresolved, and enforce the calibration policy documented in ADR-0255. `calibration` MUST accept exact `mae == MaxClassError` (including `0.0`) and reject `NaN`. `Gate.Decide` MUST fail closed on `NaN`.

#### Scenario: Online worker redacts with shipped Redactor
ID: `release.online-eval-redaction-identity`
- **WHEN** `Online` runs an evaluation job wired with `std/redact.Redactor`
- **THEN** evidence redaction receives `RunInfo` and succeeds without `ErrMissingIdentity`

#### Scenario: Window rollover keeps Unknown non-negative
ID: `release.online-window-roll-unknown-safe`
- **WHEN** an online evaluation window rolls while prior-window jobs remain in flight and later complete
- **THEN** `Rates().Unknown` never becomes negative and budget overshoot protection stays active

#### Scenario: Calibration accepts exact boundary and zero error
ID: `release.calibration-exact-boundary`
- **WHEN** a judge achieves `mae == MaxClassError` (including `mae == 0.0` against `0.0`)
- **THEN** calibration accepts the judge while rejecting `NaN`
