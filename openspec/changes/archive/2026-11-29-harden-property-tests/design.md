# Design

## Context

See [proposal](proposal.md). Keep the production root stdlib-only. `rapid` stays in test files. Public root v0.4.0 is the consumer baseline.

## Goals / Non-Goals

**Goals:** Bound per-number work before conversion, preserve numeric identity, and make approval and audit output deterministic. Verify the shipped packages independently of `go.work`.

**Non-Goals:** New tool argument byte or depth limits, a different YAML implementation, or new runtime configuration.

## Decisions

- Check the decimal digit and exponent budget before using `big.Rat`. Refuse over-budget input with `ToolArgsError` reason `number_range`. An exponent outside the native integer range also refuses. Avoid float conversion and a configurable cap.
- Hash the original bytes when arguments cannot be canonicalized. Use the `:unparsed:` namespace and ignore `FingerprintFields` on that path. An empty object must not share the identity of a failed parse. Keep existing field selection for canonical objects.
- Stable-sort taint reports by argument path at the source. Callers already report the first match and need no changes.
- Resolve unquoted JSON fractions and exponents to `json.Number` in YAML. Preserve the existing `int64` branch and quoted strings. Decode canonical call schema docs with `UseNumber` and retain the single-value requirement. ADR-0223 records the YAML decision.
- Compare codecs with generated data and use independent oracles for decimal expansion and field selection. Keep shrunk counterexamples as deterministic rows. Limit generated decimal exponents to a small range. Run 1000 draws per property in hosted CI.

## Risks / Trade-offs

- YAML string fields can reject newly numeric scalars. Quote intended strings and document the migration.
- Wider generators may expose behavior outside the initial examples. Fix confirmed counterexamples at the source before release.
- A proxy failure blocks adapter qualification. Retry only within the publication window, with no direct or replacement fallback.

## Migration Plan

Prepare the signed release commit, verify the local floor and exact PR/master revisions, then publish the annotated tag once. If a release job fails, resume it on the same SHA without moving the tag. Start adapter work only after a fresh public-proxy consumer builds and runs.
