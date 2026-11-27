# Repair repository documentation

## Why

Entry docs contain a construction example that fails, stale publication details and an incomplete package map. The tracked tree also contains a superseded monolith copy, a stray `yield` file and an empty resume-validation file.

## What Changes

- Replace the architecture construction snippet with `examples/quickstart/main.go`.
- Separate dated publication and retired tags from current guidance in overview and compatibility docs.
- Distinguish adapter verifier status, manifest pins and verifier-required release identities.
- Describe the pinned adk-go v2 adapter and shipped replay fallback in `docs/design/adapters.md`.
- Make `Taskfile.yml` authoritative for command inventory and fix stated coverage.
- Document default single and approved multiple scenario owners in `CONTEXT.md`.
- State the root Go 1.27.1 and stdlib-only baseline and fix the obsolete section link.
- State retry appends in overview principle 11.
- Complete the architecture package map.
- Remove tracked `yield` and the superseded `docs/gohan-spec.md` copy. Correct broken live references.
- Verify packet 32's `core/resume_validation.go` removal without repeating it. Retain its tests and valid historical references.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. Repository docs and approved file cleanup only.

## Impact

No spec delta or ADR. Land after packets 34 and 35. Preserve the archived monolith, valid historical references and resume-validation tests.
