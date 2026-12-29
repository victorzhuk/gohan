# Identity, approval and run trees

Capability: `identity` · Spec v1.7 (ADR-0134) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `identity` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.

## Contract

### 6.4 RunInfo, Principal, Approval

```go
type Principal struct {
	Subject string
	Tenant  string
	Scopes  []string
}

type Credential struct {
	Token     string
	ExpiresAt time.Time
}

type SessionOwner struct {
	Tenant  string
	Subject string
}

var (
	ErrSessionForbidden = errors.New("gohan: principal may not access this session")
	ErrResumeInsideRun  = errors.New("gohan: resume called from inside a run")
)

type Approval struct {
	Approver Principal
	At       time.Time
}

type RunInfo struct {
	Flow         string
	SessionID    string
	RunID        string
	RootRunID    string
	ParentRunID  string
	Turn         int
	Principal    Principal
	LatencyClass LatencyClass
	CostTags     CostTags
	Residency    string
	ReleaseID    string
	Variant      string
	Mode         RunMode
	Flags        map[string]any
	Depth int
}

type CostTags struct {
	Feature     string
	Environment string
	CostCenter  string
}

func WithPrincipal(ctx context.Context, p Principal) context.Context
func WithCredential(ctx context.Context, c Credential) context.Context
func WithIdempotencyKey(ctx context.Context, key string) context.Context
func CredentialFrom(ctx context.Context) (Credential, bool)
func PrincipalFrom(ctx context.Context) (Principal, bool)
func ApprovalFrom(ctx context.Context) (Approval, bool)
func RunInfoFrom(ctx context.Context) (RunInfo, bool)
func IdempotencyKey(ctx context.Context) (string, bool)

type CredentialSource interface {
	Credentials(ctx context.Context, p Principal) (Credential, error)
}

// IdentityFieldMatcher matches argument or input field names against the
// configured identity patterns. The patterns are supplied by the caller: the
// defaults (user_id, tenant, customer_id, …) are a std policy value, so core
// keeps the mechanism and std carries the policy.
type IdentityFieldMatcher struct{ /* unexported match set */ }

func NewIdentityFieldMatcher(names ...string) *IdentityFieldMatcher
func (m *IdentityFieldMatcher) Match(name string) bool
```

Rules:

