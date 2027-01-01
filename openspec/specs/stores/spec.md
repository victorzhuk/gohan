# Store ports

Capability: `stores` · Spec v1.12 (ADR-0236) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `stores` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.

## Contract

### 6.13 Stores

```go
type History struct {
	Owner      SessionOwner
	Messages   []Message
	Version    int64
	ForkedFrom *ForkPoint
}

type ForkPoint struct {
	SessionID string
	UpTo      string
}

type SessionLog interface {
	Load(ctx context.Context, sessionID string) (History, error)
	Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...Message) (int64, error)
	Purge(ctx context.Context, olderThan time.Time) (int, error)
	Delete(ctx context.Context, sessionID string) error
}

func (s Stores) DeleteSession(ctx context.Context, sessionID string) error

type RetentionPolicy struct {
	Conversation time.Duration
	Working      time.Duration
	Audit        time.Duration
}

type RetentionSource interface {
	Retention(ctx context.Context, tenant string) (RetentionPolicy, bool)
}

type MaintainReport struct {
	Purged map[string]int
	Held   int
}

func (s *Stack) Maintain(ctx context.Context) (MaintainReport, error)
func WithRetention(policy RetentionPolicy) Option
func WithRetentionSource(source RetentionSource) Option
func WithRetentionClock(now func() time.Time) Option
func WithRetentionTenants(tenants func(context.Context) ([]string, error)) Option
func WithBackendMaintain(maintain func(context.Context) error) Option

type SessionRetentionLister interface {
	RetentionSessions(ctx context.Context, tenant string) ([]SessionMeta, error)
}

type SessionRetentionReader interface {
	RetentionSession(ctx context.Context, sessionID string) (SessionMeta, error)
}

type SessionRetentionPurger interface {
	PurgeSession(ctx context.Context, tenant, sessionID string) (int, error)
}

type SessionRunLister interface {
	SessionRuns(ctx context.Context, sessionID string) ([]Run, error)
}

type RunEvictor interface {
	EvictRuns(ctx context.Context, runIDs []string, stillEligible func(context.Context, Run) (bool, error)) ([]string, error)
}

type RunEvictionCompleter interface {
	CompleteRunEviction(ctx context.Context, runIDs []string) error
}

type RunEventExpirer interface {
	ExpireRuns(ctx context.Context, runIDs []string, olderThan time.Time) (int, error)
}

type SessionTitleSetter interface {
	SetGeneratedTitle(ctx context.Context, sessionID, title string) (bool, error)
}

func (s Stores) ForkSession(ctx context.Context, from string, upTo string) (string, error)

type SchemaVersion int

type Checkpoint struct {
	RunID string
	// SchemaVersion is store-owned and records the checkpoint schema version.
	SchemaVersion       SchemaVersion
	SessionID           string
	Flow                string
	Backend             string
	BackendVersion      string
	Reason              SuspendReason
	Originator          Principal
	Data                []byte
	Child               ResumeToken
	Workspace           WorkspaceRef
	WorkspaceGeneration int64
	ExpiresAt           time.Time
	// Token is populated by discovery reads only; a stored checkpoint never names its own token.
	Token ResumeToken
}

type OperationExistsError struct {
	RunID string
}

var (
	ErrSessionIndexRequired       = errors.New("gohan: session listing needs a SessionIndex")
	ErrSchemaTooOld               = errors.New("gohan: postgres schema older than this release supports")
	ErrPartitionMissing           = errors.New("gohan: no partition for this row's time")
	ErrRunActive                  = errors.New("gohan: session has an active run lease")
	ErrRunNotActive               = errors.New("gohan: session has no active run")
	ErrRunNotFound                = errors.New("gohan: run not found")
	ErrSessionHeld                = errors.New("gohan: session is under legal hold")
	ErrMailboxFull                = errors.New("gohan: run mailbox is full")
	ErrSignalsPending             = errors.New("gohan: steer signals arrived after the last drain")
	ErrOperationExists            = errors.New("gohan: operation id already recorded")
	ErrCheckpointIncompatible     = errors.New("gohan: checkpoint schema or backend version incompatible")
	ErrVersionConflict            = errors.New("gohan: append with a stale version")
	ErrJournalFingerprintMismatch = errors.New("gohan: journal call key reused with a different fingerprint")
)

type Checkpoints interface {
	Put(ctx context.Context, cp Checkpoint) (ResumeToken, error)
	Consume(ctx context.Context, t ResumeToken, in ResumeInput) (Checkpoint, error)
	PendingInput(ctx context.Context, runID string) (Checkpoint, ResumeInput, error)
}

// SessionRunFinder is the optional per-session active-run lookup on Runs.
type SessionRunFinder interface {
	RunForSession(ctx context.Context, sessionID string) (Run, error)
}

// SessionLeaseProbe is the optional error-returning lease inspection on Runs.
type SessionLeaseProbe interface {
	SessionLease(ctx context.Context, sessionID string) (bool, error)
}

// SessionErasureDependent is the optional cascade entry a subject erasure
// uses on a SessionDependent.
type SessionErasureDependent interface {
	EraseSessionDependents(ctx context.Context, sessionID string) error
}

// Optional surfaces on Checkpoints, discovered by type assertion
// (docs/design/compatibility.md). Checkpoint carries the run it belongs to.
type CheckpointResumer interface {
	Peek(ctx context.Context, t ResumeToken) (Checkpoint, error)
	ConsumeIf(ctx context.Context, t ResumeToken, expected Checkpoint, in ResumeInput) (Checkpoint, error)
	UpdatePending(ctx context.Context, t ResumeToken, expected, next Checkpoint) error
}

type ResumeReadyLister interface {
	ResumeReady(ctx context.Context, limit int) ([]Checkpoint, error)
}

type CallKey struct {
	SessionID string
	CallID    string
}

type EntryState int

const (
	Reserved EntryState = iota
	Completed
)

type Fingerprint string

type Entry struct {
	State       EntryState
	Fingerprint Fingerprint
	Key         string
	Result      ToolResult
	At          time.Time
	Attempts    int
	Endpoint    string
	Finish      FinishReason
}

type Journal interface {
	Reserve(ctx context.Context, k CallKey, tool string, fp Fingerprint, args json.RawMessage) (Entry, bool, error)
	Complete(ctx context.Context, k CallKey, res ToolResult) error
	ByFingerprint(ctx context.Context, sessionID string, fp Fingerprint) ([]Entry, error)
	Unknown(ctx context.Context, sessionID string) ([]Entry, error)
}

type RunState int

const (
	Running RunState = iota
	Suspended
	Resuming
	Finished
	Failed
)

type Run struct {
	SessionID      string
	RunID          string
	RootRunID      string
	ParentRunID    string
	Depth          int
	Flow           string
	Backend        string
	OperationID    string
	Mode           RunMode
	State          RunState
	Uncertain      []CallKey
	Turn           int
	Seq            int64
	Pending        []ToolUse
	Cost           float64
	Tokens         int64
	AdmittedCalls  []string
	ResultRef      string
	StartedAt      time.Time
	Heartbeat      time.Time
	NoticeEndpoint string
}

const (
	LeaseTTL       = 30 * time.Second
	HeartbeatEvery = 10 * time.Second
	ReaperEvery    = 60 * time.Second
)

type Lease struct {
	RunID      string
	Generation uint64
	Expires    time.Time
}

type Runs interface {
	Start(ctx context.Context, r Run, ttl time.Duration) (Lease, error)
	Heartbeat(ctx context.Context, l Lease) (Lease, error)
	Suspend(ctx context.Context, l Lease, t ResumeToken) error
	Resuming(ctx context.Context, runID string, ttl time.Duration) (Lease, error)
	Finish(ctx context.Context, l Lease, state RunState, uncertain []CallKey, resultRef string) error
	ByOperation(ctx context.Context, tenant, operationID string) (Run, error)
	Stale(ctx context.Context, staleAfter time.Duration, limit int) ([]Run, error)
	Reclaim(ctx context.Context, r Run, ttl time.Duration) (Lease, error)
	Signal(ctx context.Context, runID string, s Signal) error
	Drain(ctx context.Context, l Lease) ([]Signal, error)
	Notices(ctx context.Context, limit int) ([]RunNotice, error)
	AckNotice(ctx context.Context, id string) error
}

type SignalKind int

const (
	SignalCancel SignalKind = iota
	SignalSteer
)

type Signal struct {
	Kind    SignalKind
	Message Message
	At      time.Time
}

const MaxPendingSignals = 10

type SessionKind int

const (
	SessionPrimary SessionKind = iota
	SessionFork
	SessionChild
	SessionShadow
)

type SessionMeta struct {
	ID           string
	Owner        SessionOwner
	Title        string
	TitleLocked  bool
	Archived     bool
	Pinned       bool
	Flow         string
	Kind         SessionKind
	ForkedFrom   *ForkPoint
	Messages     int
	CreatedAt    time.Time
	LastActivity time.Time
	Handoff      HandoffContext
	Control      SessionControl
	Hold         string
}

type SessionControl int

const (
	ControlAgent SessionControl = iota
	ControlHandoffRequested
	ControlHuman
)

type SessionQuery struct {
	Archived *bool
	Control  *SessionControl
	Kinds    []SessionKind
	After    string
	Limit    int
}

type SessionPatch struct {
	Title    *string
	Archived *bool
	Pinned   *bool
	Hold     *string
	Handoff  *HandoffContext
}

type SessionIndex interface {
	Sessions(ctx context.Context, owner SessionOwner, q SessionQuery) ([]SessionMeta, string, error)
	UpdateSession(ctx context.Context, sessionID string, p SessionPatch) error
}

func (s *Stack) Sessions(ctx context.Context, q SessionQuery) ([]SessionMeta, string, error)
func (s *Stack) UpdateSession(ctx context.Context, sessionID string, p SessionPatch) error

// SessionWorkspaceMeta is the optional durable per-session workspace surface on
// SessionLog (docs/design/compatibility.md; the core memory store and
// adapter/postgres implement it). Generation is the sole compare-and-set token;
// zero denotes absent metadata.
type WorkspaceMeta struct {
	Ref        WorkspaceRef
	Generation int64
	Owner      WorkspaceOwner
}

type SessionWorkspaceMeta interface {
	WorkspaceMeta(ctx context.Context, sessionID string) (WorkspaceMeta, bool, error)
	SetWorkspaceMeta(ctx context.Context, sessionID string, expectedGeneration int64, m WorkspaceMeta) (int64, error)
	ImportWorkspaceMeta(ctx context.Context, sessionID string, owner WorkspaceOwner, legacy WorkspaceSnapshot) (WorkspaceSnapshot, error)
}

// SessionWorkspaceOwnerGuard validates a workspace-metadata write owner while
// its own lock is held. The callback MUST NOT re-enter either store.
type SessionWorkspaceOwnerGuard interface {
	WithWorkspaceOwner(ctx context.Context, sessionID string, owner WorkspaceOwner, write func() error) error
}

func ImportWorkspaceMeta(ctx context.Context, sessionID string, owner WorkspaceOwner, legacy WorkspaceSnapshot) (WorkspaceSnapshot, error)

type FeedbackStore interface {
	PutFeedback(ctx context.Context, f Feedback) (int64, error)
	Feedback(ctx context.Context, sessionID string) ([]Feedback, error)
}

type PreemptedLister interface {
	Preempted(ctx context.Context, limit int) ([]Run, error)
}

type AuditKind string

const (
	AuditRunStarted   AuditKind = "run.started"
	AuditRunFinished  AuditKind = "run.finished"
	AuditModelCall    AuditKind = "model.call"
	AuditToolDecision AuditKind = "tool.decision"
	AuditToolOutcome  AuditKind = "tool.outcome"
	AuditGuard        AuditKind = "guard"
	AuditSuspended    AuditKind = "suspended"
	AuditResumed      AuditKind = "resumed"
	AuditLimit        AuditKind = "limit"
	AuditEgressDenied AuditKind = "egress_denied"
	AuditCompacted    AuditKind = "compaction"
)

type AuditRecord struct {
	Kind         AuditKind
	At           time.Time
	SessionID    string
	RunID        string
	RootRunID    string
	Flow         string
	Subject      string
	Tenant       string
	Tool         string
	Effect       Effect
	ArgsChecksum string
	Decision     string
	Host         string
	Reason       string
	Confidence   float64
	Approver     string
	Verdict      string
	Outcome      Outcome
	ResultSHA    string
	ResultBytes  int
	Compaction   *CompactionAudit
	Stage        GuardStage
	Model        string
	ModelVersion string
	ManifestHash string
	PrevHash     string
	Hash         string
}

// Optional compaction surfaces on SessionLog, AuditLog and EventLog,
// discovered by type assertion (docs/design/compatibility.md). They are the
// only seams a compaction writes through, so each write is atomic and keyed on
// the publication identity (ADR-0163).
type SessionCompactionAppender interface {
	AppendCompaction(ctx context.Context, sessionID string, expectedVersion int64, message Message) (int64, error)
}

type CompactionAuditAppender interface {
	AppendCompactionAudit(ctx context.Context, record AuditRecord) (bool, error)
}

type CompactionEventAppender interface {
	AppendCompactionEvent(ctx context.Context, publicationID string, runID string, event Event) (bool, error)
}

type CompactionFallback interface {
	Projection
	ValidateCompactionFallback(p ModelProfile) error
}

type SummarySource func(context.Context, History, ModelProfile) ([]Block, error)

// CompactionPublication is the durable payload a producer stores under
// Message.Meta[MetadataPayloadKey]. RunID names the original publisher; a
// reconciling run never rewrites it. ToVersion is FromVersion + 1.
type CompactionPublication struct {
	PublicationID string
	SessionID     string
	RunID         string
	RootRunID     string
	Flow          string
	Tenant        string
	Subject       string
	FromVersion   int64
	ToVersion     int64
	TokensBefore  int
	TokensAfter   int
	Policy        string
	SummarySHA    string
}

// CompactionAudit is the producer-owned payload of an AuditCompacted record.
// At, PrevHash and Hash stay sink-owned.
type CompactionAudit struct {
	PublicationID string
	FromVersion   int64
	ToVersion     int64
	TokensBefore  int
	TokensAfter   int
	Policy        string
	SummarySHA    string
}

const MetadataPayloadKey = "gohan.compaction.publication"

func CompactionPublicationID(sessionID string, runID string, fromVersion int64) string
func CompactionSummarySHA(summary []Block) (string, error)
func CompactionAuditHashBytes(p *CompactionAudit) []byte
func CloneCompactionAudit(p *CompactionAudit) *CompactionAudit

type AuditLog interface {
	Append(ctx context.Context, r AuditRecord) error
	Read(ctx context.Context, sessionID string) iter.Seq2[AuditRecord, error]
	Purge(ctx context.Context, tenant string, olderThan time.Time) (int, error)
}
```

