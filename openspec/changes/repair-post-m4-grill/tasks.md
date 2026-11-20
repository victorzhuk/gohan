# Tasks

Commits land on `master` (the checkout is the repository; a branch switch is not available in this environment). Every slice is one owner with a closed writable set. A slice is done when its listed tests pass and the touched module is lint-clean. Waves close with `task spec` and `task api:check`.

## 1. Scaffolding

- [x] 1.1 `proposal.md`, `design.md`, `tasks.md` for this change.

## 2. Wave 1 — security, tenancy, release gate

- [x] 2.1 Postgres tenancy (S1, S7): run info defaults to the context source; `Build` passes it; the checkpoint surface audited; `Stale` state literals parameterized.
- [x] 2.2 Approval zero value (P1, P8): every approval consumption requires a decided input; the enum documents the hazard; a standing grant no longer widens deny-class verdicts; a zero-value decision asks.
- [x] 2.3 Provider credentials (S3, S4): OpenAI fallback only on `ErrNoProviderKey`; Anthropic `ProviderKeySource`, redirect refusal, timeout.
- [x] 2.4 Docker sandbox (S2, S6): shared private-range matcher including the carrier-grade NAT block; `Disk` → `StorageOpt`; `PidsLimit`; exec poll backoff.
- [x] 2.5 HTTP notice lane (S5): resolve all A/AAAA and deny private/CGNAT/link-local/metadata; notifier bound to an egress policy. Gate semantics for an empty allow list recorded on `egress.CheckURL`.
- [x] 2.6 Adapter release gate (A1, A2): `go.work` inventory, per-module witnesses or explicit `pending`/`blocked`, exit codes.

## 3. Wave 2 — core correctness

- [ ] 3.1 Limit policy (F1, F2, F11, N4, N5, SP4, SP9, SP10): delete `chains.Limits`/`chains.ToolLimits`; std step folds cache usage, charges on every exit, records cost, checks tree cost before a tool call; soft-ratio zero disables; tool hedge/fallback order corrected; adkgo/eino tests and benchmark rewired.
- [ ] 3.2 Batch integrity (N2, N3): approved ask under `ReplayReservation`; mid-batch error renders settled plus `not_executed:` results before returning.
- [ ] 3.3 Scheduler integrity (F6, N1): panic containment in workers and sequential path; no journal `Complete` on exec error.
- [x] 3.4 Stores and lifecycle (F4, F5, D5, P2, P4, P5, P6): dropped-write logging and metrics; terminal close always runs; value-wise `checkpointEqual`; `SchemaVersion` kept as the declared exception with normalised equality; cross-session run-id reuse refused; checkpoint and journal TTL sweeps; audit cap; schema sentinels, upcast metric and `Stale` clamp; `MemoryJournal.Unknown` lists reserved entries. `compactionPubs` retention left intact: it is documented and pinned as an intentional idempotency contract.
- [ ] 3.5 Conversation surface (D1, D2, D3, D4, D6, D8, F7, F10): nil-stack guards; shadow `Continue`; `ActiveRun` principal and `RunActive`; `prepFail` stop reason; shared lease wait; egress redirect hardening.
- [ ] 3.6 Decode bounds (F8): provider error frames, elicitation decode, MCP body bound, definition size/step/depth caps, yamlmini parser fixes.
- [ ] 3.7 Goroutine lifecycle (F9): AG-UI one live run per connection with ctx and recover; E2B reader recover.
- [ ] 3.8 Misc hardening (N7, P7): stream buffer full counter; guard zero-value block.
- [ ] 3.9 Std infra integrity (I1-I8): spool rollback boundary and recovery set; notice deadlines and clamping; retry first-chunk yield; skills containment; injective env keys; webhook validation; hedge sweep; spool head; erasure scalars.
- [ ] 3.10 Std policy fail-closed (SP2, SP3, SP6, SP7, SP8, SP11): embedded-secret taint, overlapping redaction merge, cache write deferral, cache key identity, permission quorum lock, prompt version in the key.

## 4. Wave 3 — conformance and governance

- [ ] 4.1 Spec sync (A3, P3, N6, P4): ADR-0206 for the `Reserve` signature, the `Checkpoint.SchemaVersion` exception, the shield scope and `BlockBase.Seq`; spec edits; `task spec:types`.
- [ ] 4.2 API check (A4): completed method sets with package-qualified signatures; embed-widening regression.
- [ ] 4.3 Core-budget moves (A5-A8) after the seam contract is frozen: title seam, `request_human` to `std/flow`, per-adapter provider classification, `NewTool` defaults from std.
- [ ] 4.4 Test honesty (F3): three skip sites become failures; two research-report scenarios registered as deferred with admission text; gate expectation `missing_in_scope=4`.
- [ ] 4.5 Docs and lint drift (A9): architecture and overview statuses and counts; examples depguard; types-index port inventory.

## 5. Close

- [ ] 5.1 `task spec`, `task test`, `task api:check`, `task examples:test` green on the merged tree; environment-blocked legs named with their cause.
- [ ] 5.2 `git diff --stat` reviewed against the slice inventory; `CHANGELOG.md` carries every `*Breaking*` entry from `design.md`.