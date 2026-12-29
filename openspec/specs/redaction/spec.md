# Redaction, erasure and residency

Capability: `redaction` · Spec v1.4 (ADR-0220) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `redaction` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.

## Contract

### 6.8d Redaction, erasure and residency

```go
type RedactionPolicy struct {
	Detectors []Detector
	Mode      TokenMode
	Preserve  []EntityKind
}

type TokenMode int

const (
	HMACToken TokenMode = iota
	FormatPreserving
	Vaulted
)

type EntityKind string

const (
	EntityPerson EntityKind = "person"
	EntityEmail  EntityKind = "email"
	EntityPhone  EntityKind = "phone"
	EntityCard   EntityKind = "card"
	EntityIBAN   EntityKind = "iban"
	EntityCustom EntityKind = "custom"
)

type Entity struct {
	Kind  EntityKind
	Value string
}

type Detector interface {
	Detect(ctx context.Context, blocks []Block) ([]Span, error)
}

type Span struct {
	Block  int
	Start  int
	End    int
	Kind   EntityKind
}

type EraseReport struct {
	Sessions int
	Entries  int
	Outputs  int
	Grants   int
	Held     []string
	BlobRefs []string
	Memory   []string
}

type RedactionMap struct {
	Tenant  string
	Session string
	Entries map[string]Entity
}

type Redactor interface {
	Redact(ctx context.Context, blocks []Block, p RedactionPolicy) ([]Block, RedactionMap, error)
	Rehydrate(ctx context.Context, blocks []Block, m RedactionMap) ([]Block, error)
}

type RedactionMaps interface {
	Put(ctx context.Context, tenant, session string, m RedactionMap) error
	Get(ctx context.Context, tenant, session string) (RedactionMap, error)
}

func (s *Stack) EraseSubject(ctx context.Context, tenant, subject string) (EraseReport, error)
```

The optional store ports use batch-scoped completion:

```go
type ErasureCompleter interface {
	CompleteErasure(ctx context.Context, tenant, subject string, sessionIDs []string) error
}

type RunErasureCompleter interface {
	CompleteRunErasure(ctx context.Context, runIDs []string) error
}

type RedactionMapBatchEraser interface {
	EraseSessions(ctx context.Context, tenant string, sessions []string) (int, error)
}
```

The built-in session logs record removed session IDs and their history blob references until the driver completes their ID-keyed erasure. The built-in run stores record each removed run ID under its session when subject erasure removes the run. PostgreSQL records the ID in the statement that removes the run. `EraseSessions` reports a recorded run ID again while its session is named. After the event log releases the IDs, the driver completes the run record with exactly the IDs that call received. If no event log is wired, the driver completes the run record without event erasure. A later captured run ID remains pending. The session log completes its record after the remaining ID-keyed stores succeed. With generation-aware ports, a stale completion cannot clear a recreated session's pending record. Otherwise the driver serializes erasure on the same Stack.

A session log that cascades subject erasure uses `SessionErasureDependent` for sessions named in `Deleted`. It uses `DeleteSessionDependents` for other removed sessions and for ordinary delete or purge. A retry receives unfinished IDs again. `BlobRefs` includes removed sessions of every kind, including archived sessions. A session log without `ErasureCompleter` keeps no session record. A run store without `RunErasureCompleter` keeps no run record. A dependent without `SessionErasureDependent` follows the ordinary cascade. A redaction-map store without `RedactionMapBatchEraser` is erased one session at a time.

The retry guarantee covers built-in PostgreSQL and memory session and run stores, including mixed pairings and registered run dependents, with an event eraser. Memory records last only for the process lifetime. Runs started after run deletion and cascade-only sessions outside `Deleted` are not covered.

