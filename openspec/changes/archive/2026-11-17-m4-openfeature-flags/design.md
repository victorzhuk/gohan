# Design

## Context

The flags contract separates frozen rollout values from live emergency controls. Frozen values stay in the run snapshot. Live controls must suspend effects when their evaluation is stale or defaulted. The existing `types.Flags` port returns a value, `types.Freshness` and an error for each supported type.

## Goals

- Bridge OpenFeature evaluations to the existing flags port without changing `core` or `std`.
- Preserve the distinction between a provider evaluation and an SDK fallback.
- Preserve the frozen snapshot and live-control rules during a provider outage.

## Decisions

The adapter implements `Bool`, `String` and `Int` through the SDK's detailed evaluations. The provider supplies the evaluation reason; the adapter stamps `EvaluatedAt` from its own clock at the instant the evaluation returns, and only for a successful evaluation. `FromDefault` derives from the reason, never from value equality: `DEFAULT` and `STATIC` are provider-evaluated defaults, `ERROR` is a fallback, and a targeting or split match is not a default. The flags spec suspends live control on `FromDefault` either way, so a provider-evaluated default still suspends. A value equal to the supplied default is not, by itself, evidence of a fallback. A provider-evaluated default remains a default when its reason identifies it as such. A missing evaluation is not a fresh evaluation: an SDK fallback is marked `FromDefault`, carries a zero `EvaluatedAt`, and must not be presented as a successful evaluation instant.

An outage after a frozen snapshot exists does not replace the snapshot. Replay still returns `ErrFlagDrift` before a model call if the snapshot cannot be honoured. An outage that produces a defaulted or stale live evaluation suspends the next effect with `AwaitingControl`. Fresh state permits the existing empty-wake path. If fresh state does not arrive within `MaxControlWait`, the effect is denied with a `Failed(Permanent)` tool result.

Proposed scenarios:

- `flags.openfeature-freshness`: WHEN a provider evaluates a flag, including a value equal to the caller's default, THEN the adapter stamps the instant from its own clock and takes the reason from the provider, rather than comparing values.
- `flags.openfeature-default-suspends`: WHEN an unavailable provider returns an SDK fallback for a live kill switch, THEN the fallback is not treated as fresh and the next effect suspends with `AwaitingControl`.

## Frozen contracts

**6. OpenFeature (`m4-openfeature-flags`).**

`adapter/openfeature` implements `types.Flags` over `github.com/open-feature/go-sdk v1.20.0`. The SDK's `ProviderResolutionDetail` carries `Reason`, `Variant` and `FlagMetadata` and no evaluation instant, so `FromDefault` comes from the reason and `EvaluatedAt` is the adapter's observation instant for a successful evaluation and the zero time otherwise (`openspec/specs/flags/spec.md:44`). Tests use the SDK memory provider. No `core` or `std` change.

The port signatures and fields remain those in `core/types/flags.go`. Frozen flags remain snapshotted for the run. Live flags retain the freshness and wait rules in `openspec/specs/flags/spec.md:39-44,85-92`. No port method changes.

## Risks

- The adapter's clock, not the provider's, defines staleness: a slow provider makes a fresh stamp describe an old value, so the reason is the only provider truth. A fallback must not appear as a fresh allow.
- An outage can delay an effect until fresh state arrives or the control wait expires.

## Migration Plan

Add the adapter without changing existing flag providers. Register the proposed scenarios and sync the flags delta at admission. Existing users can retain their current provider.
