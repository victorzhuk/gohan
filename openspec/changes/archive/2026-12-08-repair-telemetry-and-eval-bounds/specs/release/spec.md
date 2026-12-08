## MODIFIED Requirements

### Requirement: Online evaluation is bounded
Evaluation MUST NOT delay primary completion. Queue, worker, deadline and budget limits MUST be explicit and enforced.

Shutdown MUST return within its context, and settlement and record export during shutdown MUST run under that context, never a background context. Bounded return does not require a cooperating sink; unacknowledged records are reported unresolved, never delivered, and are not retried after shutdown. Unfinished work settles exactly once per the closure policy.

#### Scenario: Judges exceed capacity
ID: `release.online-bounded`
- **WHEN** judges block while primary completions exceed evaluation capacity
- **THEN** primary completion remains available and excess work is skipped without exceeding worker limits

#### Scenario: Shutdown is bounded by its context
ID: `release.online-shutdown-bounded`
- **WHEN** an `Ingest` call is already blocked when shutdown starts with a deadline shorter than the sink's block
- **THEN** the blocked export observes the shutdown context's cancellation at the deadline
- **AND** shutdown returns at the deadline whether or not the sink cooperates
- **AND** records the sink did not acknowledge are reported unresolved, never as delivered, and no export is retried on a background context after shutdown

#### Scenario: Closure policy disposes unfinished and unacknowledged work
ID: `release.online-shutdown-closure-dispositions`
- **WHEN** shutdown drains a queued job, a job whose judges are unfinished, and a completed judgment whose export the sink never acknowledged, under each closure policy
- **THEN** `CloseUnscored` settles each unfinished job exactly once as unscored with category `timeout` and attempts one export record for it
- **AND** `CloseSkipped` counts each unfinished job exactly once as skipped and exports no record for it
- **AND** the completed judgment is accounted exactly once as evaluated and its unacknowledged export is reported unresolved, not exported again and not counted as delivered

## ADDED Requirements

### Requirement: Judge score parsing ignores list numbering

Judge output parsing MUST read the score the rubric requests on its inclusive 0..1 scale. The score is a standalone decimal in `[0,1]`; enumeration prefixes and list numbering such as `1.` and `2)` are never scores. A stated `0` is a scored result; output with no score token is an unscored `judge_failed` result with a reason, never a zero score. Unscored results MUST NOT pass a required gate or calibration agreement.

#### Scenario: list numbering is not a score
ID: `release.judge-score-ignores-list-numbering`
- **WHEN** the judge output opens with numbered list markers and states its score later
- **THEN** online judging and calibration both return the stated score
- **AND** a reply with several in-scale numbers returns the labelled score, or the last in-scale number when unlabelled
- **AND** bare `0` and `1` are accepted as scores

#### Scenario: zero score is valid
ID: `release.judge-score-zero-is-valid`
- **WHEN** a judge reply states the score `0`
- **THEN** the dimension is a scored zero on the unit scale and is not treated as unscored

#### Scenario: missing score is unscored
ID: `release.judge-score-missing-is-unscored`
- **WHEN** the judge output carries no score token
- **THEN** online judging returns an unscored `judge_failed` result with a reason instead of a zero score
- **AND** the result cannot pass a required gate and fails calibration agreement