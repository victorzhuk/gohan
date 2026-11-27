# Repair Provider and Store Parity

## Why

Compaction refusals lack portable sentinel matching. Provider and webhook retry parsing diverges. Anthropic usage fallback and tool-batch emission differ from the intended model contract. Provider frame readers handle SSE differently.

## What Changes

- Share compaction refusal sentinels across memory, PostgreSQL and Redis stores.
- Share retry parsing while preserving OpenAI reset-header fallback and the webhook clock.
- Align estimated token counts and metadata without replacing reported usage.
- Validate completed Anthropic calls as a batch at the terminal message decision.
- Share SSE framing in non-public `adapter/internal/sse` for OpenAI and Anthropic. Keep provider termination rules local.
- Share PostgreSQL lease renewal mechanics without moving caller guards.
- Preserve the existing checkpoint clock contract and add PostgreSQL regression coverage.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `context`: portable compaction refusal errors.
- `model`: retry metadata, usage and invalid tool batches.

The existing stores clock requirement remains unchanged. PostgreSQL receives additional regression coverage.

## Impact

ADR-0217 records the shared invariants. Existing port methods and provider-specific wire dispatch remain unchanged. The shared frame package and root symbols require a root release and adapter pin updates before standalone consumer releases.
