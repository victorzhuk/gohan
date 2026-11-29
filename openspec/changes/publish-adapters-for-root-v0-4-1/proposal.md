# Publish adapters for root v0.4.1

## Why

The published root can be installed on its own, but the adapter pins and release evidence do not support using the stack on root v0.4.x. Workspace builds can hide this mismatch.

## What Changes

- Qualify 16 adapter modules against published root v0.4.1 with `GOWORK=off`. Keep `e2b` blocked on live credentials and transport.
- Separate verifier fixtures from production inventory. Provision the Docker fixture in isolated verification and release CI.
- Publish only qualified modules. Prove each tag from the public Go proxy with no replacements and record withheld modules with their reasons.
- Reconcile release and migration docs with observed publication evidence.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. No spec delta.

## Impact

Affects adapter modules, release verification, hosted CI and adoption docs. Depends on a passing public root v0.4.1 consumer proof. Does not change the README production-readiness notice.
