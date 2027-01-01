# Feature flags

Capability: `flags` · Spec v1.0 baseline (restructured from gohan-spec v0.13; ADR-0078 and ADR-0079 own the flags contract) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `flags` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.8c Flags

```go
type FlagContext struct {
	Tenant  string
	Subject string
	Session string
	Flow    string
}

type Flags interface {
	Bool(ctx context.Context, key string, def bool, fc FlagContext) (bool, Freshness, error)
	String(ctx context.Context, key string, def string, fc FlagContext) (string, Freshness, error)
	Int(ctx context.Context, key string, def int64, fc FlagContext) (int64, Freshness, error)
}

type Freshness struct {
	EvaluatedAt time.Time
	FromDefault bool
}

type FlagSnapshot map[string]any
```

Two flag classes, declared in wiring:

- **Frozen** (rollout, variant, tenant enablement): evaluated once at run start with the session hash as targeting key (sticky variants), snapshotted into `RunInfo.Flags`, the checkpoint `State` and the run-start audit record, and asserted on `Replay` (`ErrFlagDrift` if the snapshot cannot be honoured). Consumers are existing seams: `Router` (profile choice), `ToolFilter`, `PromptRef.Label`, `RunLimits` overrides, chain step `Applies`.
- **Live** (`KillSwitch` kind): re-evaluated before every model call and every non-`ReadOnly` tool call, including on resume after approval; can only reduce — disable a tool, force `Ask`, block a flow. An approval cannot override a live deny; flags never grant scopes or effects.

Freshness: each live evaluation carries `EvaluatedAt` and `FromDefault`. If `now - EvaluatedAt > FreshnessLimit` or `FromDefault` is true, the next effect suspends with `AwaitingControl` (ADR-0079) until fresh state arrives or `MaxControlWait` elapses, after which the effect is denied. `std/flags` ships a static/env provider, the snapshot logic and the freshness watcher; `adapter/openfeature` bridges the OpenFeature Go SDK (provider-agnostic: GO Feature Flag, flagd, LaunchDarkly, …) and exposes provider freshness rather than the SDK's silent defaults.


## Requirements

### Requirement: Frozen and live flags

The implementation MUST treat flags in two classes. Frozen flags MUST be evaluated once at run start with the session hash as the targeting key, MUST be written to `RunInfo.Flags`, the checkpoint `State` and the run-start audit record, and MUST be read from that snapshot for every evaluation inside the run, so a later provider change cannot alter a live run.

#### Scenario: frozen snapshot
ID: `flags.frozen-snapshot`
- WHEN a run starts with rollout flag `assist_v2 = "b"`
- THEN `RunInfo.Flags` and the checkpoint carry the value and every evaluation within the run returns it, even if the provider changes

### Requirement: Frozen snapshot carrier and replay

The frozen carrier MUST be `runtime.FlagSnapshot` (`map[string]any`): `RunInfo.Flags` and the checkpoint `State.Flags` both hold that type, so the checkpoint shape is unchanged. `Replay` MUST assert the recorded snapshot and MUST return `ErrFlagDrift` before any model call when the snapshot cannot be honoured.

#### Scenario: replay asserts snapshot
ID: `flags.replay-asserts-snapshot`
- WHEN `Replay` resumes a run whose frozen snapshot cannot be honoured by the current provider
- THEN `ErrFlagDrift` is returned before any model call

### Requirement: Live flag re-evaluation points

Live flags MUST be re-evaluated before every model call and every non-`ReadOnly` tool call, including on resume after approval. The tool-call half MUST be applied in the permission gate's live-control position, after the hard scope deny and before the taint hook, as an action that can allow, force `Ask` or deny; the model-call half MUST be applied by a model-chain step that runs before the call is issued.

#### Scenario: default is not fresh
ID: `flags.from-default-suspends`
- WHEN a live kill-switch evaluation returns `FromDefault: true` before a `SideEffect` tool call
- THEN the run suspends with `AwaitingControl`

### Requirement: Live flag limits

A live flag can only disable a tool, force `Ask` or block a flow and can never widen a hard block, a taint deny or a registered capability. An approval MUST NOT override a live deny.

#### Scenario: flags never widen
ID: `flags.never-widen`
- WHEN a live flag would enable a tool that wiring did not register or raise an effect
- THEN nothing changes; flags can only disable, force `Ask` or block