Placement is fixed in the chains and the harness, not chosen by callers:
1. **Before the prompt** (assembler): user input, tool results and provider context are redacted under the flow's policy; the model sees stable pseudonyms (same entity → same token within a session, tenant-keyed via `redact.KeySource`), so it can still reason about "the customer" and "the booking".
2. **Before every store write**: `SessionLog`, `EventLog`, `OutputStore`, `Checkpoints` and `notes` receive redacted blocks; the `RedactionMap` is stored separately, tenant-keyed, with its own retention.
3. **Before telemetry content capture** (when enabled).
4. **Rehydration at egress** inside the output stage: the `Windowed` output guard already holds back a token window; rehydration runs on each released window so a pseudonym is never split across chunks. Tokens the model invents that are not in the map are dropped and counted (`gohan.redact.unknown_token`); never leaked.

Detection is layered: `std/redact` ships rules with checksums (cards, IBANs, phone, email, national ID formats); NER and LLM detectors plug in as `Decider`s. Erasure: `EraseSubject` deletes the subject's sessions, events, outputs, checkpoints, notes and note-derived records, grants and redaction maps across all stores, records `AuditErasure`, and returns a report; audit records remain (checksums only). Residency: `ModelProfile.Region`, `Region` on every store implementation, `Tenant.Residency` in `RunInfo`; `Build` fails when any reachable router target or configured store for a residency-bound tenant is outside the region; runtime routing never overrides it. An external PII proxy or vendor service is an implementation of `Redactor`, not a substitute for the placement rules.

`Redactor` and the policy it takes are declared in `core` and implemented by `std/redact`: a flow registers one through `WithRedactor`, the harness applies it at the four placements above, and `core` never imports a redaction implementation. The `RedactionMap` is persisted through `Stores.RedactionMaps` (`stores`), retained independently of checkpoints and journal entries and keyed by tenant and session, so a resumed run reads the map back before it releases output and an erasure request finds it without scanning run state. The tenant key source is the one exception: `redact.KeySource` is declared in `std/redact`, because only the redactor consumes it (ADR-0220).

## Requirements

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

### Requirement: Redaction, erasure, residency

The harness MUST apply redaction at the four fixed placements, and `EraseSubject` MUST remove every subject-owned record while reporting held sessions.

#### Scenario: erase reports held sessions
ID: `redaction.erase-reports-held`
- WHEN `EraseSubject` runs for a subject with three sessions, one under legal hold
- THEN the two others are erased, the held one is untouched and listed in `EraseReport.Held`, and the `AuditErasure` record names it as held

#### Scenario: pseudonym stable within session
ID: `redaction.pseudonym-stable-within-session`
- WHEN "Anna Petrova" appears in turn 1 and turn 4
- THEN the model receives the same token both times and stored history contains only the token

#### Scenario: stores never see raw entities
ID: `redaction.stores-never-see-raw-entities`
- WHEN a run completes
- THEN `SessionLog`, `EventLog`, `OutputStore` and checkpoints contain no detected entity; the `RedactionMap` is stored separately, tenant-keyed

#### Scenario: streaming rehydration
ID: `redaction.streaming-rehydration`
- WHEN the model's answer contains a pseudonym that spans two windows
- THEN the client receives the real value intact and never a partial token

#### Scenario: hallucinated token dropped
ID: `redaction.hallucinated-token-dropped`
- WHEN the model emits a token not present in the map
- THEN it is removed from the output and `gohan.redact.unknown_token` increments

#### Scenario: erasure
ID: `redaction.erasure`
- WHEN `EraseSubject(tenant, subject)` runs
- THEN no session, event, output, checkpoint, note or note-derived record, grant or redaction map for the subject remains; audit records remain with checksums; `AuditErasure` is appended

#### Scenario: erasure removes blobs
ID: `redaction.erase-removes-blobs`
- WHEN `EraseSubject(tenant, subject)` runs for a subject whose sessions hold blob refs
- THEN `OutputStore.Get` fails for every ref owned only by those sessions and shared refs owned by other subjects remain

#### Scenario: erasure removes memory
ID: `redaction.erase-removes-memory`
- WHEN `EraseSubject(tenant, subject)` runs for a subject with memory entries
- THEN `Stack.Memory` returns nothing for the owner and the entries are absent from the store

