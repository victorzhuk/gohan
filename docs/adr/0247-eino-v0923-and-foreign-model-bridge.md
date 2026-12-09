# ADR-0247: Eino v0.9.23 pin and the foreign model bridge

Status: proposed

## Decision

`adapter/eino` raises its pin from eino v0.9.1 to v0.9.23, the latest stable v0.9.x; v0.10 exists only as alpha tags. The adapter gains `NewForeignModel`, wrapping an eino `model.ToolCallingChatModel` as a governed `types.Model`: conversion at the model boundary the wrapped model exposes (`*schema.Message` in and out, not the agentic-message bridge), per-call tool binding, ordered deltas with complete `ToolUse` blocks, final-chunk usage, and error mapping of upstream deadline to `ClassTransient`, caller cancellation or deadline to propagation, and anything else to `ClassPermanent`.

The bridge records one exception to the provider-keys rule: the wrapped eino model owns its credential, so the bridge never consults `ProviderKeySource` and reports an empty `Usage.KeyID`. The exception holds because the caller constructs and credentials the eino model before the bridge exists; governance applies through the model chain above the bridge. This change's `specs/model` delta carries the amendment itself: it modifies the *Provider keys* requirement with the fixed-credential exception and its two scenarios, so ADR-0130 stays authoritative for provider adapters and the delta remains the only contract text that changes.

## Consequences

The eino adapter tracks the stable upstream line again, and the component-mixing surface covers models in both directions, as it already does for tools. Abridged foreign model behaves like any `types.Model` under retry, breaker, telemetry, cost and run limits. The plain-error mapping means provider-specific classes (rate limit, auth) surface as `ClassPermanent` until an adapter-specific wrapper refines them; refining the mapping is not a spec change. Construction accepts only `PlatformKey`. Both tenant-key modes require per-call credential selection and fail at construction.
