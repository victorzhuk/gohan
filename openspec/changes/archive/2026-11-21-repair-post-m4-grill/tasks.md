# Tasks

Commits land on `master` (the checkout is the repository; a branch switch is not available in this environment). Every slice was one owner with a closed writable set. Waves close with `task spec` and `task api:check`.

## 1. Scaffolding

- [x] 1.1 `proposal.md`, `design.md`, `tasks.md` for this change.

## 2. Wave 1 — security, tenancy, release gate

- [x] 2.1 Postgres tenancy (S1, S7): run info defaults to the context source; `Build` passes it; the checkpoint surface audited; `Stale` state literals parameterized.
- [x] 2.2 Approval zero value (P1, P8): every approval consumption requires a decided input; the enum documents the hazard; a standing grant no longer widens deny-class verdicts; a zero-value decision asks.
- [x] 2.3 Provider credentials (S3, S4): OpenAI fallback only on `ErrNoProviderKey`; Anthropic `ProviderKeySource`, redirect refusal, timeout.
- [x] 2.4 Docker sandbox (S2, S6): shared private-range matcher including the carrier-grade NAT block; `Disk` → `StorageOpt`; `PidsLimit`; exec poll backoff.
- [x] 2.5 HTTP notice lane (S5): resolve all A/AAAA and deny private/CGNAT/link-local/metadata; notifier bound to an egress policy. Gate semantics for an empty allow list recorded on `egress.CheckURL`.
- [x] 2.6 Adapter release gate (A1, A2): `go.work` inventory, per-module witnesses or explicit `pending`/`blocked`, exit codes; `TestReleaseVerificationCLI` reconciled with the new root contract.

## 3. Wave 2 — core correctness

- [x] 3.1 Limit policy (F1, F2, F11, N4, N5, SP4, SP9, SP10): `chains.Limits`/`chains.ToolLimits` deleted; std step folds cache usage, charges on every exit, records cost, checks tree cost before a tool call; soft-ratio zero disables; tool hedge/fallback order corrected; adkgo/eino tests and benchmark rewired.
- [x] 3.2 Batch integrity (N2, N3): approved ask under `ReplayReservation` (red/green branch counts recorded); mid-batch error renders settled plus `not_executed:` results before returning.
- [x] 3.3 Scheduler integrity (F6, N1): panic containment in workers and sequential path; no journal `Complete` on exec error; `Reserve` polarity and the reserved-entry branch fixed per the stores contract.
- [x] 3.4 Stores and lifecycle (F4, F5, D5, P2, P4, P5, P6): dropped-write logging and metrics; terminal close always runs; value-wise `checkpointEqual`; `SchemaVersion` kept as the declared exception with normalised equality; cross-session run-id reuse refused; checkpoint and journal TTL sweeps; audit cap; schema sentinels, upcast metric and `Stale` clamp; `MemoryJournal.Unknown` lists reserved entries.
- [x] 3.5 Conversation surface (D1, D2, D3, D4, D6, D8, F7, F10): nil-stack guards; shadow `Continue`; `ActiveRun` principal and `RunActive`; `prepFail` stop reason; shared lease wait; egress redirect hardening.
- [x] 3.6 Decode bounds (F8): provider error frames, elicitation decode, MCP body bound, definition size/step/depth caps, yamlmini parser fixes.
- [x] 3.7 Goroutine lifecycle (F9): AG-UI one live run per connection with ctx and recover; E2B reader recover.
- [x] 3.8 Misc hardening (N7, P7): stream buffer full counter; guard zero-value block at the five pass-consumer sites.
- [x] 3.9 Std infra integrity (I1-I8): spool rollback boundary and recovery set; notice deadlines and clamping; retry first-chunk yield; skills containment through `os.Root`; injective env keys; webhook validation; hedge sweep; spool head; erasure scalars.
- [x] 3.10 Std policy fail-closed (SP2, SP3, SP6, SP7, SP8, SP11): embedded-secret taint, overlapping redaction merge, cache write deferral, cache key identity, permission quorum lock, prompt version in the key.

## 4. Wave 3 — conformance and governance

- [x] 4.1 Spec sync (A3, P3, N6, P4): ADR-0206 for the `Reserve` signature, the `Checkpoint.SchemaVersion` exception, the shield scope and `BlockBase.Seq`; spec edits; `task spec:types`.
- [x] 4.2 API check (A4): completed method sets with package-qualified signatures; embed-widening regression.
- [x] 4.3 Core-budget moves (A5-A8): title seam with the recorded bare-build break; `request_human` canonical in `std/flow` with a deprecated core entry point; per-adapter provider classification; tool defaults from one immutable baseline table wired at `Build`.
- [x] 4.4 Test honesty (F3): two skip sites become failures (the native fixture was obsolete and repaired, the spool mask is gone); the crash harness dispatches child mode before the test phase; two research-report scenarios registered as deferred past v1; gate rank added.
- [x] 4.5 Docs and lint drift (A9): architecture statuses, release tag, package names and the MCP role; overview counts derived from the registry; types-index port inventory union.
- [x] 4.6 Examples depguard rule: recorded, not landed. The host config guard cannot verify a `golangci-lint` config edit in the tool process, so `examples/.golangci.yml` is unchanged and the boundary stays convention. The exact deny-only rule (`examples-no-internal-or-cross-example`) and its landing command are in `design.md` decision 14; `docs/design/architecture.md` states the rule as expected, not present.

## 5. Close

- [x] 5.1 `task test`, `task lint`, `task api:check`, `task examples:test` green; `task spec` green modulo the container-only legs named below.
- [x] 5.2 `CHANGELOG.md` carries the recorded `*Breaking*` entries; `git log` reviewed against the slice inventory.
- [x] 5.3 Reopened on the examples leg: the detached title child run consumed one scripted model turn, so `research-report` lost its expected cost and detached compaction, `support-triage` ran the tape dry, and `invoice-extraction` replayed one delivery instead of two. The contract is unchanged — the title run stays detached and starts after the first `Done`; each example's scripted fixture now answers a `title`-tagged request from a fixed turn and leaves the primary tape untouched. `excursions` received the same guard. `go -C examples test -timeout 2m -short ./...` is green.
- [x] 5.4 Reopened on `std/redact`: the phone rule rewrote a digit run inside a 64-hex output ref, so `data-analyst` failed with `output ref not found`. The detector now skips a candidate only inside a maximal hexadecimal run of at least 24 characters — a `<gohan:kind:hex>` body or a digest — and still redacts a short hex-glued phone such as `ref4155552671`; two regressions pin both edges. `go test -timeout 2m -short ./core ./std/...` is green.
- [x] 5.5 Reopened on coverage: `limits.wall-clock` and the two `permission` scenarios lost their subtest names in the wave-2 rewrites. The wall-clock tool abort carries the scenario ID, and `permission.approve-scope-required-medium` plus `permission.quorum-two-approvers` are bound with their original assertions; no existing test was weakened.

Environment-blocked at close, with cause: `adapter/docker`, `adapter/postgres` and `adapter/redis` need a Docker daemon (testcontainers and a live engine), so `task spec:gate` cannot run here; every other leg is green, `unregistered=0`, and the 56 in-scope registry scenarios that stay uncovered are exactly those the three container modules name in their tests. The live-load, provider-live and Jev transport legs keep their recorded admissions. The three live-load scenarios and `subflows.child-events` keep their M3-deferred admissions.