Contracts:

- `Append` with a stale version returns `ErrVersionConflict`; the harness reloads and retries once for pure appends, otherwise surfaces the error.
- `Consume` is atomic; the second caller gets `ErrTokenConsumed`; expired checkpoints return `ErrTokenExpired`.
- **Conditional resume.** An external `Resume` inspects a token before consuming it: `Peek` returns an owned snapshot and changes no token state; `ConsumeIf` and `UpdatePending` compare that snapshot against the stored record atomically across every field including `Data` bytes and originator scopes, return `ErrVersionConflict` when the record moved, and never overwrite collected approvals. `ConsumeIf` records the input and consumes the token in one transaction; `UpdatePending` may change only `Data`. Every read path returns copies — `Put`'s result, `Peek`, `Consume`, `ConsumeIf`, `PendingInput`, `ResumeReady` — so no caller can mutate store-owned bytes. An external `Resume` requires `CheckpointResumer`; it does not require `ResumeReadyLister`. A store without the required interface is refused with `ErrCheckpointIncompatible` rather than falling back to unconditional `Consume`. Recovery retains the listing path below.
- **Recovery discovery.** `ResumeReady` lists consumed checkpoints whose runs are still `Suspended`. `Recover` invokes it after the stale pass when `ResumeReadyLister` is present, before checking `CheckpointRuns` per candidate. Discovery errors propagate from `Recover`. Unbound memory checkpoint discovery returns an error matching `types.ErrCheckpointIncompatible`. After successful discovery, recovery skips consumed candidates without `CheckpointRuns`; otherwise it takes a `ResumingCheckpoint` lease fenced to the already-consumed token without consuming it again. Exactly one driver wins, and a `Finished` run is never re-executed. For a current `Preempted` checkpoint, recovery uses `ConsumeIf` before taking the token-fenced lease; it skips that path without `CheckpointRuns`. The stale pass does not require `CheckpointRuns`, though later discovery can still fail.
- **Lease generation.** `Lease.Generation` is a nonzero ownership token minted by `Start`, `Resuming` and `Reclaim`; `Heartbeat` changes only `Expires`. `Heartbeat`, `Finish`, `Suspend` and `Drain` require the run id *and* the current generation of an active, unexpired record; a stale generation fails with `ErrRunNotActive` and mutates nothing, so a driver that was reclaimed cannot heartbeat, finish, suspend or drain the new driver's run. `Expires` stays informational and is never an ownership token. Implementations allocate generations that do not repeat for the same run and refuse rather than wrap when the counter is exhausted.
- `Reserve` returns `created=true` for a new reservation. Existing `Completed` → decorator returns the recorded result without executing (`ToolFinished.Replayed=true`). Existing `Reserved` → outcome unknown; the tool re-executes with the same pinned key. A key presented with a fingerprint that differs from the stored entry's is refused with `ErrJournalFingerprintMismatch`, so a reused call id cannot inherit another call's outcome. `Complete` refuses a key with no live reservation — expired or never reserved — with `ErrJournalCompleteMissed`, so a write that outlived its journal entry fails the call instead of a clean run being reported over an unrecorded result (ADR-0149). `Reserve` also records the call's tool name and its canonical argument bytes in the entry, and the journal lists a session's entries whose outcome is still `Unknown` together with both, so a reconciliation resolves the tool and reads the arguments the effect was attempted with rather than reconstructing them from a history that projection and compaction are allowed to change (`tools` Verification).
- `Fingerprint = hash(tool name, canonical JSON of args)`. Before creating a new entry the decorator calls `ByFingerprint`; if an entry whose `Result.Outcome` is `Unknown` (state `Reserved`) exists in the same session, the new entry **inherits its `Key`** (key pinning per intent). If a `Completed`/`Succeeded` entry exists for a `SideEffect` fingerprint, the call proceeds with a fresh key but `gohan.tool.repeat_intent` increments and the loop detector counts it.
- `AuditLog.Append` is called only from chain steps and the harness (gate, scope check, journal, model step, guards, suspend/resume, limits, run start/finish). Tools, models, context providers and user code have no handle to it. Records carry checksums and sizes of args and results, never content. `PrevHash`/`Hash` form an optional per-session hash chain (postgres implementation on by default). Retention is per tenant; default 6 months; `Purge` is the only delete.
- `Journal` results are needed for replay during a run's lifetime only: after `Runs.Finish` they expire (default 24 h); the audit record keeps `ResultSHA` and `ResultBytes`, where `ResultSHA` is the SHA-256 of the canonical encoding of the result's message and `ResultBytes` is that encoding's size, so an auditor can recompute the checksum from the stored output.
- `stack.Reconstruct(ctx, sessionID)` joins `AuditLog` and `SessionLog` into an ordered decision trail: who ran what, for whom, which tools were allowed/denied/asked, who approved, what version of model/prompts/toolset was in force.
- `Runs.Start` with a non-empty `OperationID` is unique per tenant; a duplicate returns `ErrOperationExists{RunID}` and the caller reads the stored result via `ByOperation` + `ResultRef` (an `OutputStore` ref; it is retained by the Conversation tier of the owning session). A deliberate re-execution needs a new operation ID.
- `Suspend` releases the lease and records the token. The checkpoint's retention is its `ExpiresAt`. `ConsumeIf(t, expected, in)` stores the resume input atomically with conditional consumption, and `CheckpointRuns.ResumingCheckpoint` takes the lease fenced to that token. Recovery can acquire a token-fenced lease for a consumed checkpoint while its run remains `Suspended`. A crash after lease acquisition leaves a `Resuming` run whose input `Recover` reads back with `PendingInput` and re-drives. The frozen `Consume` and `Resuming(runID)` methods remain available. Only `Running` and `Resuming` runs are reclaimed by the stale pass.
- `Runs.Start` fails with `ErrRunActive` if the session has an unexpired lease. Leases are refreshed by the harness at least every `HeartbeatEvery`, through the run's heartbeat goroutine and, where the store supports it, the per-turn writes (`recovery`). `Stale` lists runs whose heartbeat is older than `staleAfter` by the store's clock and state `Running` or `Resuming`, so a run left `Resuming` by a crash is reclaimed like a stale `Running` one. `PreemptedLister` is an optional interface on `Runs` (`docs/design/compatibility.md`): when the store implements it, `Recover` discovers preempted runs before stale runs; when it does not, recovery skips preempted discovery. `Preempted` lists `Suspended` runs whose checkpoint reason is `Preempted`, oldest first. The core memory store and `adapter/postgres` implement it. `Reclaim` atomically takes over a stale run (exactly one reaper wins).
- **Forking.** `Stores.ForkSession(from, upTo)` creates a new session whose history is the parent's prefix through message `upTo` (message IDs, origins and compaction blocks preserved), with the same `SessionOwner`, `History.ForkedFrom` set, an audit record `session_fork` and `gohan.session.forked{tenant}`. It fails with `ErrRunActive` while the parent has a live lease; a suspended parent forks (its token stays with the parent). Inheritance: owner yes; session grants no (the child starts with none); notes and shared state copied as of fork time (shared state at version 1 with a full-snapshot `StateChanged`); journal, checkpoints and runs no; subject memory is owner-scoped and unchanged; taint is computed over the child's own history. A store may implement copy-on-write with a parent pointer, but a fork is not a dependent record: `DeleteSession(parent)` leaves it readable, and `EraseSubject` covers parent and forks alike. `stack.Reconstruct(child)` prepends the parent's trail through `UpTo` with a fork marker. Assembly is prefix-stable, so a fork's first model call reuses the parent's provider cache.
- **Session run discovery.** `SessionRunFinder` is an optional interface on `Runs` (`docs/design/compatibility.md`). It returns the session's active run (state `Running` or `Resuming` with a live lease) or `ErrRunNotFound`. It excludes suspended, terminal, lease-expired and null-lease runs using the store's clock. Without the finder, `ActiveRun` can still resolve locally tracked runs through its local fallback, but cannot discover runs started elsewhere.
- **Lease inspection.** `SessionLeaseProbe` is an optional interface on `Runs` (`docs/design/compatibility.md`): `SessionLease(ctx, sessionID) (bool, error)` reports whether the session holds a live lease and whether the store could decide. `(false, nil)` means an absent lease; a non-nil error means inspection failed. Where lease inspection controls progress — `Cancel`, `TakeOver`, session delete, fork, erasure and the workspace-cleanup claim — a probe error propagates and the operation refuses; core does not fall back to the bool-only `SessionLeaseActive` path. A store without the probe keeps the bool-only path for existing implementers.
- **Session index.** `SessionIndex` is an optional interface on `SessionLog` (`docs/design/compatibility.md`; the core memory store and `adapter/postgres` implement it). `Append` maintains `Messages` and `LastActivity` (store clock); `ForkSession`, `subflows` and `release` set `Kind`; `Sessions` lists by `LastActivity` descending with cursor pagination (`Limit` default 25, max 200) and, with an empty `Kinds`, returns only `SessionPrimary` and `SessionFork`; `Archived == nil` means not archived. `Stack.Sessions` scopes the query to `PrincipalFrom(ctx)`'s owner (or a tenant with `session:read`); `Stack.UpdateSession` is owner-checked like `Send`, and a title set by a user sets `TitleLocked`. Without the index, `Stack.Sessions` returns `ErrSessionIndexRequired`. Retention: `Purge` skips `Pinned` sessions and applies `ArchivedRetention` (default 180 days) to archived ones; `DeleteSession` and `EraseSubject` remove index rows; `Reconstruct` reads archived sessions.
- **Two clocks.** Store time is authoritative for every instant that is persisted and later compared: lease `Expires`, staleness, `Checkpoint.ExpiresAt` (enforced at `Consume`), journal expiry, operation retention, catalog `ttlMs`. Stores compute and compare these from their own clock (`now()` in Postgres, server `TIME` in Redis, the process clock in `core/memory`); callers pass durations (`Start(ttl)`, `Reclaim(ttl)`, `Stale(staleAfter)`), never instants, so a pod with a skewed clock cannot shorten or extend anyone's lease. `Lease.Expires` is store time and informational: the harness heartbeats on `ttl/3` and never compares it. Retention sweeps (`Purge`, `Expire(olderThan)`) keep instants because they are coarse and operator-driven. Harness time is monotonic-only, for budgets and timeouts (`RunLimits.MaxWallClock`, `ToolSpec.Timeout`, `ModelProfile.Timeout`, `HeartbeatEvery`, `ReaperEvery`) via `time.Since` and `context.WithTimeout`; no rule compares a harness instant to a stored one. `EventMeta.Time` and audit timestamps are harness wall time, informational; `Seq` orders. `WakeAt` is UTC read by the scheduler; `Sunset` is UTC read at `Build`. `memory.New(memory.WithNow(func() time.Time))` lets tests move the memory stores' clock; there is no clock port in core.
- Every stored shape (`Message`, `State`, `Checkpoint`, `AuditRecord`, `Event`, journal `Entry`, `Run`, `RedactionMap`) is persisted in a record envelope that names the shape and carries the `SchemaVersion` the record was written at, with the payload beside it. Domain types carry no schema metadata, because a record is versioned where it is stored. `Checkpoint` is the single recorded exception: `PlanResume` refuses a newer-schema checkpoint using its domain value, because the envelope version does not reach that path. Core keeps a registry of pure upcasters N→N+1 (no clocks, lookups or randomness) applied on read: a reader decodes through the envelope, upcasts a copy of the payload to the current version, and emits `gohan.schema.upcast{from,to}` once per successful chain, so a reader that drops the record or fails the chain emits nothing. Stores never rewrite records in place; additive changes need no upcaster. `storetest.Schemas` replays recorded fixtures from every released schema version through the current readers.
- `Checkpoint.Originator` is a `Principal` and therefore carries no token by type: the originator's token stays in `ctx` (`Credential`) and is re-issued on resume by `CredentialSource` (`identity`).
- **Redaction map store.** `Stores.RedactionMaps` holds a session's `RedactionMap` separately from the run it belongs to: `Put(ctx, tenant, session, map)` and `Get(ctx, tenant, session)`, tenant-keyed, with retention independent of checkpoints and journal entries. A checkpoint never carries the map, a resumed run reads it back by tenant and session before it releases output, and erasure deletes it with the subject's other records.
- **Region.** A store that serves a residency-bound tenant states where it lives through an optional `RegionProvider` interface (`Region() string`). `Build` refuses when the tenant's `Residency` is set and a configured store does not implement the interface, states an empty region, or states a region other than the tenant's, naming the tenant, the store and the regions. A store that cannot state its region never serves such a tenant.
- Keys are tenant-scoped by implementations (tenant from `RunInfo`).
- `adapter/postgres` adds `func (j *Journal) CompleteTx(ctx context.Context, tx pgx.Tx, k gohan.CallKey, res gohan.ToolResult) error`.
- **Postgres schema.** Every table lives in schema `gohan` (or the name given by `postgres.WithSchema`, so two stacks may share one database) as `<store>_<record>`; users never alter these tables and extend by their own tables keyed on gohan ids; `sqlc` queries are the only SQL in the adapter. Migrations are embedded goose SQL files applied by `postgres.Migrate(ctx, pool, MigrateOptions{Schema, TargetVersion})` under an advisory lock (concurrent pods serialise) and by the `gohan-postgres migrate` command (JSON output when stdout is not a TTY). The intended place is the deploy pipeline or a pre-install hook with a DDL role; `postgres.WithAutoMigrate()` is for development and `Build` refuses it when `CostTags.Environment` is `production`. DDL versions are separate from record `SchemaVersion`s. **Skew rule:** each release runs against the previous release's schema and the next one — added columns are nullable or defaulted and not read until the following release, drops happen two releases after the last reader; `postgres.New` reads `gohan.schema_version` and fails with `ErrSchemaTooOld` below its `MinSchema`, and `Build` warns `gohan.postgres.schema_ahead` when the schema is newer than the code. Time-partitioned tables (`journal`, `events`, `audit`, `outputs`, `session_log`) have partitions created 14 days ahead by `Migrate` and thereafter by `postgres.Maintain(ctx)` on the reaper cadence; a write into a missing partition fails with `ErrPartitionMissing`, never a default partition. `storetest.Migrations` runs every store suite on a fresh install at head and on an install migrated step by step from the first version, and requires both schemas to be identical.