1. Only transport code calls `WithPrincipal`. Flows without a principal fail with `ErrNoPrincipal` (the sentinel declared in `flow`; `Send`, `Invoke` and `Resume` all return it per rule 8) unless built with `agent.AllowAnonymous()`. Anonymous mode permits unowned function-flow invocation only: it invents no tenant, grants no access to an owned session and bypasses no store authorization.
2. Credentials never live on `Principal`: `Credential` travels only in `ctx` (`WithCredential`, set by transport code) and is never persisted, logged or exported to spans. `Checkpoint.Originator` is a `Principal` and therefore cannot carry a token by type.
3. On resume, the originator principal is restored from the checkpoint and passed through `CredentialSource` (token exchange / on-behalf-of / service-issued) before any tool runs. The approver is available via `ApprovalFrom(ctx)` and recorded in journal and audit spans; tools never execute with approver rights.
4. A sub-flow invoked from a tool (`FlowAsTool`) inherits `RootRunID` and sets `ParentRunID`; budget, `RunLimits`, spans and `Runs` recovery are keyed by the root. Sub-flow output enters the parent as a tool result and passes the tool-result guard. Isolation, effect derivation, nested suspension, child limits and fan-out failure policy are defined by `subflows`.
5. Approval enters the system only through `Resume`; the harness sets `ResumeInput.Approver` from the verified transport principal in `ctx` and checks it against the `ApprovalPolicy` for the request's risk tier (`permission`) — `Approve()`, `Reject()`, `EditArgs()` and `ApproveScope()` take no principal. `Resume` fails with `ErrResumeInsideRun` when `ctx` carries a `RunInfo` (a tool, sub-flow, provider or decider cannot resume anything). No tool, model output, sub-flow or context provider can produce an approval; `ResumeInput` is not constructible from `ctx` inside a run.
6. **Session ownership.** `SessionLog` records `SessionOwner{Tenant, Subject}` at the first append. `Attach`, `AttachStream`, `Inspect` and `Feedback` require an actual principal, anonymous invocation included, and MAY read only the run row when needed and the session owner metadata before authorization; they admit the owner or a same-tenant principal with `session:read` (`Attach`, `AttachStream`, `Inspect`) or `session:write` (`Feedback`) and fail closed when ownership metadata is missing. `Send`, `Resume`, `Sessions`/`UpdateSession`, `SharedState`/`SetSharedState` and `evals.Import` require `PrincipalFrom(ctx)` to match the owner's tenant and either the subject or a `session:read` (read paths) / `session:write` (`Send`, `Resume`) scope; otherwise `ErrSessionForbidden` is returned before any store read. `SessionLog.Owner` (session metadata read by control and takeover paths) follows the same tenant rule and admits the owner or a session read, write or control scope — it is metadata and never grants history access. Child sessions (`subflows`) and shadow sessions (`release`) inherit the owner. `Recover` and the reaper are harness-internal and exempt.
7. Tool code reads identity from `PrincipalFrom(ctx)` only. `NewTool` accepts `ExcludeFields(names...)` to keep identity-like fields out of the schema, and `Build` warns when a tool schema contains fields matching a configurable identity pattern (`user_id`, `tenant`, `customer_id`, …).
8. **Context values.** Identity values carried in `ctx` (`Principal`, `Credential`, `Approval`, `RunInfo`, idempotency key, shared state) are distinct from internal harness execution state (such as `chains.LimitsState`, `chains.RunLimits`, attempt tracking, and routing/admission context). The exported identity setters (`WithPrincipal`, `WithCredential`, `WithIdempotencyKey`, `WithRunInfo`, `WithToolUse`, `WithApproval`) are supported extension points for trusted in-process callers (transport, harness, and targeted `std` propagation such as `std/assembly.go` cache-key assembly and `std/journal.go` key pinning); untrusted input MUST never set them, and `examples/` ships a forbidigo rule blocking raw `context.WithValue`. Authorization MUST be enforced at each protected operation rather than inferred from unexported context keys alone. Every accessor returns an `ok` and never panics; outside a run all return `ok == false`. Required values are checked once at the seam: `Send`, `Invoke` and `Resume` return `ErrNoPrincipal` before `RunStarted` and before any store access, so downstream code assumes presence. Anything else a tool or flow needs (config, clients, tenant settings) is a constructor argument captured by the tool's `fn` (`tools` *Names and identity*), never a context value.

   Propagation across ctx boundaries:

   | Boundary | `Principal` | `Credential` | `RunInfo` | Idempotency key | `Approval` |
   |---|---|---|---|---|---|
   | cancel shield (`context.WithoutCancel`) | kept | kept | kept | kept | kept |
   | `Detached` harness ctx | copied | re-issued via `CredentialSource` | copied | copied | dropped |
   | `FlowAsTool` child | inherited | inherited unless `subflows` isolation forbids | new (`ParentRunID` set) | dropped | dropped |
   | `Waker` poll / resume on another pod | restored from checkpoint | re-issued via `CredentialSource` | restored | restored | set by `Resume` |
   | `sandbox` process | none | none (secrets via `SecretResolver` only) | none | none | none |

### Identity values under the cancel shield

The cancel shield MUST preserve the identity values: a `SideEffect` tool running under `context.WithoutCancel` MUST observe the run's `Principal`, `Credential` and `RunInfo` unchanged.

### Detached credentials

A `Detached` run MUST re-issue its credential through `CredentialSource` for the copied principal, and MUST NOT reuse the caller's `Credential`; the fresh token stays in `ctx` and is never logged, emitted or persisted.

### Sandbox credentials

The harness `Credential` MUST NOT be exported into a sandbox workspace under any policy: no process environment entry and no mounted file carries its value or any value derived from it. A workspace receives credentials only through a `SecretRef` the operator put in `SandboxPolicy.Secrets`, resolved for the run originator through the `SecretResolver` port and injected through `Workspace.SetEnv`.

## Requirements

### Requirement: Dedicated cross-subject erasure scope