### Requirement: Live evaluation freshness

A live evaluation MUST carry `EvaluatedAt` and `FromDefault`. When `now - EvaluatedAt > FreshnessLimit` or `FromDefault` is true, the next effect MUST suspend with `AwaitingControl`; the suspension MUST resume through the empty wake, and when no fresh state arrives within `MaxControlWait` the effect MUST be denied and the run MUST continue with a `Failed(Permanent)` tool result.

#### Scenario: stale then denied
ID: `flags.stale-then-deny`
- WHEN a live evaluation is older than `FreshnessLimit` and no fresh state arrives within `MaxControlWait`
- THEN the effect is denied and the run continues with a `Failed(Permanent)` tool result

### Requirement: OpenFeature ERROR and empty reasons return the default

Under an `ERROR` or empty evaluation reason the adapter MUST return the caller default with `FromDefault` set and a zero `EvaluatedAt`.

#### Scenario: error reason returns default
ID: `flags.error-reason-returns-default`
- **WHEN** the provider returns an evaluation with reason `ERROR`
- **THEN** `evaluate` returns the caller default, marks it defaulted and reports a zero evaluation time

#### Scenario: empty reason returns default
ID: `flags.empty-reason-returns-default`
- **WHEN** the provider returns an evaluation with an empty reason
- **THEN** `evaluate` returns the caller default, marks it defaulted and reports a zero evaluation time

### Requirement: OpenFeature flags bridge

`adapter/openfeature` MUST implement `types.Flags` over `github.com/open-feature/go-sdk v1.20.0`. `FromDefault` MUST derive from the evaluation reason and never from value equality. `EvaluatedAt` MUST be the instant the adapter observed a successful evaluation, and MUST be the zero time when the evaluation errored or fell back. The SDK exposes no evaluation instant, so the adapter MUST NOT present its stamp as provider-supplied. Tests MUST use the SDK memory provider.

#### Scenario: provider freshness follows evaluation details
ID: `flags.openfeature-freshness`
- WHEN the provider returns detailed evaluations for `Bool`, `String` and `Int`
- THEN `FromDefault` reflects the provider reason
- THEN `EvaluatedAt` is the adapter's observation instant
- WHEN a provider evaluates a flag to the same value as the supplied default
- THEN the adapter classifies it by the evaluation reason, not by value equality
- WHEN the evaluation reason identifies a provider-evaluated default
- THEN the adapter reports its observation instant with `FromDefault` true and does not treat the value as a missing evaluation

### Requirement: OpenFeature provider outage

An outage MUST NOT replace an existing frozen run snapshot. Replay MUST return `ErrFlagDrift` before any model call when the recorded snapshot cannot be honoured. A defaulted or stale live emergency evaluation MUST suspend the next effect with `AwaitingControl`. Fresh state MUST resume through the empty wake. If fresh state does not arrive within `MaxControlWait`, the effect MUST be denied and the run MUST continue with a `Failed(Permanent)` tool result.

#### Scenario: SDK fallback suspends live control
ID: `flags.openfeature-default-suspends`
- WHEN an unavailable provider causes the SDK to return a fallback for a live kill switch before a `SideEffect` tool call
- THEN the adapter marks the fallback as defaulted, sets `EvaluatedAt` to the zero time and fabricates no successful evaluation instant
- THEN the next effect suspends with `AwaitingControl`
- WHEN fresh state arrives within `MaxControlWait`
- THEN the suspension resumes through the empty wake
- WHEN no fresh state arrives within `MaxControlWait`
- THEN the effect is denied and the run continues with a `Failed(Permanent)` tool result

### Requirement: Unfenced Flags port and FlagSnapshot type parity

`Flags` MUST be declared outside any `(illustrative)` code fence so `just spec-types` verifies its method set. `FlagSnapshot` MUST match `runtime.FlagSnapshot` (`map[string]any`).

#### Scenario: FlagSnapshot matches runtime carrier
ID: `flags.snapshot-type-parity`
- **WHEN** `just spec-types` checks `openspec/specs/flags/spec.md` against `core/runtime/runtime.go`
- **THEN** `Flags` matches its shipped method set and `FlagSnapshot` is `map[string]any`
