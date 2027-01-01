# Proposal

## Why

The sandbox adapters (`adapter/docker`, `adapter/e2b`), `testkit/sandboxtest`, and `examples/` contain 1 critical and 9 high/medium/low security, reliability, and witness-quality defects at baseline `4356bc5`. E2B `entryPrefixes` is bypassed by `ip:port`/`[ipv6]:port`, omits `0.0.0.0/8`/`::/128`/`fec0::/10`/`::/96`/link-local multicast, breaks `AllowPrivate`, marks `w.dead = true` before `kill` succeeds, leaks `X-API-Key`/`X-Access-Token` across redirects, and never calls `RecordDenial()`. Docker egress breaks IPv6 literals and drops `--dport` restrictions, allows global ICMPv6 NDP, reads `/etc/resolv.conf` from the stopped workload instead of the running anchor, and records `"connection refused"` as egress denial; both adapters buffer unbounded `Exec` output (and E2B allocates unbounded `uint32` Connect frames; Docker hangs on synchronous `Stdin`). Meanwhile four sole-owner `engines.*` scenario tests in `examples/` bypass gohan's actual flag/scope/`Explain`/dedup paths, and four other examples bypass governed paths or drift from `docs/design/scenarios.md`.

Findings owned here: `st5-4`, `st5-19`, `st5-29`, `st5-30`, `st5-31` (`sandboxtest` side), `st5-37`, `st5-38`, `spec5-1`, `spec5-18`, `spec5-21` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

Promotes 1 row from `docs/backlog.md`: reconcile labelled Docker resources after ambiguous create errors.

## What Changes

- `adapter/e2b/`:
  - Parse `netip.ParseAddrPort`/`net.SplitHostPort` in `entryPrefixes`, align deny CIDRs with every clause of `types.DeniedAddress` (including `0.0.0.0/8`, `::/128`, `fec0::/10`, `::/96`, `224.0.0.0/24`, `ff02::/16`), and append non-link-local private CIDRs under `AllowPrivate`.
  - Flip `w.dead = true` only after `kill` succeeds or returns `ErrNotFound`; disable/restrict cross-host redirects on both `client` and `envdClient`; wire `Recorder.RecordDenial()`; cap `Exec` stdout/stderr and `execStream.next` frame length; reject unsupported/malformed `CPU`/`Memory`/`Disk`; `url.PathEscape(id)` in URLs; guard `Enumerate` pagination loops and drain non-2xx bodies.
- `adapter/docker/`:
  - Parse IPv6/port allow entries with `net.SplitHostPort`/`netip.ParseAddrPort` and apply `--dport` rules; scope ICMPv6 NDP ACCEPT to `fe80::/10` and `ff02::/16`; read `/etc/resolv.conf` from running `w.anchorID`; drop `"connection refused"` and generic markers from `dialFailureMarkers`.
  - Cap `Exec` stdout/stderr and write `req.Stdin` asynchronously/with deadline; add `no-new-privileges` to `createAnchor`; guard `containerID[:12]`; strengthen `killGroup` against `env -i`; reconcile labelled resources after ambiguous create errors (`backlog`).
- `testkit/sandboxtest/`: add legs for port-scoped allows, `ip:port` denied literals, uncovered IPv4/IPv6 ranges, `Close` retry after failure, and `Put`/`Get`/`Snapshot`/`Enumerate`/`CloseByRef`.
- `examples/` and `docs/design/scenarios.md`:
  - Replace the 4 false-green `engines.*` shortcuts (`examples/camunda-invoice`, `examples/temporal-travel`, `examples/kafka-refunds`) with real `std/flags` (frozen snapshot, live kill, freshness watcher), `gohan.WithFlags`, real scope-revoked resume principals, `Explain`, and `conv.Send` `WithOperationID` deduplication.
  - Wire real `std.Journal`/`CompleteTx`/`flow.Pipeline`/`Flags` in `invoice-extraction`, `support-triage`, and `catalog-enrichment`; remove static-only `sandbox.egress-denied` from `data-analyst`; remove caller `types.WithRunInfo` calls; add `examples/quickstart/README.md`; eliminate the 2 mutable package globals (`quickstart/main.go:47`, `camunda-invoice/main_test.go:16`); migrate the 16 `errors.As` calls to `errors.AsType[T]` in `examples/` and `tools/`; reconcile `docs/design/scenarios.md` (`explain` subcommands, `excursions`, `pr-review` `pass@k`).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This change sets `skip_specs: true` because every sandbox and example fix enforces already-normative `sandbox`, `engines`, `tools`, and `flags` contracts.

## Impact

- Disjoint ownership (`adapter/docker/`, `adapter/e2b/`, `testkit/sandboxtest/`, `examples/`, `docs/design/scenarios.md`); runs in parallel with other Wave 4 changes.
- Consumes 1 row from `docs/backlog.md` upon archive.
- No ADR required and no main capability spec edits.