Cross-subject `EraseSubject` MUST require the dedicated `types.ScopeSessionErase` scope (within the subject's tenant). Same-tenant `ScopeSessionRead` MUST NOT authorize destructive erasure of another subject's data. Owner self-erasure within the matching tenant remains permitted.

```go
const ScopeSessionErase = "session:erase"
```

#### Scenario: Cross-subject erasure rejects read scope and accepts erase scope
ID: `identity.erase-requires-dedicated-scope`
- **WHEN** a non-owner principal in the same tenant calls `EraseSubject` with only `ScopeSessionRead`
- **THEN** the call fails with `ErrSessionForbidden` and deletes nothing
- **WHEN** a non-owner principal in the same tenant calls `EraseSubject` with `ScopeSessionErase`
- **THEN** the erasure proceeds if all other preconditions hold
- **WHEN** a caller with `ScopeSessionErase` targets a different tenant
- **THEN** the request fails before any deletion

### Requirement: Identity

`RunInfo` MUST carry the run's frozen flag values in a `Flags` field of type `runtime.FlagSnapshot` so an in-run reader sees them from `ctx` (the `flags` *Frozen and live flags* requirement); `RunInfoFrom` MUST return them unchanged. The per-tenant notice destination (`streams` *Run notices*) MUST key on the notice's own tenant: `Endpoint` MUST be resolved with `notice.Tenant`, and a delivery MUST NOT consult, fall back to, or default to another tenant's URL or secret.

#### Scenario: no principal
ID: `identity.no-principal`
- WHEN a flow without `AllowAnonymous` is invoked without a principal
- THEN `ErrNoPrincipal`

#### Scenario: tenant for provider key from ctx
ID: `identity.tenant-for-key-from-ctx`
- WHEN the model passes `tenant` in tool arguments or a flow input while the principal's tenant is `t1`
- THEN the provider key is selected for `t1` and no other tenant's key is reachable

#### Scenario: steer is owner-checked and root-only
ID: `identity.steer-root-only`
- WHEN a principal of another tenant calls `Steer`, or the owner steers a `FlowAsTool` child's session id
- THEN the first returns `ErrSessionForbidden` and the second `ErrRunNotActive`; only the root run's history receives steers

#### Scenario: notice endpoint per tenant
ID: `identity.notice-endpoint-per-tenant`
- WHEN tenants `t1` and `t2` finish runs and `Endpoint` returns a different URL and secret for each
- THEN each notice goes only to its tenant's URL, signed with that tenant's secret, and a tenant without an endpoint receives nothing

#### Scenario: hold requires scope
ID: `identity.hold-requires-scope`
- WHEN the session owner without `session:hold` calls `UpdateSession(Hold: "case-42")`
- THEN `ErrSessionForbidden` is returned and no `hold_set` audit record is written

#### Scenario: session listing owner-checked
ID: `identity.sessions-owner-checked`
- WHEN a principal without `session:read` lists sessions with a query naming another subject
- THEN the listing is scoped to the principal's own subject and nothing of the other subject is returned

#### Scenario: no principal fails at the seam
ID: `identity.no-principal-at-seam`
- WHEN `Send` is called without a principal on a flow without `AllowAnonymous`
- THEN `ErrNoPrincipal` is returned before `RunStarted` is emitted and before any `Runs` or `SessionLog` access

#### Scenario: model cannot set identity
ID: `identity.model-cannot-set-identity`
- WHEN the model passes `user_id` in tool args for a tool built with `NewTool`
- THEN `user_id` is absent from the schema (`ExcludeFields`), the arg is ignored, and the tool acts on `PrincipalFrom(ctx)`

#### Scenario: credentials on resume
ID: `identity.credentials-on-resume`
- WHEN a run resumes after the original token expired
- THEN `CredentialSource.Credentials` is called for the originator before the tool executes

#### Scenario: token never exported
ID: `identity.token-never-exported`
- WHEN content capture is enabled
- THEN no span, log or metric contains the `Credential` token

### Requirement: HTTP transport authentication

`httpapi.NewHandler` MUST panic without an `Authenticator`. Authenticate before routing every request. Set the verified `Principal` and `Credential` in context; `Stack` checks scopes. Explicit authenticator infrastructure failures MUST return a fixed 503 without exposing the cause. Other auth errors and principals missing subject or tenant MUST return `401 gohan.no_principal`. Neither failure path may call `Stack` or serve an anonymous principal.

#### Scenario: HTTP authenticator required
ID: `identity.http-authenticator-required`
- WHEN `httpapi.NewHandler` is built without an `Authenticator`, or the authenticator returns an unclassified error for a request
- THEN construction panics in the first case and the request answers `401 gohan.no_principal` in the second, and no `Stack` method runs

#### Scenario: HTTP authenticator infrastructure failure
ID: `identity.http-auth-infrastructure-error`
- WHEN the authenticator returns an explicitly classified infrastructure error
- THEN the request receives a fixed 503 problem without the underlying error and no `Stack` method runs

### Requirement: Session ownership and resume boundaries

The opening tenant owns the session. Attach, inspect and feedback MAY read only the run row when needed and owner metadata before authorization. Other operations retain their no-read guarantees. Same-tenant nonowners MAY inspect or attach with `session:read`, or submit feedback with `session:write`. Tools MUST NOT consume their run's pending resume token. The approver MUST be the transport principal, with no override API. Credentials MUST NOT enter checkpoints, audit records or spans.

#### Scenario: cross-tenant send forbidden
ID: `identity.session-forbidden-cross-tenant`
- WHEN a principal of tenant B calls `Send` on a session owned by tenant A
- THEN `ErrSessionForbidden` is returned and no store is read

#### Scenario: read scope allows inspect
ID: `identity.session-scope-read`
- WHEN a principal of the owner's tenant with scope `session:read` but a different subject calls `Inspect`
- THEN it succeeds; without the scope it fails with `ErrSessionForbidden`

#### Scenario: resume inside run refused
ID: `identity.resume-inside-run-refused`
- WHEN a tool running inside a run calls `flow.Resume` with the run's own pending token
- THEN `ErrResumeInsideRun` is returned and the token is not consumed

#### Scenario: approver from transport only
ID: `identity.approver-from-transport-only`
- WHEN transport code calls `Resume(ctx, token, Approve())` with principal `op-7` in `ctx`
- THEN the journal and audit record `Approver: op-7`; there is no API to pass a different approver

#### Scenario: credential not on principal
ID: `identity.credential-not-on-principal`
- WHEN a checkpoint, audit record or span is written for a run whose ctx carries a `Credential`
- THEN none of them contains the token, and `Principal` has no field that could hold it

### Requirement: Context values

The idempotency key is transport-only: it orders retries of one logical call and MUST NOT become run identity. It MUST NOT enter `RunInfo`, and a sub-flow invoked through `FlowAsTool` MUST NOT inherit the caller's key or approval - the child observes `IdempotencyKey` and `ApprovalFrom` as `ok == false`.

#### Scenario: accessors outside a run
ID: `identity.accessor-outside-run`
- WHEN `PrincipalFrom`, `CredentialFrom`, `ApprovalFrom`, `RunInfoFrom`, `IdempotencyKey` and `SharedState` are called on `context.Background()`
- THEN each returns `ok == false` and zero values without panicking

#### Scenario: values survive the cancel shield
ID: `identity.values-survive-shield`
- WHEN a `SideEffect` tool runs under the cancel shield after the caller's ctx is cancelled
- THEN `PrincipalFrom`, `CredentialFrom` and `RunInfoFrom` still return the run's values inside the tool

#### Scenario: detached run re-issues credential
ID: `identity.detached-reissues-credential`
- WHEN a `Detached` flow is started with a `Credential` in the caller's ctx
- THEN the harness ctx carries the caller's `Principal` and `RunInfo`, `CredentialSource.Credentials` is called for the principal, and the caller's `Credential` value is not reused

#### Scenario: credential not in sandbox
ID: `identity.credential-not-in-sandbox`
- WHEN a `sandbox` tool set executes a command while a `Credential` is present in the run ctx
- THEN the process environment and mounted files contain no value derived from the `Credential`

#### Scenario: idempotency key set by transport only
ID: `identity.idempotency-key-transport-only`
- WHEN a tool calls `WithIdempotencyKey` on its own ctx and invokes a sub-flow
- THEN `task lint` fails on the depguard rule and, at runtime, the sub-flow's `IdempotencyKey` returns `ok == false`

### Requirement: Run trees

A sub-flow tree shares its root's run budget: cumulative cost across the hub and its sub-flows MUST be charged against the hub's limit, and the hub MUST abort when the limit is exceeded. `Recover` MUST reclaim a stale tree at its root and replay it, with the tree's spans nesting under the root `invoke_agent` span.

#### Scenario: tree budget
ID: `identity.tree-budget`
- WHEN a hub flow invokes three sub-flows via `FlowAsTool` and `MaxCost` is set on the hub
- THEN cumulative cost across all four runs is charged against the one limit and the hub aborts when it is exceeded

#### Scenario: nested spans and recovery
ID: `identity.nested-spans-and-recovery`
- WHEN a sub-flow run is stale after a crash
- THEN `Recover` reclaims the root and replays the tree; spans nest under the root `invoke_agent`

### Requirement: Detached reissue timing and run-ID stability

For a `Detached` run, the harness MUST re-issue the credential through
`CredentialSource` before the first effect executes, and it MUST call the
source exactly once for the run. The run's ID MUST stay stable and MUST be
discoverable for the whole run lifetime, so a caller can capture the ID
before the run reaches a terminal state. A test harness MUST capture the
run ID before it releases any run gate and MUST NOT widen a timeout to
observe it.

#### Scenario: reissue precedes the first effect
ID: `identity.detached-reissue-before-first-effect`
- WHEN a `Detached` run starts and a `CredentialSource` is configured
- THEN the source is called once before the first model step and the fresh credential is visible on that step

#### Scenario: run id is captured before the gate opens
ID: `identity.detached-run-id-captured-before-gate`
- WHEN a detached-run test needs the run ID
- THEN it reads the ID through the handle before it closes the runtime gate, and no timeout is widened

#### Scenario: no credential reuse on detach
ID: `identity.detached-no-credential-reuse`
- WHEN a `Detached` flow starts with a stale `Credential` in the caller's context
- THEN the run observes the freshly issued token and never the caller's token

### Requirement: Identity exclusions apply during argument decoding

An identity field excluded from a tool's declared schema MUST also be excluded when supplied arguments are decoded for execution. The exclusion MUST follow the same nested-field and JSON-name rules as schema derivation. Transport principal identity MUST remain authoritative.

#### Scenario: Excluded identity is supplied through the public tool path
ID: `identity.excluded-arguments-not-decoded`
- WHEN a model supplies an excluded identity field to a typed tool
- THEN the callback receives the field's zero value and the verified transport principal remains unchanged

#### Scenario: Identity is supplied inside a nested argument
ID: `identity.nested-excluded-arguments-not-decoded`
- WHEN an excluded identity name appears in a nested field represented by the derived schema
- THEN the callback receives no model-supplied value for that field

### Requirement: Anonymous mode bypasses no authorization

`AllowAnonymous` MUST bypass only the principal-presence check; every store authorization, owner check and scope check MUST still run.

#### Scenario: anonymous bypasses no authorization
ID: `identity.anonymous-bypasses-no-authorization`
- WHEN an anonymous run attempts to read another owner's session
- THEN the store owner check refuses with `ErrSessionForbidden` and no session content is disclosed

### Requirement: Attach requires session read ownership

`Attach`, `AttachStream` and `Inspect` SHALL require an actual principal, including under anonymous invocation. They SHALL admit the session owner or a same-tenant principal with `session:read`. Missing ownership metadata SHALL fail closed. Admission MAY read only the run row and session owner metadata before authorization. It SHALL precede event subscription and payload reads.

#### Scenario: Attachment admission and replay
ID: `identity.attach-requires-session-read`
- WHEN an owner or same-tenant principal with `session:read` attaches to a run
- THEN both attach surfaces preserve cursor order and terminal behavior, forward one read error and stop, and honor early consumer termination
- WHEN the principal is absent, cross-tenant or a same-tenant nonowner without the scope
- THEN attachment returns `ErrNoPrincipal` or `ErrSessionForbidden` before subscription or event reads
- WHEN required wiring or session ID is missing, or a run or owner lookup fails
- THEN attachment fails closed without reading an event payload

### Requirement: Feedback requires session write ownership

`Stack.Feedback` SHALL require a principal and admit the owner or a same-tenant principal with `session:write`. Admission MAY read only owner metadata and the supplied run row. Store ownership checks SHALL remain. Configured audit SHALL record the authorized session and caller tenant.

PostgreSQL `SessionLog.Owner` SHALL match Memory's metadata-only owner, read, write and control admission. It SHALL NOT use `Meta` or read history. Public operations SHALL enforce their required scope.

#### Scenario: Feedback admission
ID: `identity.feedback-requires-owner`
- WHEN an owner or same-tenant principal with `session:write` submits feedback
- THEN feedback is stored, and configured audit identifies the authorized session and caller tenant
- WHEN the principal is absent, cross-tenant or a same-tenant nonowner lacks `session:write`
- THEN feedback fails before storage, audit, event publication or telemetry
- WHEN required wiring or session ID is missing, or a run or owner lookup fails
- THEN feedback fails before storage, audit, event publication or telemetry

### Requirement: Approval record ownership and context trust boundary

`types.Approval` MUST expose only the approver and timestamp, matching `core/types/identity.go`; approval verdict and grant duration live on `stores.ResumeInput`. The context contract MUST distinguish internal execution state (`chains.LimitsState`, attempt tracking) from identity values, state which setters are supported extension points for trusted in-process callers, and state that authorization is enforced at each protected operation rather than inferred from unexported context keys alone.

#### Scenario: Approval shape and context model match implementation
ID: `identity.approval-and-context-parity`
- **WHEN** `openspec/specs/identity/spec.md` is checked against `core/types/identity.go` and `core/stores/checkpoint.go`
- **THEN** `types.Approval` omits `Verdict`, `stores.ResumeInput` owns `Verdict` and `ScopeTTL`, and trusted in-process setters are documented separately from untrusted input
