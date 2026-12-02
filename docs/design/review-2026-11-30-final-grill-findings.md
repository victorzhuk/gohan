# Final grill findings, 2026-11-30

Baseline: master `6a4d5dfbd417bcd90cbc7ea14aa4fd0183790e55`. The tables record nine review lenses over that baseline. Source paths refer to the baseline unless a row says otherwise. Recorded findings are unchanged unless they explicitly cite the [backlog](../backlog.md).

## Architecture

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `arch-1`: takeover can cancel the run and expire its token before discovering that the control store cannot persist the transition. | `core/session_takeover.go:80–112,184–190`. PostgreSQL stored `Control` in session metadata but offered neither control interface. | fixed (C1, A1) [`1cfbc06`](https://github.com/victorzhuk/gohan/commit/1cfbc06144509a59aae5c2eb6dc3a7ef1e438d31), [`952021a`](https://github.com/victorzhuk/gohan/commit/952021a31b8ade091bb628a92cac7e6cf645e4cc) |
| medium | `arch-2`: memory and PostgreSQL duplicate pagination defaults and archived-session retention. | Both use page sizes 25 and 200 and retention of 180 days. | recorded (exporting the constants needs a spec change without a behavior gain) |
| medium | `arch-3`: direct resume duplicates the lease TTL. | `core/resume.go:25`, `core/stores/runs.go:83`. | fixed (C1) [`1cfbc06`](https://github.com/victorzhuk/gohan/commit/1cfbc06144509a59aae5c2eb6dc3a7ef1e438d31) |
| low | `arch-4`: the `Conversation` contract omits the shipped `Attach` method. | `openspec/specs/flow/spec.md:29–36`, `core/conversation.go:30`. | fixed (C1, ADR-0225) [`1cfbc06`](https://github.com/victorzhuk/gohan/commit/1cfbc06144509a59aae5c2eb6dc3a7ef1e438d31) |
| low | `arch-5`: the compatibility policy assigns `SessionRunFinder` to the wrong package. | `docs/design/compatibility.md:29`, `core/conversation.go:49`. | fixed (C1) [`1cfbc06`](https://github.com/victorzhuk/gohan/commit/1cfbc06144509a59aae5c2eb6dc3a7ef1e438d31) |
| low | `arch-6`: the generic schema age error names PostgreSQL. | `types.ErrSchemaTooOld` and the stores contract. | recorded (message text is not API) |
| low | `arch-7`: the core budget omits two deliberate placements. | `types.ParseRetryAfter` is covered by ADR-0217. `std/telemetry.Langfuse` is covered by the telemetry spec. | fixed (C1) [`1cfbc06`](https://github.com/victorzhuk/gohan/commit/1cfbc06144509a59aae5c2eb6dc3a7ef1e438d31) |
| low | `arch-8`: the core budget does not list the recovery event deadline. | `recoveredEventBound` in `core/recover.go:440` is 30 seconds. | fixed (C1) [`1cfbc06`](https://github.com/victorzhuk/gohan/commit/1cfbc06144509a59aae5c2eb6dc3a7ef1e438d31) |

Totals: 6 fixed, 2 recorded.

## Core security and erasure

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `seccore-1`: subject erasure leaves approval grants. | `core/erasure.go:32–106` did not use `s.approvalGrants`. Journal entries expire separately under `DefaultJournalTTL`. The erasure scenario does not list the journal. | fixed (C2, grants); journal erasure recorded in backlog [`a5bf89f`](https://github.com/victorzhuk/gohan/commit/a5bf89f0312c0154d43d5087116b7bf26e3819f6) |
| medium | `seccore-2`: cross-subject erasure uses a read scope. | `core/erasure.go:40` mirrors `core/memory.go:33`. | recorded (backlog; a new scope changes existing authorization) |
| medium | `F2`: tool arguments have no byte cap. | `core/types/tool_args.go:27` and the tools contract. | fixed (C3, ADR-0226) [`edd8308`](https://github.com/victorzhuk/gohan/commit/edd8308679592d7d98c46a20a72841fa091bb48b) |
| low | `F4`: filesystem skill manifests and hashed resources have no read cap. | `std/skills/fs.go:171,380`. | fixed (C3, ADR-0227) [`edd8308`](https://github.com/victorzhuk/gohan/commit/edd8308679592d7d98c46a20a72841fa091bb48b) |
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
| high | `release-1`: a tagged checkout compares its API with itself. | `Taskfile.yml:57–75` also accepts prerelease lookalikes as baselines. | fixed (R) [`2364ec4`](https://github.com/victorzhuk/gohan/commit/2364ec48279650d2a65b51756c0815a5b9034369) |
| high | `release-2`: the next root section needs nonempty root notes. | The release extractor reads the `### Root module` section for the exact version. | fixed (release cut) [`f032459`](https://github.com/victorzhuk/gohan/commit/f032459e9702904a9fb61ad0f16c8a040a529416) |
| medium | `release-3`: CI cancels running master push jobs needed for exact-commit release verification. | `.github/workflows/ci.yml` used unconditional `cancel-in-progress`. | fixed (R; pending-run queue semantics unchanged) [`2364ec4`](https://github.com/victorzhuk/gohan/commit/2364ec48279650d2a65b51756c0815a5b9034369) |
| medium | `release-4`: remote tag lookup ignores lightweight tags. | `tools/release/main.go:187–204` queried only the peeled ref. | fixed (R) [`2364ec4`](https://github.com/victorzhuk/gohan/commit/2364ec48279650d2a65b51756c0815a5b9034369) |
| medium | `release-5`: race tasks omit documented worker limits. | `Taskfile.yml` and `docs/design/testing.md:23`. | fixed (R) [`2364ec4`](https://github.com/victorzhuk/gohan/commit/2364ec48279650d2a65b51756c0815a5b9034369) |
| low | `release-6`: CI jobs lack deadlines and performance CI lacks explicit permissions. | `.github/workflows/ci.yml`, `.github/workflows/performance.yml`. | fixed (R) [`2364ec4`](https://github.com/victorzhuk/gohan/commit/2364ec48279650d2a65b51756c0815a5b9034369) |
| low | `release-7`: module dependency descriptions drifted. | `adapter/httpapi/go.mod` includes OTel APIs. The examples module directly requires `adapter/postgres`, and ADK imports the `/v2` module. | fixed (integration docs) [`e93e154`](https://github.com/victorzhuk/gohan/commit/e93e15446bfe53c86add5bf40adeb27730ed0ffd) |
| low | `release-8`: repo ignore rules omit local scratch and generated release notes. | `.gitignore` did not list `/scratchpad/` or `/notes.txt`. | fixed (R) [`2364ec4`](https://github.com/victorzhuk/gohan/commit/2364ec48279650d2a65b51756c0815a5b9034369) |
| low | `release-9`: an unreferenced logo ships in the module zip. | `assets/logo.png` is about 798 KB. | recorded (branding decision) |
| low | `release-10`: project glossary names four acceptance processes instead of three. | `CONTEXT.md:48`, ADR-0136, `docs/overview.md`. | fixed (integration docs) [`e93e154`](https://github.com/victorzhuk/gohan/commit/e93e15446bfe53c86add5bf40adeb27730ed0ffd) |

Totals: 9 fixed, 1 recorded.

## Sandbox security

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `secinfra-1`: E2B allow entries can override link-local or multicast policy. | `adapter/e2b/egress.go:33–57` returned the allowlist unchanged under `AllowPrivate` and omitted multicast from the `DenyPrivate` set. | fixed (A3, offline wire coverage; live E2B not verified) [`e106da2`](https://github.com/victorzhuk/gohan/commit/e106da2d6d50ee8c097eef801d58e1dec20d9e98) |
| medium | `secinfra-2`: a multicast resolver receives a Docker exception under `DenyPrivate`. | `adapter/docker/egress.go:200–232` accepted any IPv4 nameserver. | fixed (A2) [`8f6eb24`](https://github.com/victorzhuk/gohan/commit/8f6eb246e5407a2cacbd5aeafb6c3ef1407d738e) |

Totals: 2 fixed.

## Docker backlog reconciliation

| Sev | Finding | Evidence | State |
|---|---|---|---|
| low | `backlog-1`: package CDN access depends on host policy routing. | Docker conformance can use a host-provisioned package cache. | fixed (fixture documentation; not an adapter defect) [`e93e154`](https://github.com/victorzhuk/gohan/commit/e93e15446bfe53c86add5bf40adeb27730ed0ffd) |
| low | `backlog-2`: Docker permits link-local traffic under `AllowPrivate`. | `adapter/docker/egress.go:115` denies link-local before any private-range allowance. | refuted |
| medium | `backlog-3`: a lost create response can strand labelled resources. | `Enumerate` and `CloseByRef` recover unrecorded workloads and orphan helpers. | recorded (backlog) |
| low | `backlog-4`: the workload can transmit while rules are installed. | `adapter/docker/sandbox.go:135–161` installs the chain before starting the workload. | refuted |
| medium | `backlog-5`: malformed Docker limits silently fall back to no bound. | `adapter/docker/sandbox.go:207–231` omitted nonempty invalid CPU, memory, and disk limits. | fixed (A2) [`8f6eb24`](https://github.com/victorzhuk/gohan/commit/8f6eb246e5407a2cacbd5aeafb6c3ef1407d738e) |

Totals: 2 fixed, 1 recorded, 2 refuted.

## Runtime interoperability

| Sev | Finding | Evidence | State |
|---|---|---|---|
| high | `interop-1`: ADK graph folding emits incomplete tool calls and surfaces reasoning as text. | `adapter/adkgo/adkflow/graph.go:104–112`, compared with `adapter/eino/einoflow/graph.go:130–142`. | fixed (A4) [`4e5b242`](https://github.com/victorzhuk/gohan/commit/4e5b242b57400ecc821395ad3861c19502ea17d7) |
| high | `interop-2`: the ADK graph audit probe has no deadline and discards its error. | `adapter/adkgo/adkflow/graph.go:346–386`. | fixed (A4; node cancellation remains cooperative) [`4e5b242`](https://github.com/victorzhuk/gohan/commit/4e5b242b57400ecc821395ad3861c19502ea17d7) |
| medium | `interop-3`: graph export does not enforce the audit. | `FromWorkflow` and `FromRunnable` do not run `Check`. ADK marks governed nodes by name. | recorded (backlog) |
| medium | `interop-4`: Eino history drops all but the last tool result and loses text. | `adapter/eino/runtime.go:515–548`. | fixed (A5) [`4510d5f`](https://github.com/victorzhuk/gohan/commit/4510d5fc6fb77d7ace29657c38341bd80bfeac14) |
| medium | `interop-4b`: Eino history silently omits multimodal blocks. | `toSchemaMessages` has no image, audio, file, or document mapping. | recorded (backlog) |
| medium | `interop-5`: CEL can report caller deadline expiry as budget exhaustion. | `adapter/cel/cel.go:163–217`; Lispico distinguishes the parent context. | fixed (A6) [`53dc34a`](https://github.com/victorzhuk/gohan/commit/53dc34a8000eb5a1a4963af44bf2e5895baf9111) |
| low | `interop-6`: Eino uses different tool result shapes in live and replay paths. | Live passes envelope JSON. Replay retains the structured result. | recorded (backlog) |
| low | `interop-7`: both foreign runtimes discard checkpoint marshal errors. | `withCheckpoint`, for example `adapter/eino/runtime.go:98–101`. | recorded (backlog) |
| low | `interop-8`: ADK can report a stale suspension payload. | `adapter/adkgo/runtime.go:446–451`. | recorded (backlog) |

Totals: 4 fixed, 5 recorded.

## Wire security and scenario evidence

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | `secwire-1`: the default redirect behavior of a caller-supplied OpenAI HTTP client can replay the bearer key. | `adapter/openai/openai.go:70–73`, compared with `adapter/anthropic/anthropic.go:89–105`. | fixed (A7; explicit caller policies remain in force) [`3d5444a`](https://github.com/victorzhuk/gohan/commit/3d5444add7d716a689c2ccdc2bcf6eb7c4dacf70) |
| low | `secwire-2`: MCP schema validation rounds large integer inputs. | `adapter/mcp/internal/schema/validate.go:28–33`. | fixed (A8, integer literals within 64-bit range; dependency still stores schema bounds as `float64`) [`b6f7236`](https://github.com/victorzhuk/gohan/commit/b6f723673d105b13756a53f6c513878a46d669bf) |
| low | `secwire-3`: WebSocket handling lacks SSE's nil principal guard. | `ServeWebSocket` expects the host to supply `WithPrincipal`. | recorded (guard consistency) |
| low | `secwire-4`: an AG-UI client that stops reading can hold the run open. | `adapter/agui/ws.go:175–186` had no frame write deadline. | fixed (A9) [`e34412d`](https://github.com/victorzhuk/gohan/commit/e34412d87e72b12c8f27e419cdcb0ca64f959d1b) |
| low | `secwire-5`: OpenAPI models no security scheme. | `api/gohan.yaml`. | recorded (backlog; a generated security handler changes the API) |
| high (reviewer) | `qa-1`: M4 fails without live engines, and the older M4 archive note names four admitted rows. | The gate requires `task live:engines`. The 2026-11-26 note supersedes the older record. | recorded (no gate change) |
| medium | `qa-2`: `subflows.child-events` is still deferred despite offline coverage. | `openspec/scenarios.json:1314`. | fixed (C3) [`edd8308`](https://github.com/victorzhuk/gohan/commit/edd8308679592d7d98c46a20a72841fa091bb48b) |
| medium | `qa-3`: a store round-trip claims resume activation coverage. | `std/toolsearch/search_test.go:107`; the matching example still skips the unmet scenario. | fixed (C3; scenario remains deferred) [`edd8308`](https://github.com/victorzhuk/gohan/commit/edd8308679592d7d98c46a20a72841fa091bb48b) |
| low | `qa-4`: the overview does not render deferred scenarios or check them for drift. | `tools/spec_coverage.py:433–439`. | fixed (Q) [`cacf851`](https://github.com/victorzhuk/gohan/commit/cacf85135da9d4fdbbe9f6c6e88326afba0e52ee) |

Totals: 6 fixed, 3 recorded.

## Release evidence

Root `v0.4.2` published on 2026-11-30 at signed commit `f032459e9702904a9fb61ad0f16c8a040a529416`. The candidate and master push passed CI at that commit. The release workflow validated the tag, extracted the changelog notes and confirmed publication. [PR #5](https://github.com/victorzhuk/gohan/pull/5) · [PR CI](https://github.com/victorzhuk/gohan/actions/runs/46494784417) · [Performance](https://github.com/victorzhuk/gohan/actions/runs/46494784349) · [Master CI](https://github.com/victorzhuk/gohan/actions/runs/46496545608) · [Release workflow](https://github.com/victorzhuk/gohan/actions/runs/46498724142) · [Release](https://github.com/victorzhuk/gohan/releases/tag/v0.4.2).

On 2026-12-01 the tagged tree passed the workspace build and the security scan across 19 modules. All 15 eligible adapters passed isolated verification. The verifier skipped E2B because it requires live credentials and PostgreSQL because its hosted migration check was pending. The example tests, all 12 offline example runs and the standalone quickstart passed.

A fresh consumer fetched `v0.4.2` through `proxy.golang.org` with `GOWORK=off`, an empty module cache and no replacements. The proxy reported the tagged commit. `go mod verify` and `go build github.com/victorzhuk/gohan/...` passed. The tagged quickstart printed `Hello, quickstart!`. The module checksum was `h1:Kjrfog++O4Mi2A77adC0zhqsr+g1UL2ALgzrSBaqbc0=`. [Proxy record](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.2.info).

Root [`v0.4.3`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.3) published on 2026-12-02 at 07:35:14 UTC from signed commit `f355fb83d4a95aefc082e997930aa33b2772e711` (signer `FBAE8219ECC10794`). [PR #6](https://github.com/victorzhuk/gohan/pull/6), [master CI](https://github.com/victorzhuk/gohan/actions/runs/46744908897) and the [release workflow](https://github.com/victorzhuk/gohan/actions/runs/46833541519) passed at that commit. A fresh public Go proxy consumer verified and built the root packages and printed `Hello, quickstart!`. The [proxy record](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.3.info) reported the same commit. `Sum`: `h1:Z3+rj6BMWjCyNVkyVMquGJNqRZlR3ztPCirOdddV+UU=`; `GoModSum`: `h1:XMvz6VbTXbIlHOBwdsz2biHzOW5cWCopafw9lOg6hDw=`.

All eight adapter tags point to the same signed commit. Each release is neither a draft nor a prerelease, and release acceptance returned `noop`. Both workflow jobs passed on the first attempt. Root `v0.4.3` remains Latest. PostgreSQL and E2B remain untagged.

A consumer pass means the public proxy listed the exact version and its `.info` reported the commit and matching tag ref. Each fresh consumer used Go 1.27.4, `GOWORK=off`, an isolated cache and the public Go proxy without direct fallback. It tidied and verified dependencies, built all adapter packages and the consumer binary, and reported the listed root pin and adapter version without replacements. ADK Go and Eino consumers included `adkflow` and `einoflow`.

| GitHub release | Published (UTC, 2026-12-02) | Root pin | Verify and publish | Public consumer |
|---|---|---|---|---|
| [adkgo v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/adkgo/v0.1.1) | 15:10:19 | `v0.4.1` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910921613) | pass |
| [agui v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/agui/v0.1.1) | 15:10:25 | `v0.4.1` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910931329) | pass |
| [anthropic v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/anthropic/v0.1.1) | 15:10:51 | `v0.4.2` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910940712) | pass |
| [cel v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/cel/v0.1.1) | 15:11:11 | `v0.4.1` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910951296) | pass |
| [docker v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/docker/v0.1.1) | 15:14:07 | `v0.4.1` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910961872) | pass |
| [eino v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/eino/v0.1.1) | 15:11:16 | `v0.4.1` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910972329) | pass |
| [mcp v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/mcp/v0.1.1) | 15:11:13 | `v0.4.1` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910983529) | pass |
| [openai v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.1) | 15:10:58 | `v0.4.2` | [pass](https://github.com/victorzhuk/gohan/actions/runs/46910992957) | pass |

Proxy records use `https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/<name>/@v/v0.1.1.info`. The downloaded module and module-file checksums were:

| Adapter | `Sum` | `GoModSum` |
|---|---|---|
| adkgo | `h1:tpDnMySoz/AKE++9onXTFrOcimqhv4IygY7sYpv4BNQ=` | `h1:2BQahef/v2AqejU9pdQzWmygMUxPCdBnzDAYfEfSIIY=` |
| agui | `h1:1AdqgXe2CKc1ROU0WGQfIu4qyvvE7hEclDVZcGgVVy0=` | `h1:bbE2QatMNQnZP433H2b25pjwwmtlR1J0kl1mx6zJVUE=` |
| anthropic | `h1:E7NMWdRZ1H0hSDohacwQEaPOSIsKPMoMvlJ6v6vFu8M=` | `h1:T6PZtTHABAYlR0rn6/XxTlWcvPogmiJofymX5cnE8F8=` |
| cel | `h1:9jZjKZpESCHvMR5WKTrBKx11KlkYTKeuH7Lr/fWWges=` | `h1:GjCDcmhayFnQPg5VfgqwmBKViSTZ+VxLhA3UakbnifE=` |
| docker | `h1:4CvJvmtBca30sa9unq4UIlKXN6q4I3Y968hoxdzuPRo=` | `h1:sdJw19GriO1snvnO5UTmWVpLfSreOJw1Z8GxEwXzlw8=` |
| eino | `h1:UYnxQmurKo5brSKnfL0IsL83KFosy1Ac1WogOZwDr4M=` | `h1:bgrriqLo32AoVuzt5zrvjMT/HrOb9DqzqDiXi/S/reg=` |
| mcp | `h1:MWM+Fjbhdrv7JthmsWaLnS/GB3ivpMC1Um6H7Pi3B+w=` | `h1:1MFe0RHShn2ncEswGwXrQPXvnb5yb8EN2n2VmCUK4Ao=` |
| openai | `h1:aLNNjoM/t71oiS86yzmUO3rV/GMQ/GbpK4t3QPbgX/s=` | `h1:Rgyc4REiUsAs31ONBnoIKVz1qfNFeaxgWNYDm07z5xU=` |
