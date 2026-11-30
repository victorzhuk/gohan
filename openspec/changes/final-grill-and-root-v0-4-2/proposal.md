# Proposal

## Why

The final review of `6a4d5df` found gaps in takeover, erasure, input bounds, adapter behavior, and release verification. Close the accepted findings before cutting the next root and adapter patches.

## What Changes

- Require the session control seam before takeover has any effect. Implement the seam in PostgreSQL. Erase in-memory approval grants with the subject's sessions.
- **BREAKING:** Refuse tool arguments above 1 MiB and filesystem skills above the per-file caps.
- Fix Docker limits and resolver policy, E2B egress, ADK streaming and audit, Eino history, CEL deadlines, OpenAI redirects, MCP number validation, and AG-UI WebSocket writes.
- Compare against prior stable tags, preserve exact-SHA CI runs, bound CI and race jobs, and check deferred scenario ledger drift.
- Publish root `v0.4.2` and patches for OpenAI, AG-UI, Docker, ADK-Go, Eino, CEL, and MCP. Record release and consumer evidence.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `flow`: List `Attach` and require both control ports before takeover effects.
- `tools`: Cap arguments before validation and execution.
- `skills`: Cap manifest and resource reads.

Spec edits land directly with their ADRs.

## Impact

Changes affect the root, nine adapter modules, CI, and release tooling. PostgreSQL and E2B receive fixes without a publication. This change records findings that require a separate design decision.
