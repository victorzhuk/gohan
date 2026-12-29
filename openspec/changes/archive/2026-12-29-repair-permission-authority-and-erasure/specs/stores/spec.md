## ADDED Requirements

### Requirement: Optional generation-fenced erasure and conditional control seams

Store ports keep their frozen method sets. Optional interfaces discovered by type assertion MAY add generation-fenced erasure completion (`CompleteErasureIf`) and conditional session-control updates (`SetControlIf`) without altering `SessionLog` or `Runs`. Without these interfaces, the Stack MUST synchronize legacy operations on that Stack. The legacy path does not fence another Stack or process using the same store. See ADR-0253.

```go
type ConditionalSessionControlWriter interface {
	SetControlIf(ctx context.Context, sessionID string, from, to SessionControl) (bool, error)
}

type ErasureGeneration string

type ErasedSessions struct {
	Deleted  []string
	Held     []string
	BlobRefs []string
}

type GenerationSessionEraser interface {
	EraseSessionsWithGeneration(ctx context.Context, tenant, subject string) (ErasedSessions, ErasureGeneration, error)
}

type GenerationErasureCompleter interface {
	CompleteErasureIf(ctx context.Context, tenant, subject string, generation ErasureGeneration, sessionIDs []string) error
}
```

#### Scenario: Optional seams preserve frozen port method sets
ID: `stores.fenced-control-and-erasure-optional`
- **WHEN** the store contract test inspects the Go method sets
- **THEN** neither frozen port gains a method while optional fenced interfaces match their declared signatures
