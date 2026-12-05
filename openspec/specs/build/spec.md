# Strategies and Build

Capability: `build` · Spec v1.6 (ADR-0134) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `build` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.12 Strategies and Build

| Strategy | Implementations |
|---|---|
| `Assembler` | `StablePrefix` (default), `AnthropicExplicitCache`, `Passthrough` |
| `StructuredOutput` | `Constrained`, `ToolSchema`, `ValidateRepair`; all run app-side validation and an optional `Validate func(Out) error` |
| `Router` | `Static`, `ByLatencyClass`, `Decider`, `Cascade` |
| `AffinityKeyStrategy` | `None`, `SessionHash`, `TenantHash` |
| `Limiter` | `std/limit` (local), `adapter/redis` (quota pools, admission) |
| `RetryPolicy` | `retry.Exponential`, `retry.RetryAfter` |
| `ContextPolicy` | projections `Truncate`, `ClearToolResults`; compactors `Summarize`, `ProviderCompact` (see `context`) |
| `ResumeStrategy` | `Replay`, `Native` |

Resolution: flow option > model profile > default derived from `Caps`.

```go
type Stores struct {
	SessionLog  SessionLog
	Checkpoints Checkpoints
	Journal     Journal
	Runs        Runs
	AuditLog    AuditLog
	EventLog    EventLog
	OutputStore OutputStore
	NotesStore  NotesStore
	Feedback    FeedbackStore
	RedactionMaps RedactionMaps
}

// (illustrative) names may change during M0; see contract tiers
type Option func(*config) error
func Build(opts ...Option) (*Stack, error)
func WithModels(models ...Model) Option
func WithStores(s Stores) Option
func WithPrompts(p PromptSet) Option
func WithToolChain(c ToolChain) Option
func WithModelChain(c ModelChain) Option
func WithCredentialSource(cs CredentialSource) Option
func WithFlags(f Flags) Option
func WithRedactor(r Redactor) Option
func WithSandbox(sb Sandbox) Option
// std presets are Options too: std.Interactive(), std.Agentic(), std.Batch()
```

Options not listed in the code block are `(illustrative)` until M0: `SequentialTools()`, `AllowDrop(kinds ...BlockKind)`, `OnStall(Detach)`, `WithStreamBuffer(n)`, `WithLimits(RunLimits)`, `WithBudget(scope, Budget)`, `WithToolPolicy(source, ToolPolicy)`, `WithPinnedManifest(path)`, `WithRouter`, `WithLimiter`, `WithRetry`, `WithGuards(stage, ...Guard)`, `WithFallback`, `WithWaker`, `WithTracerProvider`, `WithMeterProvider`, `WithRetention(RetentionPolicy)`, `WithRetentionSource`, `Ephemeral()`, `WithNotifier(Notifier)`, `WithHealthTimeout(d)`. `memory.New() Stores` bundles the memory implementations.

`Build` also computes the `ReleaseManifest` and its `ID` (`release`); `Stack.Manifest()` returns it. Validation happens in `Build` and in every flow constructor for everything knowable at build time; a value supplied per request — a dynamic `Extra` entry or a `ResponseSchema` on a profile without `Caps.Constrained` — is checked at call time and fails the call (`ClassPermanent`). Rejected combinations include: `Constrained` without `Caps.Constrained`; `AnthropicExplicitCache` on a non-Anthropic endpoint; `SessionHash` affinity without a configured affinity header; `Windowed` on a non-streaming model; `Native` resume on a backend without native checkpoints; `SideEffect` tools without idempotency acknowledgement; `Scheduled` suspension without a `Waker`; a residency-bound tenant whose configured store does not state its region, states an empty one, or states another (`redaction`). A native flow declares its static model options through `NativeSpec.ModelOptions`, and `Build` refuses an `Extra` entry whose key collides with a governed request field (`model`); an entry supplied per request is refused at call time with `ClassPermanent`. The resolved flow × profile × strategy matrix is logged once at startup.


## Requirements

### Requirement: Build validation

`Build` and every flow constructor MUST validate everything knowable at build time and fail on rejected combinations.

#### Scenario: exfil derived from egress
ID: `build.exfil-derived-from-egress`
- WHEN a tool's `EgressPolicy.Allow` lists only `*.internal.example` with `PrivateRanges: AllowPrivate`
- THEN `Capabilities.Exfil` is false; adding `api.example.com` makes it true and the trifecta check counts it

#### Scenario: blob caps
ID: `build.blob-caps`
- WHEN a flow declares `File` input and the profile's `Caps.Blobs.Formats` has no PDF entry
- THEN `Build` fails naming the block kind and the profile

#### Scenario: provider tool unsupported
ID: `build.provider-tool-unsupported`
- WHEN a flow registers `provider.CodeExec()` and the profile's `Caps.ProviderTools` has no `code_exec` entry
- THEN `Build` fails naming the tool and the profile

#### Scenario: impossible combination
ID: `build.impossible-combination`
- WHEN a flow requests `Constrained` on a profile without `Caps.Constrained`
- THEN the flow constructor returns an error naming flow, profile and strategy

#### Scenario: opaque compaction under cross-provider fallback
ID: `build.opaque-compaction-fallback`
- WHEN a flow resolves `ProviderCompact` on a profile with `Caps.Compaction == CompactionOpaqueCap` and its `Fallback` crosses providers
- THEN `Build` returns an error naming flow, profile and strategy

#### Scenario: resolved matrix
ID: `build.resolved-matrix`
- WHEN `Build` succeeds
- THEN one structured log record lists every flow × profile × strategy resolution

#### Scenario: reason first strategy removed
ID: `build.reason-first-strategy-removed`
- WHEN `Build` resolves the `StructuredOutput` strategy set and reports the resolved matrix
- THEN the declared strategies are `Constrained`, `ToolSchema` and `ValidateRepair`, the `ReasonFirst` option is absent, and `Explain` names only a strategy of those three


### Requirement: Foreign resolution preserves native registrations

Resolving foreign definitions MUST NOT remove or replace the resolved configuration of any native flow. After `Build` succeeds, `Stack` MUST return the resolved configuration of every registered native flow and every registered foreign flow, each with its resolved model, tools, chains and policies. A foreign definition registered under a name already registered native MUST fail `Build` naming the flow.

#### Scenario: native configuration survives foreign resolution
ID: `build.foreign-preserves-native`
- WHEN `Build` registers native flow `chat` and foreign flow `agent` and succeeds
- THEN the resolved configuration of both `chat` and `agent` is returned for their runs

#### Scenario: duplicate name fails closed
ID: `build.foreign-native-name-clash`
- WHEN a foreign definition is registered under a name already registered native
- THEN `Build` fails naming the flow and no run is built

