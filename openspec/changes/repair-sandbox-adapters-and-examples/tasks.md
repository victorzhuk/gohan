# Tasks

## 1. E2B sandbox adapter (`adapter/e2b/`)

- [ ] 1.1 Update `adapter/e2b/egress.go` to parse `ip:port`/`[ipv6]:port`, block `0.0.0.0/8`, `::/128`, `fec0::/10`, `::/96`, `224.0.0.0/24`, and `ff02::/16`, and append non-link-local private CIDRs under `AllowPrivate`. Add offline wire tests covering all clauses.
- [ ] 1.2 Update `adapter/e2b/{workspace,client,envd,recorder,sandbox,resources}.go` to flip `w.dead = true` only after `kill` succeeds or returns `ErrNotFound`, refuse cross-host redirects on both clients, wire `Recorder.RecordDenial()`, cap `Exec` stdout/stderr and `execStream.next` frame length, reject unsupported/malformed `CPU`/`Memory`/`Disk`, `url.PathEscape(id)` in URLs, guard `Enumerate` pagination loops, and drain non-2xx bodies. Verify with `timeout 2m go -C adapter/e2b test -timeout 2m -race -p 2 ./...`.

## 2. Docker sandbox adapter and sandboxtest

- [ ] 2.1 Update `adapter/docker/egress.go` and `sandbox.go` to parse IPv6/port allow entries with `net.SplitHostPort`/`netip.ParseAddrPort`, emit `--dport` rules, scope ICMPv6 NDP to `fe80::/10` and `ff02::/16`, read `/etc/resolv.conf` from running `w.anchorID`, remove `"connection refused"`/`"timed out"`/`"try again"` from `dialFailureMarkers`, add `no-new-privileges` to `createAnchor`, and reconcile labelled resources on ambiguous create failures.
- [ ] 2.2 Update `adapter/docker/workspace.go` to cap `Exec` stdout/stderr, write `req.Stdin` asynchronously/with deadline, guard `containerID[:12]`, and strengthen `killGroup` against `env -i`. Expand `testkit/sandboxtest/` for port-scoped allows, `ip:port` denied literals, uncovered IPv4/IPv6 ranges, `Close` retry, and `Put`/`Get`/`Snapshot`/`Enumerate`/`CloseByRef`. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./testkit/sandboxtest/...` and `timeout 10m go -C adapter/docker test -timeout 10m -race -p 2 ./...`.

## 3. Examples witnesses and drift cleanup

- [ ] 3.1 Update `examples/camunda-invoice`, `examples/temporal-travel`, and `examples/kafka-refunds` so `engines.stale-control-state`, `engines.revoked-authority-on-resume`, `engines.frozen-flag-on-replay`, `engines.live-deny-beats-approval`, `engines.duplicate-workers`, and `engines.redelivery-returns-the-same-result` exercise real `std/flags`, `gohan.WithFlags`, scope-revoked resume principals, `Explain`, and `conv.Send` `WithOperationID` deduplication.
- [ ] 3.2 Update `examples/invoice-extraction` (`std.Journal`, `CompleteTx`, `flow.Pipeline`), `examples/support-triage` (`conv.Send` / `WithOperationID` redelivery), `examples/catalog-enrichment` (one `Flags` provider per-tenant eval), and `examples/data-analyst` (remove static-only `sandbox.egress-denied`). Remove caller `types.WithRunInfo` calls.
- [ ] 3.3 Add `examples/quickstart/README.md`, remove mutable package globals (`examples/quickstart/main.go:47`, `examples/camunda-invoice/main_test.go:16`), migrate the 16 `errors.As` calls to `errors.AsType[T]` across `examples/` and `tools/`, and reconcile `docs/design/scenarios.md` (`explain` subcommands, `excursions`, `pr-review` `pass@k`).

## 4. Integration check

- [ ] 4.1 Remove the consumed Docker ambiguous-create row from `docs/backlog.md` upon archive, run `just examples-test`, `just examples-run`, and `just lint`; record outputs and exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
