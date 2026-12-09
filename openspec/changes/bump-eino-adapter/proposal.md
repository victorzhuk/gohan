# Proposal

## Why

`adapter/eino` pins eino v0.9.1 (`adapter/eino/go.mod`) while the latest stable v0.9.x is v0.9.23 (`go list -m -versions github.com/cloudwego/eino`; v0.10 exists only as alphas). The downstream svc-agent service needs a current pin. The adapter also offers no bridge in the model direction: `NewForeignTool` imports an eino tool as `types.Tool` and `einoflow.ModelNode` exposes a governed model inside an eino graph, but an eino `model.ToolCallingChatModel` cannot serve as a governed `types.Model`, which svc-agent needs to run an eino-native model under the gohan chains. The backlog rows "Map multimodal messages in Eino history" and "Align Eino live and replay tool results" record open eino-adapter gaps; neither blocks a patch bump: the bridge declares its fidelity against the first and refuses the block kinds it cannot map, and the second stays out of scope, with every tool result keyed to its call ID rather than reinterpreted.

## What Changes

- Raise the `adapter/eino` pin from v0.9.1 to v0.9.23 and fix any API breaks. A scratch probe on 2026-12-03 built and passed the short suite against v0.9.23 with no source edits (feasibility only; acceptance runs at implementation).
- Add `NewForeignModel` to `adapter/eino`: wrap an eino `model.ToolCallingChatModel` as a `types.Model` so it runs under the governed model chain, with message conversion at the eino `*schema.Message` model boundary, ordered deltas with per-index stream folding, complete `ToolUse` blocks, final-chunk usage with the estimated fallback, declared request-surface refusals and `ModelError` classification.
- Accept only `PlatformKey` in the foreign model constructor. The wrapped model owns a fixed credential.
- Update the note naming v0.9.1 in `docs/design/adapters.md`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `runtime`: the foreign model bridge requirement, beside the existing foreign tool and component-mixing rules.
- `model`: the Provider keys requirement, amended with the fixed-credential exception for caller-credentialed foreign models.

## Impact

`adapter/eino` is the only module touched. The pin move is a patch-level dependency update; the bridge is an additive export. No stored shape, checkpoint or migration changes. The bridge's credential ownership exception (the eino model owns its credential; the bridge never consults `ProviderKeySource`) is recorded in ADR-0247 and enters the model contract through this change's `specs/model` delta amending the Provider keys requirement. The release is gated on isolated published-dependency verification (`task adapters:verify -mod adapter/eino`) for the new pin. `task api:check` admits the growth.
