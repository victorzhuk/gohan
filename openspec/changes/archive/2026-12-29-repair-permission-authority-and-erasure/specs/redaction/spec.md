## ADDED Requirements

### Requirement: Erasure preflight completeness and generation fencing

`EraseSubject` MUST verify erasure support on every configured store from which it deletes data before deleting any session record. It MUST retain pending retry records until all required deletions succeed. When both generation-aware interfaces are present, completion MUST leave pending records from other generations intact, including records for a recreated session ID. The legacy fallback MUST serialize erasure calls on the same Stack.

```go
var ErrErasureUnsupported = errors.New("gohan: store cannot erase subject data")
```

#### Scenario: Absent store eraser refuses before deleting sessions
ID: `redaction.erasure-preflights-all-stores`
- **WHEN** a configured deletion target lacks erasure support during `EraseSubject`
- **THEN** `EraseSubject` returns an error before removing any session record

#### Scenario: Stale completion leaves recreated session erasure pending
ID: `redaction.erasure-generation-fenced`
- **WHEN** a generation-aware session log erases a session, then erases a recreated session with the same ID before the first erasure completes
- **THEN** completing the first generation does not clear the second generation's pending erasure record

### Requirement: Native history redaction and complete residency validation

Native durable history appends and suspension checkpoints MUST apply the configured redaction policy before persistence. `checkResidency` MUST validate `EventLog`, `OutputStore`, `Notes`, `Feedback`, `Audit`, and conversation-level store overrides.

#### Scenario: Native history and checkpoints apply configured redaction
ID: `redaction.native-history-and-checkpoint`
- **WHEN** a native conversation with redaction configured persists model replies, tool results, or a suspension checkpoint
- **THEN** raw matched PII does not reach `SessionLog` or `Checkpoints`

#### Scenario: Residency checks cover all data-bearing stores
ID: `redaction.residency-checks-all-stores`
- **WHEN** a residency-bound build wires a mismatched or regionless `EventLog`, `OutputStore`, `Notes`, `Feedback`, or `Audit` store (or conversation override)
- **THEN** build or conversation construction fails with a residency error
