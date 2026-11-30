# Final grill findings, 2026-11-30

Baseline: master `6a4d5dfbd417bcd90cbc7ea14aa4fd0183790e55`. The tables record nine review lenses over that baseline. Source paths refer to the baseline unless a row says otherwise. Recorded findings are unchanged unless they explicitly cite the [backlog](../backlog.md).

## Architecture

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `arch-1`: takeover can cancel the run and expire its token before discovering that the control store cannot persist the transition. | `core/session_takeover.go:80–112,184–190`. PostgreSQL stored `Control` in session metadata but offered neither control interface. | fixed (C1, A1) |
| medium | `arch-2`: memory and PostgreSQL duplicate pagination defaults and archived-session retention. | Both use page sizes 25 and 200 and retention of 180 days. | recorded (exporting the constants needs a spec change without a behavior gain) |
| medium | `arch-3`: direct resume duplicates the lease TTL. | `core/resume.go:25`, `core/stores/runs.go:83`. | fixed (C1) |
| low | `arch-4`: the `Conversation` contract omits the shipped `Attach` method. | `openspec/specs/flow/spec.md:29–36`, `core/conversation.go:30`. | fixed (C1, ADR-0225) |
| low | `arch-5`: the compatibility policy assigns `SessionRunFinder` to the wrong package. | `docs/design/compatibility.md:29`, `core/conversation.go:49`. | fixed (C1) |
| low | `arch-6`: the generic schema age error names PostgreSQL. | `types.ErrSchemaTooOld` and the stores contract. | recorded (message text is not API) |
| low | `arch-7`: the core budget omits two deliberate placements. | `types.ParseRetryAfter` is covered by ADR-0217. `std/telemetry.Langfuse` is covered by the telemetry spec. | fixed (C1) |
| low | `arch-8`: the core budget does not list the recovery event deadline. | `recoveredEventBound` in `core/recover.go:440` is 30 seconds. | fixed (C1) |

Totals: 6 fixed, 2 recorded.

## Core security and erasure

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `seccore-1`: subject erasure leaves approval grants. | `core/erasure.go:32–106` did not use `s.approvalGrants`. Journal entries expire separately under `DefaultJournalTTL`. The erasure scenario does not list the journal. | fixed (C2, grants); journal erasure recorded in backlog |
| medium | `seccore-2`: cross-subject erasure uses a read scope. | `core/erasure.go:40` mirrors `core/memory.go:33`. | recorded (backlog; a new scope changes existing authorization) |
| medium | `F2`: tool arguments have no byte cap. | `core/types/tool_args.go:27` and the tools contract. | fixed (C3, ADR-0226) |
| low | `F4`: filesystem skill manifests and hashed resources have no read cap. | `std/skills/fs.go:171,380`. | fixed (C3, ADR-0227) |
| low | `utf8`: tool results do not reject invalid UTF-8. | JSON encoding already substitutes replacement characters. | recorded (explicit substitution would not change output) |
| info | `F1`, `F3`, `F5`: previously accepted review rows. | Baseline dispositions unchanged. | recorded |

Totals: 3 fixed, 3 recorded rows. The journal portion of `seccore-1` is tracked separately.

## Driver lifecycle

| Sev | Finding | Evidence | State |
|---|---|---|---|
| low | `driver-1`: detached title generation has no core timeout. | It uses `context.WithoutCancel`. The host supplies the generator, and the chain bounds model calls. | recorded |
| low | `driver-2`: a zero detached wall budget may cancel immediately. | `core/stream_lifetime.go:41–44` handles `wall <= 0`. | refuted |

Totals: 1 recorded, 1 refuted.

## Resource bounds

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | `bounds-1`: telemetry spool holds its mutex across caller redaction, diagnostics callbacks, and fsync. | `std/telemetry/spool.go:425–489`. | recorded (backlog; define re-entrancy and lock scope first) |

Totals: 1 recorded.

## Release and packaging

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `release-1`: a tagged checkout compares its API with itself. | `Taskfile.yml:57–75` also accepts prerelease lookalikes as baselines. | fixed (R) |
| high | `release-2`: the next root section needs nonempty root notes. | The release extractor reads the `### Root module` section for the exact version. | fixed (release cut) |
| medium | `release-3`: CI cancels running master push jobs needed for exact-commit release verification. | `.github/workflows/ci.yml` used unconditional `cancel-in-progress`. | fixed (R; pending-run queue semantics unchanged) |
| medium | `release-4`: remote tag lookup ignores lightweight tags. | `tools/release/main.go:187–204` queried only the peeled ref. | fixed (R) |
| medium | `release-5`: race tasks omit documented worker limits. | `Taskfile.yml` and `docs/design/testing.md:23`. | fixed (R) |
| low | `release-6`: CI jobs lack deadlines and performance CI lacks explicit permissions. | `.github/workflows/ci.yml`, `.github/workflows/performance.yml`. | fixed (R) |
| low | `release-7`: module dependency descriptions drifted. | `adapter/httpapi/go.mod` includes OTel APIs. The examples module directly requires `adapter/postgres`, and ADK imports the `/v2` module. | fixed (integration docs) |
| low | `release-8`: repo ignore rules omit local scratch and generated release notes. | `.gitignore` did not list `/scratchpad/` or `/notes.txt`. | fixed (R) |
| low | `release-9`: an unreferenced logo ships in the module zip. | `assets/logo.png` is about 798 KB. | recorded (branding decision) |
| low | `release-10`: project glossary names four acceptance processes instead of three. | `CONTEXT.md:48`, ADR-0136, `docs/overview.md`. | fixed (integration docs) |

