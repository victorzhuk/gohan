# Proposal

## Why

The six-lens review of `v0.4.1..v0.4.2` confirmed findings F01–F37 in the released tree. Fix them before cutting the next root release and the delayed adapter patches.

## What Changes

- B1: Make subject erasure retry-safe. Cover archived sessions, fail closed for unerasable grants, and count removed grants.
- B2: Enforce human control during resume. Order takeover preflight, audit, and effects, and align memory and PostgreSQL scope checks.
- B3: Bound skill resource reads, stream hashing, and check pinned hashes at load.
- B4: Cap streamed provider arguments, estimate usage without retaining text, and document redirect ownership.
- B5: Close sandbox egress gaps across address families and bound Docker rule installation and host lookups.
- B6: Fix runtime tool-call folding, ADK-Go probes, AG-UI delivery bounds, Eino history, and CEL budgets. Cover MCP numeric equality.
- B7: Preserve exact-SHA CI, select prior reachable API baselines, and verify the current CI attempt under explicit release step deadlines.
- B8: Align specs, scenario bindings, ADRs, and migration notes with the corrected contracts.
- Cut root `v0.4.3` after exact-SHA master CI passes.
- Publish `v0.1.1` for ADK-Go, AG-UI, Anthropic, CEL, Docker, Eino, MCP, and OpenAI on the same commit, then record public proxy and consumer evidence.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

`flow`, `messages`, `skills`, `model`, `redaction`, `permission`, `runtime`, `agui`, `languages`, and `sandbox`.

Spec edits land directly with their ADRs.

## Impact

The fixes span the root module, adapter modules, CI, and release tooling. PostgreSQL and E2B receive fixes without new tags. PostgreSQL adds the erasure record in migration 00011 and moves the staged history retirement to 00012. OpenAI and Anthropic pin root `v0.4.2`; the other six patched adapters retain `v0.4.1`.
