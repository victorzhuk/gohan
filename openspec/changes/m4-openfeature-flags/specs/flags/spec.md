# flags delta

## ADDED Requirements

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