Totals: 9 fixed, 1 recorded.

## Sandbox security

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `secinfra-1`: E2B allow entries can override link-local or multicast policy. | `adapter/e2b/egress.go:33–57` returned the allowlist unchanged under `AllowPrivate` and omitted multicast from the `DenyPrivate` set. | fixed (A3, offline wire coverage; live E2B not verified) |
| medium | `secinfra-2`: a multicast resolver receives a Docker exception under `DenyPrivate`. | `adapter/docker/egress.go:200–232` accepted any IPv4 nameserver. | fixed (A2) |

Totals: 2 fixed.

## Docker backlog reconciliation

| Sev | Finding | Evidence | State |
|---|---|---|---|
| low | `backlog-1`: package CDN access depends on host policy routing. | Docker conformance can use a host-provisioned package cache. | fixed (fixture documentation; not an adapter defect) |
| low | `backlog-2`: Docker permits link-local traffic under `AllowPrivate`. | `adapter/docker/egress.go:115` denies link-local before any private-range allowance. | refuted |
| medium | `backlog-3`: a lost create response can strand labelled resources. | `Enumerate` and `CloseByRef` recover unrecorded workloads and orphan helpers. | recorded (backlog) |
| low | `backlog-4`: the workload can transmit while rules are installed. | `adapter/docker/sandbox.go:135–161` installs the chain before starting the workload. | refuted |
| medium | `backlog-5`: malformed Docker limits silently fall back to no bound. | `adapter/docker/sandbox.go:207–231` omitted nonempty invalid CPU, memory, and disk limits. | fixed (A2) |

Totals: 2 fixed, 1 recorded, 2 refuted.

## Runtime interoperability

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `interop-1`: ADK graph folding emits incomplete tool calls and surfaces reasoning as text. | `adapter/adkgo/adkflow/graph.go:104–112`, compared with `adapter/eino/einoflow/graph.go:130–142`. | fixed (A4) |
| high | `interop-2`: the ADK graph audit probe has no deadline and discards its error. | `adapter/adkgo/adkflow/graph.go:346–386`. | fixed (A4; node cancellation remains cooperative) |
| medium | `interop-3`: graph export does not enforce the audit. | `FromWorkflow` and `FromRunnable` do not run `Check`. ADK marks governed nodes by name. | recorded (backlog) |
| medium | `interop-4`: Eino history drops all but the last tool result and loses text. | `adapter/eino/runtime.go:515–548`. | fixed (A5) |
| medium | `interop-4b`: Eino history silently omits multimodal blocks. | `toSchemaMessages` has no image, audio, file, or document mapping. | recorded (backlog) |
| medium | `interop-5`: CEL can report caller deadline expiry as budget exhaustion. | `adapter/cel/cel.go:163–217`; Lispico distinguishes the parent context. | fixed (A6) |
| low | `interop-6`: Eino uses different tool result shapes in live and replay paths. | Live passes envelope JSON. Replay retains the structured result. | recorded (backlog) |
| low | `interop-7`: both foreign runtimes discard checkpoint marshal errors. | `withCheckpoint`, for example `adapter/eino/runtime.go:98–101`. | recorded (backlog) |
| low | `interop-8`: ADK can report a stale suspension payload. | `adapter/adkgo/runtime.go:446–451`. | recorded (backlog) |

Totals: 4 fixed, 5 recorded.

## Wire security and scenario evidence

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | `secwire-1`: the default redirect behavior of a caller-supplied OpenAI HTTP client can replay the bearer key. | `adapter/openai/openai.go:70–73`, compared with `adapter/anthropic/anthropic.go:89–105`. | fixed (A7; explicit caller policies remain in force) |
| low | `secwire-2`: MCP schema validation rounds large integer inputs. | `adapter/mcp/internal/schema/validate.go:28–33`. | fixed (A8, integer literals within 64-bit range; dependency still stores schema bounds as `float64`) |
| low | `secwire-3`: WebSocket handling lacks SSE's nil principal guard. | `ServeWebSocket` expects the host to supply `WithPrincipal`. | recorded (guard consistency) |
| low | `secwire-4`: an AG-UI client that stops reading can hold the run open. | `adapter/agui/ws.go:175–186` had no frame write deadline. | fixed (A9) |
| low | `secwire-5`: OpenAPI models no security scheme. | `api/gohan.yaml`. | recorded (backlog; a generated security handler changes the API) |
| high (reviewer) | `qa-1`: M4 fails without live engines, and the older M4 archive note names four admitted rows. | The gate requires `task live:engines`. The 2026-11-26 note supersedes the older record. | recorded (no gate change) |
| medium | `qa-2`: `subflows.child-events` is still deferred despite offline coverage. | `openspec/scenarios.json:1314`. | fixed (C3) |
| medium | `qa-3`: a store round-trip claims resume activation coverage. | `std/toolsearch/search_test.go:107`; the matching example still skips the unmet scenario. | fixed (C3; scenario remains deferred) |
| low | `qa-4`: the overview does not render deferred scenarios or check them for drift. | `tools/spec_coverage.py:433–439`. | fixed (Q) |

Totals: 6 fixed, 3 recorded.

## Release evidence
