## ADDED Requirements

### Requirement: Optional RunProgressRecorder and durable eviction retry discovery

`Runs` MUST stay frozen. `RecordProgress` replaces totals and admissions under the lease. Nil means unknown. A known zero stores an empty list. Without it, record suspension spend where supported.

`Maintain` uses durable retry only with discovery and completion. Otherwise it retries on the same Stack. `RunEvictionCleaner`, if present, erases only pending IDs with no cleanup in flight, refuses reuse until cleanup completes, and retains failures. Otherwise, erase then confirm.

#### Scenario: Eviction cleanup retry survives stack restart
ID: `stores.eviction-retry-survives-restart`
- **WHEN** `Stack.Maintain` evicts the last run of a session, event cleanup fails, and a new `Stack` runs `Maintain`
- **THEN** the new stack discovers the pending run ID and finishes event cleanup. Failed cleanup keeps the ID pending. Successful cleanup clears it, and the next sweep finds no pending work.

Port signatures:

```go
type RunProgress struct {
	Turn          int
	Cost          float64
	Tokens        int64
	AdmittedCalls []string
}

type RunProgressRecorder interface {
	RecordProgress(ctx context.Context, l Lease, progress RunProgress) error
}

type RunEvictionPendingLister interface {
	PendingEvictions(ctx context.Context) ([]string, error)
}

type RunEvictionCleaner interface {
	CleanupEvictions(ctx context.Context, runIDs []string, erase func(context.Context, []string) (int, error)) error
}
```