### Session workspace metadata

`SessionWorkspaceMeta` is such a surface on `SessionLog`: `WorkspaceMeta` reads the durable per-session workspace pointer and reports absence, `SetWorkspaceMeta` compares the expected generation and validates the current lease owner in one atomic write and returns `types.ErrVersionConflict` on a stale token or `types.ErrRunNotActive` on a stale owner, and `ImportWorkspaceMeta` writes one legacy generation-zero ref into absent metadata. A `SessionLog` that does not implement the surface keeps every other operation unchanged, and core MUST refuse a `PerSession` build that wires no durable workspace-metadata surface.

### Notice claims and retention

`Notices` claims up to `limit` pending notices for the calling dispatcher for `LeaseTTL` (another pod's `Notices` skips them until the claim expires), `AckNotice` removes one; an unacknowledged claim returns to pending. Notices belong to the session's Conversation tier and are purged and deleted with it. Postgres: `run_notices`; memory: an in-process queue.

### Finish with pending signals and signal storage

`Finish` is atomic with the mailbox: it fails with `ErrSignalsPending` when `SignalSteer` entries remain, and the runtime drains them and runs one more turn, which counts against `MaxTurns`; when that limit is already reached the run ends with `Done(StopLimit)` instead; pending `SignalCancel` never blocks `Finish`. Signals are not journal entries; a steer becomes part of history only when the runtime appends it (`runtime`). The memory store and Postgres (`run_signals`, purged with the run's session under the Conversation tier) implement the mailbox; `Signal` from any pod reaches the holder on its next `Drain`.

### Retention tiers

Three tiers, each with its own clock by the store's time: **Conversation** covers everything keyed by a session — `SessionLog`, `EventLog`, `OutputStore` and its blobs, `Checkpoints`, `Journal`, the run mailbox, `FeedbackStore` and `RedactionMap` — measured from `SessionMeta.LastActivity`; a session with a `Running` run never ages, and a `Suspended` one until its checkpoint's `ExpiresAt` passes; a session whose suspended checkpoint has expired ages normally, `Recover` no longer resumes that run and `Consume` returns `ErrTokenExpired`. `Pinned` sessions never age, and an archived session ages by `ArchivedRetention` (default 180 days, `SessionIndex`) instead of the Conversation tier. **Working** covers notes and subject memory, measured from the entry's last write. **Audit** covers `AuditLog` and is never shorter than `Conversation`; `Build` fails on such a policy. `Stack.Maintain` runs every store's purge tenant by tenant under the tenant's policy, skips `Pinned`, `Archived` (their own threshold, `stores.purge-respects-pinned-and-archived`) and held sessions, calls `postgres.Maintain`, and appends one `purge` audit record per tenant with per-store counts; `gohan-maintain` (JSON when stdout is not a TTY) is the cron entry point. `Conversation: 0` is zero retention: the session's Conversation-tier records are deleted at `Finish` and only audit checksums remain; `agent.Ephemeral()` sets it for a flow.

### Legal hold

**Legal hold.** `SessionMeta.Hold` is a hold id (empty = none) set through `UpdateSession` by a principal of the owner's tenant with `session:hold`; each change is audited (`hold_set`, `hold_cleared`). While set, `Maintain` skips the session and counts it in `Held`, `DeleteSession` returns `ErrSessionHeld`, zero retention does not apply, and `EraseSubject` erases everything else and lists the session in `EraseReport.Held`. Holds live in session metadata; a host that needs a hold registry drives `UpdateSession` from it.

### Checkpoint backend version compatibility and quota pools

A resume under a different backend version MUST NOT assume compatibility: an agent runtime whose driver state decodes MUST proceed through `Replay`, and a graph checkpoint that cannot be decoded under the current backend MUST be refused with `ErrCheckpointIncompatible` and MUST leave the token unconsumed. A `QuotaPool` on a model profile MUST be enforced across every process sharing that pool, `Batch` admission MUST yield to `Interactive` admission while pool queue-wait is above the threshold, and pool spend MUST be bounded per window so a limit is a `Permanent` `*LimitExceededError` naming the limit.

### Postgres adapter seams and workspace transaction

No port gains a method in core; the adapter-specific seams are methods on the concrete adapter types (ADR-0117). `SessionWorkspaceMeta` MUST run one transaction that takes the session serialization lock, locks `session_record` and then the owning `run_record` last, applies the `stores` refusal precedence, writes `expectedGeneration+1` and commits without releasing the owner row lock; any operation that needs both rows uses the session-before-run order, and a run-only mutation keeps run-only locking.

### Postgres record envelopes

Every stored shape MUST be persisted in the `stores` record envelope and decoded through the schema registry on read.

### Postgres migration reversal

On an empty scratch schema installed at head, the embedded migration down sections MUST support a down-up-down schema-shape check. The check MUST execute down sections newest first and clear migration bookkeeping before each reapplication. Reapplication through `postgres.Migrate` MUST apply every embedded version and reproduce the fresh head install's normalized column and constraint definitions.

### Postgres final migration state

After the final down sweep, the only ordinary table MUST be `schema_migrations`. This check does not guarantee recovery of deleted data or require a public down-migration API.

## Requirements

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

### Requirement: Journal completion settlement

`Journal.Complete` MUST refuse a second completion for an already-settled entry with `ErrJournalCompleteMissed`. A provisional `Unknown` completion MUST remain visible to `Unknown` until a later completion settles the entry.

#### Scenario: completion refuses a settled entry
ID: `stores.complete-refuses-settled-entry`
- **WHEN** an entry is completed and then completed again with a different result
- **THEN** the second call fails with `ErrJournalCompleteMissed` and the stored result is the first completion

#### Scenario: unknown outcome settles
ID: `stores.unknown-outcome-settles`
- **WHEN** a call is completed `Unknown` and later completed `Succeeded`
- **THEN** the entry settles to `Succeeded`, `Unknown` returns nothing for it and a further completion is refused

### Requirement: Postgres generated title authorization

`adapter/postgres.SetGeneratedTitle` MUST decode its JSON payload and enforce owner and write-scope authorization before writing a locked generated title; a user rename MUST lock the title against later generated writes.

#### Scenario: generated title cast and authorization
ID: `stores.pg-generated-title-cast-and-auth`
- **WHEN** a principal without a write scope or from another tenant calls `SetGeneratedTitle`
- **THEN** the call is refused and the title is unchanged; an authorized write sets the title once and a later generated write does not overwrite it

#### Scenario: user rename beats generated title
ID: `stores.pg-generated-title-rename-wins`
- **WHEN** a user renames a session title and a generated title write follows
- **THEN** the user title remains

### Requirement: Output claim lifecycle

Output implementations MUST content-address equal bytes to one ref and keep it until its last session claim drops. Subject erasure MUST keep held session claims and refs claimed by other subjects, deleting a ref only when no claim remains.

#### Scenario: last claim session delete drops the ref
ID: `outputs.last-claim-session-delete`
- **WHEN** two sessions write equal bytes and each session's dependents are deleted in turn
- **THEN** the first drop keeps `Get(ref)` readable and the last drop returns `stores.ErrOutputNotFound`

#### Scenario: held session claim survives subject erasure
ID: `outputs.last-claim-subject-erasure-held`
- **WHEN** a held and an unheld session claim one ref and subject erasure runs
- **THEN** no ref is removed while the hold remains; after release erasure removes the ref

#### Scenario: shared ref survives another subject's erasure
ID: `outputs.shared-ref-survives-other-subject-erase`
- **WHEN** two subjects claim one ref and one subject is erased
- **THEN** the ref remains readable; erasing the second subject deletes it

#### Scenario: last claim session delete drops the ref (repeat)
ID: `outputs.last-claim-session-delete#01`
- **WHEN** the shared output lifecycle suite runs a second time in the same test function
- **THEN** equal bytes share one ref, the first claim drop keeps it and the last drop returns `stores.ErrOutputNotFound`

#### Scenario: held session claim survives subject erasure (repeat)
ID: `outputs.last-claim-subject-erasure-held#01`
- **WHEN** the shared output lifecycle suite runs its held-session case a second time
- **THEN** no ref is removed while the held claim remains and erasure removes it after release

#### Scenario: shared ref survives another subject's erasure (repeat)
ID: `outputs.shared-ref-survives-other-subject-erase#01`
- **WHEN** the shared output lifecycle suite runs its cross-subject case a second time
- **THEN** the shared ref survives the first erasure and disappears after the second

### Requirement: Store contracts

`storetest.SessionLog`, `storetest.Checkpoints`, `storetest.Journal`, `storetest.Runs` and `storetest.AuditLog` SHALL pass for the core memory implementations and `adapter/postgres` (testcontainers).

#### Scenario: append conflict
ID: `stores.append-conflict`
- WHEN two writers append with the same `expectedVersion`
- THEN exactly one succeeds; the other gets `ErrVersionConflict`

#### Scenario: concurrent consume
ID: `stores.concurrent-consume`
- WHEN 10 goroutines `Consume` the same token
- THEN exactly one succeeds; 9 get `ErrTokenConsumed`

#### Scenario: concurrent reserve
ID: `stores.concurrent-reserve`
- WHEN 10 goroutines `Reserve` the same `CallKey`
- THEN exactly one gets `created=true`

#### Scenario: no secrets stored
ID: `stores.no-secrets-stored`
- WHEN a checkpoint is stored while the caller's `Credential` holds a token
- THEN the stored `Originator` holds only `Subject`, `Tenant` and `Scopes`, and no token is persisted

#### Scenario: lease exclusivity
ID: `stores.lease-exclusivity`
- WHEN two pods call `Runs.Start` for the same session
- THEN exactly one gets a lease; the other gets `ErrRunActive`

#### Scenario: reclaim race
ID: `stores.reclaim-race`
- WHEN 10 reapers call `Reclaim` on the same stale run
- THEN exactly one succeeds

### Requirement: Journal entry metadata and legacy replay

The journal `Entry` MUST carry `Attempts int`, `Endpoint string` and `Finish FinishReason` in addition to its tool fields: a model step records the attempts that started, the winner's endpoint and the finish reason, and all three are zero-valued for a tool entry. An empty `Finish` on a completed model entry is a legacy record: replay MUST apply no truncation or repair decision for it.

#### Scenario: replay returns recorded result
ID: `stores.replay-returns-recorded-result`
- WHEN a completed call is re-invoked during resume
- THEN the recorded result is returned, `ToolFinished.Replayed=true`, and the tool function is not called

### Requirement: Two clocks

Stores MUST compute and compare persisted instants using their own clocks.

#### Scenario: staleness by store clock
ID: `stores.stale-by-store-clock`
- WHEN a run's last heartbeat is 20 s old by the store's clock and a reaper calls `Stale(ctx, 30*time.Second, 10)`
- THEN the run is not listed, whatever the reaper's own wall clock says

#### Scenario: skewed caller cannot reclaim
ID: `stores.skewed-caller-cannot-reclaim`
- WHEN a pod whose wall clock is 5 min ahead runs `Recover` while another pod holds a live lease
- THEN `Stale` returns nothing and `Reclaim` is never called

#### Scenario: checkpoint expiry by store clock
ID: `stores.checkpoint-expiry-store-clock`
- WHEN a checkpoint's `ExpiresAt` has passed by the store's clock
- THEN `Consume` returns `ErrTokenExpired` even if the caller's clock is behind

#### Scenario: memory store clock jump
ID: `stores.memstore-clock-jump`
- WHEN `memory.New(memory.WithNow(clock))` is used and `clock` is advanced past `LeaseTTL` without a heartbeat
- THEN `Stale(ctx, LeaseTTL, 10)` lists the run

### Requirement: Exactly-once tool effects

`adapter/postgres` MUST expose `CompleteTx(ctx context.Context, tx pgx.Tx, k gohan.CallKey, res gohan.ToolResult) error` on its concrete `Journal` so a caller-owned `pgx.Tx` carries a tool's own write and the journal completion to one commit; a rollback MUST leave neither. `Complete` and `CompleteTx` MUST share one guarded statement path, so a key with no live reservation is refused with `ErrJournalCompleteMissed` on either, and `CompleteTx` MUST NOT commit — the caller owns the transaction.

#### Scenario: crash window
ID: `stores.crash-window`
- WHEN the process dies after tool execution and before `Complete`
- THEN on retry the tool is called again with the same `IdempotencyKey(ctx)` and `gohan.journal.unknown_outcome` increments

#### Scenario: same-transaction journal
ID: `stores.same-transaction-journal`
- WHEN a postgres-backed tool inserts a booking and calls `CompleteTx` in the same `pgx.Tx`, and the tx rolls back
- THEN neither the booking nor the journal entry exists

### Requirement: Intent-level idempotency and uncertainty

The decorator MUST reuse the pinned key when an entry with the same fingerprint has an `Unknown` outcome in the same session.

#### Scenario: late commit
ID: `stores.late-commit`
- WHEN `create_booking` (SideEffect) times out, then the model re-calls it with identical args and a new call ID
- THEN the first result delivered to the model has `Outcome: Unknown` (not a retryable error), the second call reuses the first entry's pinned key, and `gohan.journal.key_pinned` increments

#### Scenario: read-back offered
ID: `stores.read-back-offered`
- WHEN a tool with `ReadBack: "get_booking"` returns `Unknown`
- THEN the model-visible result names `get_booking` as the verification tool

#### Scenario: uncertainty surfaced
ID: `stores.uncertainty-surfaced`
- WHEN a run ends with one journal entry still `Unknown`
- THEN `Flow.Invoke` returns `*UncertainOutcomeError` carrying `Out` and the `CallKey`; `Conversation` emits `Done{Uncertain: [key]}`

#### Scenario: fingerprint after compaction
ID: `stores.fingerprint-after-compaction`
- WHEN history is truncated so the model no longer sees a previous failed call, and it re-calls the same tool with the same args
- THEN the loop detector counts it via the journal fingerprint, independent of context contents

#### Scenario: reserve refuses a reused key with different arguments
ID: `stores.reserve-fingerprint-mismatch`
- WHEN a call key is reserved again with a fingerprint that differs from the stored entry's
- THEN the reservation is refused with `ErrJournalFingerprintMismatch` and the stored entry is unchanged

#### Scenario: complete refuses a key with no live reservation
ID: `stores.complete-without-reservation`
- WHEN a completion arrives for a key that is expired or was never reserved
- THEN it is refused with `ErrJournalCompleteMissed`, so the caller cannot report a clean run over an unrecorded result

### Requirement: Optional interfaces

An optional surface MUST be discovered by type assertion, and the spec that introduces it MUST state core's behaviour when the assertion fails.

#### Scenario: session index optional
ID: `stores.session-index-optional`
- WHEN a `SessionLog` implementation does not implement `SessionIndex`
- THEN `Stack.Sessions` returns `ErrSessionIndexRequired` and every other operation works unchanged

#### Scenario: preempted lister fallback
ID: `stores.optional-preempted-lister-fallback`
- WHEN a `Runs` implementation does not implement `PreemptedLister` and a run was preempted
- THEN `Recover` completes without error, the run stays `Suspended` and `Resume(token, Continue())` still works

### Requirement: Notice outbox

`Finish` and `Suspend` MUST append a `RunNotice` (`streams`) in the same transaction as the state change; a crash after the transaction never loses the notice and a crash before it never emits one.

#### Scenario: notice written with finish
ID: `stores.notice-written-with-finish`
- WHEN the pod crashes right after `Runs.Finish` commits and before any delivery
- THEN another pod's dispatcher claims the notice through `Notices` and delivers it; an unacknowledged claim returns to pending and a redelivery carries the same notice id, which is the consumer's idempotency key (`streams`)

### Requirement: Run mailbox

Every run MUST have a mailbox in `Runs`. `Signal` MUST append signals for `Running` runs and MUST append `SignalCancel` for `Resuming` runs. It MUST return `ErrRunNotActive` for other state and signal combinations, and `ErrMailboxFull` past `MaxPendingSignals`. `Drain` MUST return and remove pending signals in arrival order for the lease holder only. `Cancel` is `Signal{SignalCancel}`.

#### Scenario: cancel signal crosses pods
ID: `stores.signal-cancel-cross-pod`
- WHEN pod A calls `Signal(runID, SignalCancel)` while pod B holds a `Running` or `Resuming` lease
- THEN pod B's next `Drain` returns the cancel and the run stops at that safe point
- AND a steer sent to a `Resuming` run is refused with `ErrRunNotActive`

#### Scenario: mailbox full
ID: `stores.mailbox-full`
- WHEN eleven steers are posted before the holder drains
- THEN the eleventh returns `ErrMailboxFull` and the first ten are delivered in order

### Requirement: Session index

`SessionMeta.Handoff` MUST carry the `HandoffContext` recorded when a run requests a human, and `SessionPatch.Handoff` MUST set it through `UpdateSession`. Both fields default to the zero value, so a stored session row and a request row stay compatible and no data migration is required.

#### Scenario: control in session index
ID: `stores.control-in-session-index`
- WHEN two sessions are `ControlHandoffRequested` and one is `ControlHuman`
- THEN `Sessions` with `Control: ControlHandoffRequested` returns the two, ordered by `LastActivity`, for an operator queue

#### Scenario: sessions listed by owner
ID: `stores.sessions-listed-by-owner`
- WHEN subject `u1` has three sessions and `u2` has two in the same tenant
- THEN `Stack.Sessions` for `u1` returns exactly the three with `Title`, `Messages` and `LastActivity`

#### Scenario: sessions ordered by last activity
ID: `stores.sessions-order-last-activity`
- WHEN a message is appended to the oldest of a subject's sessions
- THEN it is listed first and the cursor from the previous page still resumes without duplicates

#### Scenario: forks and children hidden by default
ID: `stores.sessions-default-excludes-forks-children`
- WHEN a subject has a primary session, a fork of it, a sub-flow child and a shadow session
- THEN the default listing returns the primary and the fork only, and `Kinds: [SessionChild]` returns the child

#### Scenario: purge respects pinned and archived
ID: `stores.purge-respects-pinned-and-archived`
- WHEN `Purge` runs with a 30-day threshold over a pinned session, an archived session 200 days old and an archived one 100 days old
- THEN the pinned session stays, the 200-day archived one is purged and the 100-day one stays

### Requirement: Forking

`Stores.ForkSession(from, upTo)` MUST create a new session with the parent's history prefix through `upTo`, preserving message IDs, origins and compaction blocks.

#### Scenario: fork copies the prefix
ID: `stores.fork-prefix`
- WHEN `ForkSession(s, m7)` is called on a session with ten messages
- THEN the new session loads seven messages with their original IDs, origins and compaction blocks, `ForkedFrom` is `{s, m7}` and an audit record `session_fork` exists

#### Scenario: fork requires no lease
ID: `stores.fork-requires-no-lease`
- WHEN the parent has a live run lease
- THEN `ForkSession` returns `ErrRunActive` and no session is created

#### Scenario: fork survives parent delete
ID: `stores.fork-survives-parent-delete`
- WHEN the parent is deleted with `DeleteSession`
- THEN the fork still loads its full history

#### Scenario: reconstruct crosses fork
ID: `stores.reconstruct-crosses-fork`
- WHEN `Reconstruct` runs on a fork
- THEN the trail starts with the parent's records through `UpTo`, a fork marker, then the fork's own records

### Requirement: Feedback store

Feedback MUST be removed with its session on erasure or deletion.

#### Scenario: feedback cascades on erase
ID: `stores.feedback-cascades-on-erase`
- WHEN `EraseSubject` or `DeleteSession` runs for a session with feedback rows
- THEN `FeedbackStore.Feedback(sessionID)` returns nothing and audit keeps the `feedback` records with checksums only

### Requirement: Retention and legal hold

Retention MUST be one `RetentionPolicy` per stack (`WithRetention`; default 90 days / 180 days / 2 years), overridable per tenant through the optional `RetentionSource`. `Stack.Maintain` drives the tier sweep through `stores.Sweep`. It expires eligible events and evicts finished runs under each tenant's retention policy and legal holds. It calls the configured backend maintenance hook after the sweep.

#### Scenario: purge by tier
ID: `stores.retention-purge-by-tier`
- WHEN a tenant's policy is `{Conversation: 30d, Working: 60d, Audit: 1y}` and `Maintain` runs over a session idle 40 days with notes written 40 days ago
- THEN the session's messages, events, outputs, checkpoints, journal, feedback and redaction map are gone, the notes remain, the audit records remain, and the `purge` audit record carries the counts

#### Scenario: zero retention deletes at finish
ID: `stores.retention-zero-deletes-at-finish`
- WHEN a flow built with `agent.Ephemeral()` finishes a run
- THEN no message, event, output or checkpoint of the session remains, the run's audit records remain with checksums, and a `Send` on the session starts from an empty history

#### Scenario: hold blocks delete and purge
ID: `stores.hold-blocks-delete-and-purge`
- WHEN a session has `Hold: "case-42"`, is 400 days idle, and `DeleteSession` then `Maintain` run
- THEN `DeleteSession` returns `ErrSessionHeld`, `Maintain` leaves the session intact with `Held: 1`, and `gohan.retention.held` is 1

#### Scenario: purge audited
ID: `stores.purge-audited`
- WHEN `Maintain` purges twelve sessions of tenant `t1`
- THEN one audit record `purge` for `t1` names the tenant, the policy in force and the per-store counts, and no content

#### Scenario: maintain covers runs and events
ID: `stores.maintain-covers-runs-and-events`
- WHEN `Stack.Maintain` runs over a tenant whose finished runs and events are older than the Conversation cutoff
- THEN the tier sweep, event expiry and finished-run eviction each run under the tenant's policy, `postgres.Maintain` runs partition upkeep whose drop cutoff no tenant policy can contradict, and the `purge` audit record carries the counts

#### Scenario: maintenance respects tenant cutoffs and holds
ID: `stores.maintain-isolates-retention`
- WHEN two tenants retain conversations for 30 and 90 days and each has a finished run idle for 40 days
- AND the first tenant has another such run in a session under legal hold, another in a pinned session, another in a session with a live-lease run, and another in a suspended session whose checkpoint `ExpiresAt` has passed
- THEN maintenance expires only the first tenant's unheld, unpinned runs in aging sessions, including the expired-checkpoint suspended one, with their aliases and events
- AND the held, pinned and live-lease runs keep their records, aliases, events and pending notices, and the second tenant's run is untouched

### Requirement: Session erasure dispatch

A session log MUST use `EraseSessionDependents` for each removed session named in `Deleted` when the dependent implements `SessionErasureDependent`. It MUST use `DeleteSessionDependents` for every other removed session. Ordinary `Delete` and `Purge` write no erasure record.

#### Scenario: run erasure record
ID: `stores.run-erasure-record`
- WHEN a built-in run store erases a session with several runs and the driver completes some reported run IDs
- THEN the first call reports every run, and a later call reports the remaining IDs but not the completed IDs

#### Scenario: erasure cascade records runs
ID: `stores.erasure-cascade-records-runs`
- WHEN a PostgreSQL or memory session log erases a session with a registered PostgreSQL run dependent
- THEN the removed runs are recorded with their removal, and an ordinary delete or purge records nothing

### Requirement: Session deletion

`Stores.DeleteSession` MUST delete the session and its dependent records while retaining audit records with content checksums only. Ordinary `Delete` and `Purge` remove run events and pending notices. Refusal checks cover the session and every linked descendant before removal. PostgreSQL removes the records in the session-delete transaction.

#### Scenario: delete cascades
ID: `stores.delete-cascades`
- WHEN `Stores.DeleteSession` is called for a session with checkpoints, journal entries, outputs, notes and events
- THEN the session, its child and shadow sessions, and every dependent record are removed from all stores; audit records remain with content checksums only; a session under a hold fails with `ErrSessionHeld` first, and otherwise a live lease makes the call fail with `ErrRunActive`

#### Scenario: cascade refuses on a protected descendant
ID: `stores.cascade-refuses-on-descendant`
- WHEN `DeleteSession` targets a session whose child is under a legal hold, and a second call targets a session whose shadow holds a live lease
- THEN each call fails with the descendant's refusal error before removing anything, and both parents keep their runs, events and pending notices
- WHEN `Purge` walks a candidate whose descendant is under a legal hold
- THEN the whole subtree is skipped and only unblocked candidates are purged

#### Scenario: purge cascades to events
ID: `stores.purge-cascades-events`
- WHEN `Purge` removes an eligible session whose runs hold events, in the memory store and in PostgreSQL
- THEN the events of every removed run are gone from the event log and a later `Read` for those runs yields nothing
- WHEN a PostgreSQL dependent deletion fails after the run rows are removed
- THEN the transaction rolls back and the session, its runs, events and notices all remain

#### Scenario: notices purged with the session
ID: `stores.notices-purged-with-session`
- WHEN a session with pending unacknowledged run notices is deleted or purged, in the memory store and in PostgreSQL
- THEN those notices are gone and a later `Notices` claim never returns their ids
- WHEN one notice was claimed by a dispatcher whose claim has not expired
- THEN the commit removes it anyway and it never returns to pending after the claim expires

### Requirement: Maintenance aging and partition upkeep

Maintenance age MUST follow the *Retention tiers* rules on each store's own clock: conversation-tier age is the store clock minus `SessionMeta.LastActivity`, and a record is eligible exactly when its age reaches the tier cutoff. Finished runs age with their session, never on a per-run clock. A legal hold MUST keep the session's runs, aliases, events and notices. PostgreSQL partition upkeep after the sweep MUST NOT drop a partition containing rows protected by any tenant's policy or hold.

#### Scenario: partition upkeep never drops protected rows
ID: `stores.maintain-partition-upkeep-tenant-safe`
- WHEN one physical partition holds rows of a 30-day tenant, a 2-year tenant and a session under legal hold, all older than the 30-day cutoff
- THEN the sweep deletes only the rows whose own session is eligible, and partition upkeep keeps the partition while a protected row remains in it

### Requirement: Finished run and event eviction

Eviction MUST skip both stores when the runs store lacks the eviction surface, the event log lacks `EventEraser` or the session log lacks `SessionRetentionReader`. Supporting stores MUST evict eligible terminal runs and their aliases under the tenant's Conversation cutoff and recheck eligibility at mutation. When event cleanup is separate from run deletion, the run IDs MUST remain recoverable until cleanup succeeds. Evicted runs lose their pending notices and all run-owned event state.

#### Scenario: finished runs evicted
ID: `stores.maintain-evicts-finished-runs`
- WHEN the sweep runs over finished runs older than the Conversation cutoff
- THEN their run records, operation-index aliases and still-pending notices are gone, `ByOperation` returns `ErrRunNotFound`, and the event log holds no window, sequence entry or compaction fingerprint for them

#### Scenario: live run sequence survives expiry
ID: `stores.expire-keeps-live-run-sequence`
- WHEN `Expire` drops the old events of a run that still exists and the run appends again
- THEN the new event's `Seq` follows the run's last assigned sequence and a `Read` at a cursor below the next sequence is refused with `ErrStaleCursor`
- AND an evicted finished run's sequence entry and compaction fingerprints are forgotten with its window

#### Scenario: eviction rechecks eligibility at mutation
ID: `stores.eviction-rechecks-at-mutation`
- WHEN a run passes sweep selection and then gains a legal hold, a live lease or fresh activity before its deletion
- THEN the mutation-time recheck skips it and its record, alias, events and notices remain readable

#### Scenario: failed event cleanup stays retryable
ID: `stores.eviction-requires-event-cleanup`
- WHEN the run store supports eviction but the event log lacks `EventEraser`
- THEN the pair is skipped whole and the runs stay in place
- WHEN event cleanup fails after the run records are removed
- THEN the evicted ids stay recoverable, a later `Maintain` completes the cleanup, and no event of the evicted runs survives the retry

#### Scenario: eviction requires the session read
ID: `stores.eviction-requires-session-read`
- WHEN the runs store supports eviction, the event log offers `EventEraser` and the session log lists retention sessions without `SessionRetentionReader`
- THEN `Maintain` evicts nothing and the finished runs stay in place with their records
- AND the sweep still expires eligible events and purges an aging session that has no runs

#### Scenario: eviction bounds notices and aliases under churn
ID: `stores.eviction-bounds-notices-and-aliases`
- WHEN one continuously active session accumulates finished runs past the cutoff across bounded fake-clock churn with no dispatcher acking
- THEN each `Maintain` removes the evicted runs' pending notices and aliases
- AND the session's retained notice and alias counts stay bounded by the runs inside the cutoff, not by the number of runs ever started

### Requirement: Audit trail

`AuditLog.Append` MUST be called only from chain steps and the harness. Records carry checksums and sizes of args and results, never content.

#### Scenario: chain-written only
ID: `stores.chain-written-only`
- WHEN a tool implementation, a context provider or user middleware attempts to append an audit record
- THEN there is no API path to do so; only steps and the harness hold the writer

#### Scenario: decision trail
ID: `stores.decision-trail`
- WHEN a run denies one tool by scope, asks approval for another, resumes with approver `op-7`, and finishes
- THEN `Reconstruct(sessionID)` yields records for scope denial, gate `Ask`, `Resumed{Approver: "op-7", Verdict: approve}`, tool outcome with `ResultSHA`, and run finish, in order, each carrying `ManifestHash` and `ModelVersion`

#### Scenario: no content
ID: `stores.no-content`
- WHEN a tool returns a 50 KiB result containing an email address
- THEN no audit record contains the address; the record carries `ResultSHA` and `ResultBytes = 51200`

#### Scenario: append failure is fatal to the step
ID: `stores.append-failure-is-fatal-to-the-step`
- WHEN `AuditLog.Append` fails during a gate decision
- THEN the tool does not execute and the run fails with `*StepError{Step: "gate"}`

#### Scenario: journal TTL
ID: `stores.journal-ttl`
- WHEN a run finished 25 h ago (TTL 24 h)
- THEN its journal results are purged and its audit records remain

#### Scenario: hash chain
ID: `stores.hash-chain`
- WHEN a record in the middle of a session is modified in the store
- THEN `Reconstruct` reports a chain break at that record

### Requirement: Checkpoint versioning and quota pools

A checkpoint MUST carry the backend and backend version that wrote it, and the additive `WorkspaceGeneration int64` field names the session workspace generation the checkpoint's ref was published at; a checkpoint written before this field reads it as zero, which restores only a session that holds no durable workspace metadata.

#### Scenario: native checkpoint after adapter upgrade
ID: `stores.native-checkpoint-after-adapter-upgrade`
- WHEN an eino agent flow suspended under adapter version X is resumed under version Y
- THEN resume proceeds via `Replay` and `gohan.resume.fallback_replay` increments

#### Scenario: graph checkpoint incompatible
ID: `stores.graph-checkpoint-incompatible`
- WHEN the same happens to an eino graph flow
- THEN `Resume` returns `ErrCheckpointIncompatible` and the token is not consumed

#### Scenario: shared pool across services
ID: `stores.shared-pool-across-services`
- WHEN two processes use profiles with `QuotaPool: "openai-prod"` backed by `adapter/redis`
- THEN their combined request rate never exceeds the pool limit

#### Scenario: batch yields to interactive
ID: `stores.batch-yields-to-interactive`
- WHEN pool queue-wait for `Interactive` exceeds the threshold while a `Batch` flow is running
- THEN new `Batch` admissions are deferred until it recovers and `gohan.pool.deferred{class=batch}` increments

#### Scenario: daily pool budget
ID: `stores.daily-pool-budget`
- WHEN `pool/day` spend reaches its limit
- THEN new model calls on that pool fail `Permanent` with `*LimitExceededError{Limit: "pool/day"}` until the window resets

### Requirement: Postgres contract

`adapter/postgres` MUST implement every store port the core declares in its own module `github.com/victorzhuk/gohan/adapter/postgres`: `SessionLog` (with `SessionIndex` and `SessionWorkspaceMeta`), `Runs` (with `PreemptedLister`, `SuspendReasonRecorder`, `FinishReasonRecorder`, `SessionRunFinder` and `SessionLeaseProbe`), `AuditLog`, `OutputStore`, `EventLog`, `NotesStore` and `RedactionMaps`.

#### Scenario: schema owned by the adapter
ID: `stores.pg-schema-owned`
- WHEN two stacks are built with `WithSchema("a")` and `WithSchema("b")` on one database
- THEN each sees only its own sessions and runs and neither migration touches the other schema

#### Scenario: migrate serialised
ID: `stores.pg-migrate-serialised`
- WHEN five pods call `Migrate` at the same time
- THEN one applies each pending version, the others wait on the advisory lock and finish with nothing to do

#### Scenario: schema too old
ID: `stores.pg-schema-too-old`
- WHEN `postgres.New` runs against a schema below its `MinSchema`
- THEN it fails with `ErrSchemaTooOld` before any query

#### Scenario: schema ahead warns
ID: `stores.pg-schema-ahead-warns`
- WHEN the schema is one version newer than the code knows
- THEN `Build` succeeds, `gohan.postgres.schema_ahead` is 1 and every store suite still passes

#### Scenario: partitions created ahead
ID: `stores.pg-partitions-ahead`
- WHEN `Maintain` runs
- THEN partitions exist for the next 14 days and a write dated inside them succeeds; a write beyond them fails with `ErrPartitionMissing`

#### Scenario: fresh equals upgraded
ID: `stores.pg-fresh-equals-upgraded`
- WHEN `storetest.Migrations` compares a fresh head install with one migrated from version 1
- THEN the schema dumps are identical apart from partition names and the suites pass on both

#### Scenario: migration down-up-down
ID: `stores.pg-migration-down-up-down`
- GIVEN an empty scratch schema installed at head and a separate fresh head install for comparison
- WHEN every embedded down section runs newest first and migration bookkeeping is cleared
- THEN the recorded migration version is zero
- WHEN `postgres.Migrate` reapplies the migrations
- THEN every embedded version is applied and the normalized column and constraint definitions match the fresh head install
- WHEN every down section runs newest first again and migration bookkeeping is cleared
- THEN the only ordinary table remaining is `schema_migrations`

#### Scenario: auto-migrate refused in production
ID: `stores.pg-auto-migrate-refused-in-prod`
- WHEN a stack with `WithAutoMigrate()` is built with `CostTags.Environment: "production"`
- THEN `Build` fails naming the option

### Requirement: Postgres journal and checkpoint contract

The same module MUST also implement `Checkpoints` (with `CheckpointResumer` and `ResumeReadyLister`) and `Journal` (with `CompleteTx` and `ModelCompleter`).

#### Scenario: retention by partition
ID: `stores.retention-by-partition`
- WHEN journal retention runs for a day older than TTL
- THEN the adapter drops the partition and no row-level `DELETE` is issued

#### Scenario: transaction across model call
ID: `stores.transaction-across-model-call`
- WHEN example code holds a `pgx.Tx` across `flow.Invoke`
- THEN the lint fails the build

#### Scenario: bloat bound
ID: `stores.bloat-bound`
- WHEN `storetest.Bloat` runs 1 M reserve/complete cycles
- THEN p99 `Reserve` stays under the bound and dead tuples stay bounded

### Requirement: Postgres schema ownership and maintenance

`adapter/postgres` MUST own schema upkeep: `Migrate` applies embedded versions under one advisory lock to `TargetVersion`; `gohan-postgres migrate` drives it offline; `Maintain` creates time partitions, reaps dead runs via `SKIP LOCKED` with coalesced heartbeats and drops aged partitions. Deployments MUST run expand migrations before rollouts and contract migrations only after all readers serve the new shape.

#### Scenario: migrate command drives one path
ID: `stores.pg-migrate-command`
- WHEN an operator runs `gohan-postgres migrate` with a target schema and `TargetVersion` on a schema three versions behind
- THEN exactly the pending versions apply under the advisory lock and a second run reports nothing to do

#### Scenario: maintain is idempotent and concurrent-safe
ID: `stores.pg-maintain-idempotent`
- WHEN two processes call `Maintain` at the same time
- THEN partitions exist once for the rolling window, expired partitions are dropped and both calls finish without error

#### Scenario: expand before contract across versions
ID: `stores.pg-expand-contract-skew`
- WHEN a reader on version N-1 and a writer on version N share one schema during a rolling upgrade
- THEN the writer uses only expanded columns and the contract migration is refused until every reader serves version N

#### Scenario: hot runs table stays small
ID: `stores.pg-hot-runs-reaping`
- WHEN dead runs accumulate while active runs heartbeat every interval and a reaper runs under live workers
- THEN reaping takes bounded `SKIP LOCKED` batches without blocking workers, heartbeats coalesce to one row update per run and the hot table stays within its row bound

### Requirement: Postgres output claim ledger

`adapter/postgres.Outputs.Put` MUST record one claim per `(ref, session)`, so a ref written again by another session keeps a claim for each. A ref MUST live until its last claim drops; subject erasure and the session cascade MUST drop only their own claims and MUST delete a ref only when no claim remains. `CopySessionDependents` MUST give a fork a claim on each ref the parent owns.

#### Scenario: shared ref survives one owner's erasure
ID: `stores.pg-output-shared-ref-survives-erase`
- WHEN two sessions of different subjects `Put` equal bytes yielding one ref and one subject is erased
- THEN the ref still reads for the other subject and the erasure report counts no removal for it

#### Scenario: last claim drops the ref
ID: `stores.pg-output-last-claim-deletes-ref`
- WHEN the last claim on a ref drops through a session delete
- THEN `Get(ref)` returns `stores.ErrOutputNotFound`

### Requirement: Postgres output claim backfill

The migration MUST create session claims for surviving persisted references whose session and owner are reconstructable. When no session attribution survives, it MUST preserve every `output_record` tenant and subject as a legacy owner claim and MUST NOT invent a synthetic session. A ref MUST stay live while a session claim or a legacy owner claim exists, and a claim change MUST run under a ref-keyed advisory lock taken in sorted order.

#### Scenario: reconstructable legacy ownership is preserved
ID: `stores.pg-output-legacy-claims-preserved`
- WHEN an upgraded fixture holds refs whose runs still reference them through the recorded session and owner
- THEN each ref keeps a session claim after the migration and the subject erasure of one owner does not delete it for the other

#### Scenario: Put cannot race last-claim removal
ID: `stores.pg-output-put-erase-race`
- WHEN `Put` for one ref and the removal of that ref's last claim run concurrently
- THEN the ref survives with exactly one claim and `Get(ref)` returns the canonical bytes

### Requirement: Postgres session index pagination

The PostgreSQL session index MUST freeze complete matching membership and LastActivity-descending order for each cursor. Activity changes MUST NOT omit or duplicate surviving members. Filters MUST select membership before pagination. The default page size MUST be 25 and the maximum MUST be 200. Cursors MUST remain owner-scoped and expire after LeaseTTL.

#### Scenario: order and filters inside the query
ID: `stores.pg-sessions-order-and-filters`
- WHEN a subject's sessions mix archived, fork, child and shadow kinds and a message is appended to the oldest primary
- THEN the default page returns primaries and forks only, oldest-by-activity last, and the archived, child and shadow sessions appear only under the matching filters

#### Scenario: activity change between pages
ID: `stores.pg-sessions-cursor-stable`
- WHEN a session's `LastActivity` changes between two page requests on one cursor
- THEN that session is returned at most once and the page boundary stays bound to the cursor's snapshot

#### Scenario: snapshot stays complete past one page cap
ID: `stores.pg-sessions-snapshot-complete`
- WHEN more than 1600 matching sessions exist and unseen sessions change activity between pages
- THEN every surviving snapshot member appears exactly once in the initial order

#### Scenario: cursor expiration refuses continuation
ID: `stores.pg-sessions-cursor-expiration`
- WHEN the store clock reaches the cursor expiration time
- THEN continuation fails without restarting the listing

#### Scenario: expired cursors are pruned
ID: `stores.pg-sessions-cursor-pruned`
- WHEN Sessions or Purge executes after expiration
- THEN expired headers and items are removed

#### Scenario: cursor is bound to its owner
ID: `stores.pg-sessions-cursor-owner-scope`
- WHEN another owner submits the cursor
- THEN the adapter returns `types.ErrSessionForbidden`

#### Scenario: membership stays frozen
ID: `stores.pg-sessions-cursor-membership`
- WHEN a new session appears or existing filters change after materialization
- THEN continuation retains the initial membership

#### Scenario: invalid cursor is refused
ID: `stores.pg-sessions-cursor-invalid`
- WHEN a cursor is malformed, missing, or used with different filters
- THEN the adapter refuses it without restarting

### Requirement: Postgres journal reservation atomicity

`adapter/postgres.Journal.Reserve` and `ReserveTx` MUST make a first reservation atomic: a missing row's `SELECT ... FOR UPDATE` MUST NOT be the only guard. The adapter MUST insert with conflict handling and then read the row under `FOR UPDATE`, so concurrent first reservations of one `CallKey` yield exactly one `created=true` and the others reuse or refresh the winner's entry.

#### Scenario: concurrent first reservation
ID: `stores.pg-journal-concurrent-reserve`
- WHEN ten goroutines `Reserve` the same fresh `CallKey`
- THEN exactly one gets `created=true` and no caller receives a unique-violation error

### Requirement: Postgres operation-id uniqueness

`adapter/postgres.Runs.Start` MUST refuse a duplicate tenant-scoped `OperationID` with `stores.OperationExistsError{RunID}` naming the recorded run and MUST NOT surface a raw unique-violation when two sessions race the same operation id. The per-session advisory lock alone does not serialise this.

#### Scenario: operation id raced across sessions
ID: `stores.pg-operation-id-cross-session-race`
- WHEN two concurrent `Start` calls on different sessions use the same tenant `OperationID`
- THEN exactly one succeeds and the other gets `stores.OperationExistsError{RunID}` naming the recorded run

### Requirement: Postgres notice claim exclusivity

`adapter/postgres.Runs.Notices` MUST claim each pending notice with a guarded claim that succeeds for one dispatcher only, so two concurrent dispatchers never receive the same notice id. An unacknowledged claim MUST expire after `LeaseTTL` and return the notice to pending with its id unchanged.

#### Scenario: two dispatchers never share a notice
ID: `stores.pg-notice-claim-exclusive`
- WHEN two dispatchers call `Notices` at the same time
- THEN no notice id is returned to both, and after the claim expires the notice returns to pending with the same id

### Requirement: Postgres session cascade atomicity

`adapter/postgres.SessionLog` `Delete`, `Purge` and `EraseSessions` MUST delete dependents inside the session-delete transaction through package-local transaction methods on the concrete `Runs`, `Notes`, `Outputs` and `Checkpoints` stores. A rollback MUST preserve the session and all dependent rows, and a commit MUST remove them all.

#### Scenario: cascade commits or rolls back as one
ID: `stores.pg-cascade-in-one-transaction`
- WHEN a session delete removes dependent rows and the transaction rolls back
- THEN no dependent row is removed, and on commit the session and every dependent row are gone

### Requirement: Postgres session history transition

The Postgres adapter SHALL preserve session history and its public contracts during expansion, backfill, cutover, and retirement. It SHALL NOT retire the legacy representation until all incompatible readers and writers have stopped and the row representation is complete and reconciled. The operator SHALL independently verify fleet compatibility before declaring the migration reader floor.

#### Scenario: Legacy writer during bridge deployment
ID: `stores.pg-history-bridge-skew`
- WHEN a legacy writer appends while a bridge reader and writer serve the same schema
- THEN legacy and bridge readers observe the committed history in order
- AND the transition does not declare the row representation complete

#### Scenario: Backfill interrupted during concurrent bridge writes
ID: `stores.pg-history-backfill-resume`
- WHEN a backfill stops after a committed batch and a bridge writer appends before it resumes
- THEN the resumed backfill preserves every committed envelope and message identity in order
- AND reconciliation detects any gap or mismatch before row-only writes begin

#### Scenario: Retirement floor and fleet barrier
ID: `stores.pg-history-retirement-barrier`
- WHEN the declared reader floor is below the retirement migration's required floor
- THEN the migration refuses without dropping the legacy column
- AND an adequate declaration alone does not establish that incompatible readers and writers have stopped

#### Scenario: Rollback after row-only writes
ID: `stores.pg-history-rollback`
- WHEN an operator restores a legacy binary after row-only writes
- THEN the operator first reconstructs and verifies the legacy representation or restores a consistent backup with subsequent writes accounted for

### Requirement: Postgres bounded session append

After row-only cutover, a Postgres session append SHALL write only the appended message envelopes and session metadata. It SHALL NOT read or rewrite earlier history for an ordinary append. It SHALL preserve version conflicts and atomicity.

#### Scenario: Append to histories of different lengths
ID: `stores.session-append-cost-bounded`
- WHEN the same message is appended to short and long sessions after cutover
- THEN neither append reads or rewrites earlier history
- AND each advances the session version by the number of appended messages

#### Scenario: Concurrent stale append
ID: `stores.pg-row-append-conflict`
- WHEN two writers append with the same expected version
- THEN one commits and the other receives `types.ErrVersionConflict`
- AND the refused append leaves no message or metadata changes

### Requirement: Postgres candidate-scoped session purge

The Postgres adapter SHALL select purge candidates without reading message history. It SHALL lock and recheck current eligibility before deletion. It SHALL preserve ordinary and archived retention, pins, holds, active runs, and transactional dependent deletion.

#### Scenario: Eligibility changes during purge
ID: `stores.purge-reads-candidates-only`
- WHEN a candidate is pinned, held, archived, or appended before purge obtains its session lock
- THEN purge evaluates the current state under that lock
- AND candidate selection does not read message history
- AND purge does not delete a session that is no longer eligible

#### Scenario: Dependent deletion fails
ID: `stores.pg-purge-rollback`
- WHEN a transactional dependent deletion fails during purge
- THEN purge rolls back the session and its transactional dependent deletions

### Requirement: Postgres migration Up markers

The Postgres migrator SHALL reject new migration files without a goose Up marker. It SHALL retain compatibility with the exact immutable historical 00003 file. It SHALL enforce a valid declared reader floor on marked contract migrations.

#### Scenario: Historical and new unmarked migrations
ID: `stores.migration-requires-up-marker`
- WHEN a fresh schema applies the exact historical 00003 file
- THEN migration proceeds past that file
- WHEN a new unmarked migration or an altered unmarked 00003 is applied
- THEN migration fails before executing that file

### Requirement: Postgres session run discovery

`adapter/postgres.Runs` MUST implement `gohan.SessionRunFinder` through `RunForSession(ctx context.Context, sessionID string) (stores.Run, error)`. It MUST return the session's most recent run whose state is `Running` or `Resuming` and whose non-null lease expires strictly after the store clock, and MUST return `stores.ErrRunNotFound` when no row is eligible. `Suspended`, terminal, expired and null-lease runs MUST be excluded.

#### Scenario: live run found for another pod
ID: `stores.pg-run-for-session-active`
- WHEN a session holds a live run lease and a second pod looks it up
- THEN `RunForSession` returns that run and `Signal` on its id is accepted

#### Scenario: no live run
ID: `stores.pg-run-for-session-none`
- WHEN the only run for a session has a lease expired by the store clock
- THEN `RunForSession` returns `stores.ErrRunNotFound`

#### Scenario: ineligible run states are excluded
ID: `stores.pg-run-for-session-ineligible`
- WHEN the only run for a session is `Suspended`, terminal, or holds a null lease
- THEN `RunForSession` returns `stores.ErrRunNotFound`

### Requirement: Session run discovery

The core memory `Runs` implementation MUST implement
`SessionRunFinder.RunForSession(ctx, sessionID) (stores.Run, error)`. It MUST
return the session's active run, and MUST NOT return an inactive run. A run
is active only when its state is `Running` or `Resuming` and its lease is
live. It MUST return `stores.ErrRunNotFound` when the session has no active
run. `Cancel`, `Steer` and `ActiveRun` MUST reach a run another pod started
through this interface. The `Runs` port MUST NOT gain a method.

#### Scenario: memory finder reaches a cross-pod run
ID: `stores.run-for-session-cross-instance`
- WHEN a run is `Running` or `Resuming` with a live lease and was not started by this process
- THEN `RunForSession` returns it and `Cancel` reaches it

#### Scenario: finder refuses an absent run
ID: `stores.run-for-session-absent`
- WHEN the session has no active run
- THEN `RunForSession` returns `stores.ErrRunNotFound`

#### Scenario: finder refuses an inactive run
ID: `stores.run-for-session-terminal`
- WHEN the session's run is `Suspended` or reached a terminal state
- THEN `RunForSession` returns `stores.ErrRunNotFound`

#### Scenario: Expired run excluded from active session discovery
ID: `stores.run-for-session-expired`
- **WHEN** a session's stored `Running` or `Resuming` run has an expired lease
- **THEN** `RunForSession` treats the session as having no active run

### Requirement: A failed lease probe refuses

The optional `SessionLease(ctx, sessionID) (bool, error)` probe SHALL report lease inspection errors. A failed probe SHALL block progress and SHALL NOT fall back to the bool-only probe. Memory and PostgreSQL runs SHALL implement it. PostgreSQL SHALL return `(false, nil)` only for no matching row and SHALL propagate database and cancellation errors. Existing bool-only implementations remain supported.

#### Scenario: Lease status is unavailable
ID: `stores.lease-status-unavailable-refuses`
- WHEN lease inspection returns an error after cancellation signals the run
- THEN cancellation returns the inspection error without signaling again or reporting lease release
- AND takeover also returns an inspection error from its lease wait without undoing earlier effects

### Requirement: Finish reason reporting

A durable finish through the reason-recording path MUST report the run's
real `StopReason`. The terminal notice reason MUST be the recorded
`StopReason` when one was recorded. The store MUST NOT report
`StopCompleted` for a run that ended with `StopLimit`, `StopHandedOff` or
`StopCancelled`.

#### Scenario: notice carries the recorded reason
ID: `stores.finish-notice-recorded-reason`
- WHEN a run finishes through `FinishWithReason` with reason `StopLimit`
- THEN the terminal notice reason is `StopLimit`, not `StopCompleted`

#### Scenario: cancelled finish reports cancelled
ID: `stores.finish-notice-cancelled`
- WHEN a run finishes through `FinishWithReason` with reason `StopCancelled`
- THEN the terminal notice kind is `NoticeCancelled` and the reason word is `StopCancelled`

### Requirement: Every lease acquisition preserves session exclusivity

Start, resume and reclaim MUST atomically refuse another live run in the same session. Every successful acquisition MUST update session ownership consistently. Reclaim MUST accept only an expired stored `Running` or `Resuming` state.

#### Scenario: A suspended run resumes while a newer run owns the session
ID: `stores.resume-session-exclusive`
- WHEN run A is suspended and run B holds a live lease for the same session
- THEN resuming A returns `ErrRunActive` without changing either run

#### Scenario: Reclaim races another acquisition
ID: `stores.reclaim-session-exclusive`
- WHEN an older expired run is reclaimed while a newer run owns the session
- THEN reclaim returns `ErrRunActive` and the newer owner's lease remains usable

#### Scenario: Reclaim keeps the oldest lease and refuses the newer run
ID: `stores.reclaim-oldest-first-exclusive`
- WHEN the oldest expired run is reclaimed and a newer expired run in the same session is then reclaimed
- THEN the newer reclaim returns `ErrRunActive` and the reclaimed oldest run holds a live session lease

#### Scenario: Start is refused while a reclaimed lease is live
ID: `stores.start-refused-reclaimed-lease`
- WHEN `Start` is called for the same session while the reclaimed run holds the session lease
- THEN it returns `ErrRunActive`

#### Scenario: Start is refused while a resumed older run owns the session
ID: `stores.resume-older-owner-blocks-start`
- WHEN the older run resumes and holds the session lease
- THEN a `Start` for the same session returns `ErrRunActive`

#### Scenario: A stored terminal or suspended run is reclaimed
ID: `stores.reclaim-state-refused`
- WHEN a caller attempts to reclaim a stored terminal or suspended run
- THEN reclaim returns `ErrRunNotActive` without minting ownership

### Requirement: PostgreSQL is authoritative for production ownership time

Without an explicit testing clock override, PostgreSQL MUST compute and compare persisted lease and checkpoint expiry times using database time. A process clock difference MUST NOT change ownership, expiry, staleness or active-session discovery.

#### Scenario: Independent adapter instances have skewed process clocks
ID: `stores.postgres-ownership-database-time`
- WHEN independent adapter instances share a database and their process clocks differ
- THEN a live lease remains owned and an unexpired checkpoint remains resumable by database time

### Requirement: Checkpoint lifetime is independent store policy

The driver MUST NOT derive checkpoint expiry from its execution lease. A positive configured checkpoint TTL MUST be measured by the store at creation when explicit expiry is absent. Zero TTL MUST retain no automatic expiry. Explicit expiry MUST remain unchanged. Negative policy MUST be refused before writing.

#### Scenario: A healthy execution outlives its initial lease
ID: `stores.checkpoint-lifetime-independent`
- WHEN an execution heartbeats past its initial lease deadline and then suspends
- THEN the fresh checkpoint remains usable until its own configured expiry

#### Scenario: Explicit and absent checkpoint expiry
ID: `stores.checkpoint-lifetime-policy`
- WHEN checkpoints are written with explicit expiry, a positive store TTL or neither
- THEN explicit expiry is preserved, configured TTL is measured from store time, and the absence of both leaves expiry unset

### Requirement: Optional checkpoint resume port

The optional `CheckpointRuns` port MUST expose this normative method set. Existing frozen `Runs` methods MUST remain unchanged.

```go
type CheckpointRuns interface {
	SuspensionToken(context.Context, string) (types.ResumeToken, error)
	ResumingCheckpoint(context.Context, string, types.ResumeToken, time.Duration) (Lease, error)
}
```

#### Scenario: A token-aware store supports the optional port
ID: `stores.optional-checkpoint-resume-port`
- WHEN the concrete memory or PostgreSQL store is checked for token-aware resume support
- THEN it implements the optional port without changing the frozen run port

### Requirement: Optional checkpoint resume is token-fenced

The optional `CheckpointRuns` surface MUST expose the current suspended token and atomically acquire a resume lease only for that token with exclusive session ownership. Frozen `Runs` methods MUST remain unchanged. A mismatched token MUST leave the current suspension untouched.

#### Scenario: An old token is used after a newer suspension
ID: `stores.resume-current-token-fenced`
- WHEN a run currently waits on token B and a caller requests a lease for token A
- THEN the request returns `ErrTokenMismatch` and B remains current

### Requirement: Recovery discovery limits eligible current checkpoints

Consumed-checkpoint discovery MUST filter for a current unexpired consumed token whose run is still suspended before applying its limit. Preempted discovery MUST filter the actual current checkpoint reason before its limit. Empty resume input MUST NOT determine consumption.

#### Scenario: Completed checkpoints precede a recoverable checkpoint
ID: `stores.resume-ready-filter-before-limit`
- WHEN older consumed checkpoints belong to completed runs and the discovery limit is one
- THEN a newer eligible consumed checkpoint is returned

#### Scenario: Human approval precedes a preempted checkpoint
ID: `stores.preempted-filter-before-limit`
- WHEN an older human approval and a newer preempted checkpoint are suspended and the limit is one
- THEN preempted discovery returns the preempted run only

#### Scenario: Re-entrant run port does not deadlock discovery
ID: `stores.resume-ready-reentrant-run-port`
- WHEN the run port re-enters the checkpoint store during `ResumeReady`
- THEN discovery returns the consumed checkpoint without deadlocking

#### Scenario: Preempted ranking precedes decoding
ID: `stores.preempted-rank-before-decode`
- WHEN a corrupt record is among the preempted candidates
- THEN `Preempted` returns the oldest-first ranking with ties broken by run id when the limit excludes the corrupt record, and returns a decode error when the limit includes it

### Requirement: Per-run cost recording

`Runs` SHALL expose an optional surface that records the spend a run charged before it finishes, so a sub-flow's own cost is readable from its run row. Core MUST discover it by type assertion and MUST NOT fail when a store lacks it: that run keeps `Cost` at zero and the tree total stays authoritative.

```go
type RunCostRecorder interface {
	RecordCost(ctx context.Context, l Lease, cost float64) error
}

type RunSpendRecorder interface {
	RecordSpend(ctx context.Context, l Lease, cost float64, tokens int64) error
}
```

#### Scenario: run cost recorded when the store supports it
ID: `stores.run-cost-optional`
- WHEN one run finishes on a store implementing `RunCostRecorder` and another on a store without it
- THEN the first run's row reports the recorded spend and the second row keeps zero without an error

### Requirement: RunSpendRecorder and Checkpoint recovery identity

Normative `stores` contracts MUST declare `RunSpendRecorder.RecordSpend`, `Run.Tokens`, `Checkpoint.RunID`, and discovery-only `Checkpoint.Token`. `RecordSpend` is lease-fenced, sets cumulative `Cost` and `Tokens` absolutely before suspension, takes precedence over `RunCostRecorder` when present, and leaves the row's spend at zero without failing when absent. `Checkpoint.Token` is populated by discovery reads (`ResumeReady` and `Peek`) and never persisted as a self-referential field inside the checkpoint record.

#### Scenario: RunSpendRecorder and Checkpoint identity match core/stores
ID: `stores.spend-and-checkpoint-contract-parity`
- **WHEN** `just spec-types` checks `openspec/specs/stores/spec.md` against `core/stores`
- **THEN** `RunSpendRecorder` reports `match`, `Run.Tokens` and `Checkpoint.RunID` are declared, and discovery-only `Checkpoint.Token` ownership is documented

### Requirement: Redis contract

`adapter/redis` MUST provide quota pool limiting, class admission, `pool/day` breaker and `EventLog` behind `ModelProfile.QuotaPool` in module `github.com/victorzhuk/gohan/adapter/redis`. Windows, expiry, staleness MUST use Redis server time; callers MUST pass durations. Stores MUST match memory and Postgres port methods and refusals and pass `storetest`. It MUST NOT implement SessionLog/Checkpoints/Journal/Runs/AuditLog/OutputStore/NotesStore/RedactionMaps.

#### Scenario: limiter decided on store clock
ID: `stores.redis-limiter-store-clock`
- WHEN a caller whose wall clock is minutes ahead admits against the pool
- THEN the window boundaries and refill come from Redis server time and the caller cannot extend or shorten its share

#### Scenario: admission class share
ID: `stores.redis-admission-class-share`
- WHEN the pool is near saturation and `Interactive`, `Agentic` and `Batch` requests contend
- THEN `Interactive` is admitted from its reserved share first and `Batch` requests are deferred while queue-wait exceeds the threshold

#### Scenario: pool budget window reset
ID: `stores.redis-pool-budget-window-reset`
- WHEN `pool/day` spend reaches its limit and the UTC day passes on Redis server time
- THEN admission resumes without any caller action and spend restarts from zero for the new window

#### Scenario: shared eventlog reattach
ID: `stores.redis-eventlog-shared-reattach`
- WHEN a client of another service reconnects with `Last-Event-ID` against the shared Redis `EventLog`
- THEN events after that `Seq` replay with no gap and no duplicate, and a cursor older than retained entries is refused instead of served with a gap

#### Scenario: eventlog compaction idempotent
ID: `stores.redis-eventlog-compaction-idempotent`
- WHEN the same compaction publication is appended twice to the Redis `EventLog`
- THEN the first append commits and the second returns the original version appending nothing

#### Scenario: conformance parity
ID: `stores.redis-conformance-parity`
- WHEN the `storetest` suites run against the redis implementations with testcontainers
- THEN the suites pass with the same sentinel refusals and envelope shapes as the memory and Postgres implementations

### Requirement: Optional RunProgressRecorder and durable eviction retry discovery

`Runs` MUST stay frozen. `RecordProgress` replaces totals and admissions under the current lease. A nil row list means unknown. Recording zero IDs stores a non-nil empty list. Without `RunProgressRecorder`, the driver records spend at suspension when `RunSpendRecorder` is available.

`Maintain` discovers unfinished event cleanup from the store only when both `RunEvictionPendingLister` and `RunEvictionCompleter` are available. Otherwise, it retries from the same Stack's pending set. Discovery resumes an eviction that already passed the retention eligibility checks.

When available, `RunEvictionCleaner` fences event cleanup. It calls `erase` only for requested IDs with pending cleanup and no other cleanup in flight. The store MUST refuse reuse of each ID while cleanup is pending or in flight. Successful erasure clears the pending record. Failure leaves it pending for retry. Without `RunEvictionCleaner`, `Maintain` uses the existing erase-then-complete sequence.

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

#### Scenario: Eviction cleanup retry survives stack restart
ID: `stores.eviction-retry-survives-restart`
- **WHEN** `Stack.Maintain` evicts the last run of a session, event cleanup fails, and a new `Stack` runs `Maintain`
- **THEN** the new stack discovers the pending run ID and finishes event cleanup. Failed cleanup keeps the ID pending. Successful cleanup clears it, and the next sweep finds no pending work

### Requirement: Dedicated bloat soak lane

`stores.bloat-bound` MUST retain the 1M-cycle requirement while executing in a dedicated 30m verification lane separate from `TestMigrations`, using a `deadTupleBound` strict enough to fail without autovacuum.

Only a completed non-short run of 1,000,000 cycles with autovacuum enabled can satisfy `stores.bloat-bound`. The gate MUST reject missing or skipped soak evidence.

#### Scenario: Bloat soak enforces real autovacuum bound in dedicated lane
ID: `stores.bloat-bound-strict`
- **WHEN** a separate disposable control runs the same workload with autovacuum disabled
- **THEN** the control observes a dead-tuple bound violation. A timeout or unrelated SQL error fails the scenario

### Requirement: PostgreSQL and Redis store parity

PostgreSQL MUST match Memory on audit hash fields (`ReleaseID`, `Variant`, `PromptName`, `PromptVersion`), `SessionLog` authorization and title setting, `Journal.Unknown`, `FinishWithReason`, `RunSignal` locking/order, `Outputs.EraseSubject` cleanup, and error sentinels.

Redis MUST update stream data and expiry indexes atomically for run erasure and expiry. It MUST preserve unrelated runs and report unsupported deployment modes before mutation.

#### Scenario: PostgreSQL audit chain passes stores.Reconstruct
ID: `stores.pg-audit-reconstruct-parity`
- **WHEN** PostgreSQL persists audit records carrying `ReleaseID`, `Variant`, `PromptName`, and `PromptVersion` and runs concurrent `Purge`
- **THEN** `stores.Reconstruct` reports zero `ChainBreak` entries

#### Scenario: Redis EventLog supports erasure and run-scoped expiry
ID: `stores.redis-event-erasure-and-expiry`
- **WHEN** `EraseRuns` removes selected runs from `adapter/redis.EventLog`
- **THEN** their streams and expiry entries disappear together. Other runs remain readable
- **WHEN** `ExpireRuns` applies a cutoff to selected runs during concurrent appends
- **THEN** only events strictly before the cutoff expire. Later events and events at the cutoff remain readable and indexed
- **AND** an empty window preserves sequence counters and compaction fingerprints. A cursor below the next sequence returns an error wrapping `ErrStaleCursor`
