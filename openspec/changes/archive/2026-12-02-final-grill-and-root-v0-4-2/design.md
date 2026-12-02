# Design

## Decisions

- Check both session control ports before lookup, cancellation, token expiry, or writes. Reuse the store lease constant for direct resume.
- Keep `GrantStore` frozen. Add an optional session-scoped erasure port and implement it in the memory grant store.
- Refuse tool arguments above 1 MiB before schema validation. Read at most 1 MiB plus one byte per skill manifest and 64 MiB plus one byte per resource.
- Keep each adapter fix at the affected boundary. Preserve explicit redirect policies and distinguish caller cancellation from a CEL budget timeout.
- Choose the newest stable module tag. Exclude the current release tag during release verification. Preserve push CI runs for the exact release commit.
- Run the local floor before opening a PR. Require green PR and master CI before tagging the signed release commit.
- Publish root `v0.4.2` first. Publish OpenAI, AG-UI, Docker, ADK-Go, Eino, CEL, and MCP at `v0.1.1` on that same commit. The adapters retain their `v0.4.1` root requirement.
- Check each published version from a fresh public Go proxy consumer. Commit publication evidence separately. Do not move a published tag.

Amendment 2026-11-30: the adapter patches tag the master commit that carries the v0.4.3 review fixes instead of the v0.4.2 commit. anthropic joins the wave at v0.1.1. openai and anthropic pin root v0.4.2; the other patched adapters keep v0.4.1.

## Out of Scope

PostgreSQL and E2B publication, a dedicated erasure scope, journal erasure, graph identity and governance, multimodal Eino history, spool re-entrancy, and OpenAPI auth design.

## Verification

Run the changed package scenarios and the local release floor. Require exact-SHA hosted CI, release workflow success, and fresh consumer builds. Archive after recording the published evidence.