#### Scenario: residency enforced at build
ID: `redaction.residency-enforced-at-build`
- WHEN a residency-bound tenant's flow can route to a profile in another region
- THEN `Build` fails naming tenant, profile and regions

### Requirement: Erasure is retry-safe and complete

`EraseSubject` MUST include the subject's pending erasure records in the same batch as newly removed sessions. It MUST refuse before removal when the wired grant store cannot erase grants. It MUST report blob references from every removed session, regardless of kind or archived state. It MUST count removed grants in `EraseReport.Grants`.

#### Scenario: erasure resumes after failure
ID: `redaction.erasure-resumes-after-failure`
- WHEN `EraseSubject` fails after session removal and runs again for the subject
- THEN no run, event, checkpoint, grant or redaction map of those sessions remains and the second report counts them

#### Scenario: erasure resumes after events failure
ID: `redaction.erasure-resumes-after-events-failure`
- WHEN event erasure fails after the run store removes the erased sessions' runs and `EraseSubject` runs again for the subject
- THEN the events of every run either call removed are gone and the run store's and session log's records are clear

#### Scenario: erasure refuses unerasable grants
ID: `redaction.erasure-refuses-unerasable-grants`
- WHEN the wired grant store does not implement `GrantEraser`
- THEN `EraseSubject` fails before any session is removed

#### Scenario: erasure reports archived blobs
ID: `redaction.erasure-reports-archived-blobs`
- WHEN the subject owns an archived session holding a blob reference
- THEN `EraseReport.BlobRefs` names it

#### Scenario: erasure reports grants
ID: `redaction.erasure-reports-grants`
- WHEN the subject holds stored grants
- THEN `EraseReport.Grants` equals their number

### Requirement: Redaction failure fails closed

A Detector, Redactor or `redact.KeySource` error MUST fail the turn before unredacted content passes the redaction placement. The harness MUST NOT continue with raw entities in the prompt, stores or output.

#### Scenario: detector outage fails the turn
ID: `redaction.failure-fails-closed`
- WHEN the detector errors during input redaction
- THEN the turn fails with the redaction error and no raw content reaches the model or any store

### Requirement: Tenant redaction key source

The redaction key source MUST be owned by `github.com/victorzhuk/gohan/std/redact` and MUST provide this interface:

```go
type KeySource interface {
	Key(ctx context.Context, tenant string) ([]byte, error)
}
```

#### Scenario: Pseudonyms use the active tenant's key
ID: `redaction.tokens-use-tenant-key`
- WHEN a redactor handles the same detected value and session ID for two tenants with different configured keys
- THEN each tenant receives the token derived from its own key

### Requirement: Telemetry and evaluation export carry no raw content

Telemetry capture MUST run after redaction at its placement, and exported evaluation signals MUST carry no raw entity or injected secret.

#### Scenario: telemetry capture is redacted
ID: `redaction.telemetry-capture-redacted`
- WHEN a turn containing a detected entity is captured by telemetry
- THEN spans and events carry the redacted content only

#### Scenario: evaluation export is redacted
ID: `redaction.eval-export-redacted`
- WHEN evaluation signals for a run with detected entities and injected secrets are exported
- THEN no raw entity or injected secret value appears in the export records

### Requirement: Erasure covers notes

Subject erasure MUST delete the subject's notes and note-derived records together with the subject's other records.

#### Scenario: notes erased with the subject
ID: `redaction.erasure-covers-notes`
- WHEN a subject with stored notes is erased
- THEN no note or note-derived record for that subject remains in any store

### Requirement: Token collision is an error

Redaction SHALL refuse collisions between distinct canonical values.

#### Scenario: One token identifies distinct values
ID: `redaction.token-collision-is-error`
- WHEN redaction finds an existing token entry with a different canonical value
- THEN it returns `ErrTokenCollision` without replacing the entry
