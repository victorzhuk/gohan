# Design

## Context

Both sandbox adapters diverge from `types.DeniedAddress` and `openspec/specs/sandbox/spec.md` on port-suffixed literals, IPv6/ICMPv6 handling, output buffering, and close/redirect safety. Meanwhile the three engine acceptance examples (`kafka-refunds`, `temporal-travel`, `camunda-invoice`) carry sole ownership of four M4-gated `engines.*` scenarios using local mock shortcuts rather than exercising gohan's actual flag/scope/`Explain`/dedup machinery.

`.openspec.yaml` sets `skip_specs: true` because no normative contract changes.

## Decisions

- **E2B & Docker egress parity:** Parse every allow/deny entry with `netip.ParseAddrPort` / `net.SplitHostPort` / `netip.ParsePrefix` / `netip.ParseAddr` (never `LastIndex(":")`). Match `types.DeniedAddress` ranges identically on E2B (`0.0.0.0/8`, `::/128`, `fec0::/10`, `::/96`, `224.0.0.0/24`, `ff02::/16`) and apply explicit `--dport` rules on Docker. Restrict ICMPv6 NDP on Docker to `fe80::/10` and `ff02::/16`, read `/etc/resolv.conf` from the running `anchorID`, and remove `"connection refused"`/`"timed out"`/`"try again"` from `dialFailureMarkers`.
- **Sandbox lifecycle & bounds:** Cap `Exec` stdout/stderr in both adapters setting `Truncated = true`, write Docker `Stdin` asynchronously or with a context-tied deadline, cap E2B `execStream.next` `uint32` allocation, flip E2B `w.dead = true` only on confirmed kill/`ErrNotFound`, refuse redirects carrying `X-API-Key`/`X-Access-Token`, add `no-new-privileges` to Docker `createAnchor`, guard `containerID[:12]`, strengthen `killGroup` against `env -i`, and clean up labelled Docker resources on ambiguous create failures (best-effort lookup by immutable owner label). Keep `adapter/e2b` live status blocked until `E2B_API_KEY` and `O3` network fixture are available.
- **Real example witnesses:** Replace mock shortcuts in `camunda-invoice`, `temporal-travel`, and `kafka-refunds` with real `std/flags`, `gohan.WithFlags`, scope-revoked resume principals, `Explain`, and `conv.Send` `WithOperationID` deduplication. Wire real `std.Journal`/`flow.Pipeline`/`Flags` in `invoice-extraction`, `support-triage`, and `catalog-enrichment` (with `CompleteTx` in the full-tag Postgres leg). Remove the static-only `sandbox.egress-denied` multi-owner claim from `data-analyst` and remove caller `types.WithRunInfo` calls. Eliminate mutable package globals (`quickstart/main.go`, `camunda-invoice/main_test.go`) and migrate `errors.As` calls to `errors.AsType[T]`.

## Verification

Run `timeout 2m go -C adapter/e2b test -timeout 2m -race -p 2 ./...`, `timeout 10m go -C adapter/docker test -timeout 10m -race -p 2 ./...` (Docker/Podman required for container legs), `timeout 2m go test -timeout 2m -race -p 2 ./testkit/sandboxtest/...`, `just examples-test`, `just examples-run`, and `just lint`.
