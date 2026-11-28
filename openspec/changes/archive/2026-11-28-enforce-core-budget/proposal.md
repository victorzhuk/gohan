# Enforce the core budget

## Why

Four core options contradict the defaults that `Build` seeds. The core budget lists only some exceptions, depguard leaves gaps, and exported symbols have no production consumers.

## What Changes

- Correct the four default comments in `core/build_options.go`.
- Inventory every existing core default exception and parity guard in `docs/design/architecture.md` without moving values.
- Move `types.KeySource` to `std/redact` and classify `Block` and `Event` as sealed vocabulary.
- Encode package boundaries in `.golangci.yml` and update the architecture tooling note.
- Unexport verified internal helpers while preserving platform-key validation and published deprecation periods.
- Preserve documented seams and policies on the keep list in the design.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `redaction`: key-source ownership.
- `runtime`: correct replay prose without changing the `DriveResume` signature.

## Impact

ADR-0220 records exceptions and package ownership. Changelog records v0 breaks. Land after the changes that rewire retained or deleted surfaces.
