# Proposal

## Why

`NewNativeConversationWithTools` appends request tools without repeating build-time taint admission. A default AG-UI frontend tool can complete the trifecta after `Build`.

AG-UI attaches one configured principal to every run. Its contract does not identify the host's authentication and authorization duties. The adapter does not resolve a different principal for each request.

Memory and PostgreSQL checkpoint consumption errors include the supplied resume token. Error strings can reach logs and callers.

PostgreSQL session cursors identify stored snapshots. The server checks their owner, filters and expiry. Their ordinal is a client-supplied position, not an integrity-protected claim.

## What Changes

- Apply the build trifecta rule to the combined effective tool set before returning a per-request conversation. Preserve the existing refusal type and policy behavior.
- Specify the AG-UI host boundary for every SSE and WebSocket route. One server instance uses one configured principal, so the host must authorize each request for that principal and the requested resources.
- Omit token material from checkpoint error messages. Preserve sentinel chains without wrapping errors that contain token material.
- Preserve the PostgreSQL cursor format and snapshot semantics. Document the untrusted ordinal and verify existing cursors, owner checks, filter checks and expiry.
- Record the decisions in an ADR and update the affected package and operator documentation.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `taint`: admit request tools against the combined set.
- `agui`: state the host identity and authorization boundary.
- `suspension`: prohibit token fragments in checkpoint errors.

## Impact

Core conversation admission, memory and PostgreSQL checkpoint stores, AG-UI documentation, scenario bindings and the changelog change. Existing PostgreSQL cursor encodings and frozen membership remain valid. Previously admitted request-tool combinations can now fail with `types.ErrTaintTrifecta`.
