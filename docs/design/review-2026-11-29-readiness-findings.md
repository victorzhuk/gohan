# Readiness review findings, 2026-11-29

Baseline: signed root `88a827cbb6b8692e8ad36dbecb5c5a59a80bc0c9`. `A` refers to `harden-property-tests`. `B` refers to `publish-adapters-for-root-v0-4-1`. An open row names its planned resolution if one exists.

## Consumer proof

The public-proxy-only `v0.4.0` smoke used a fresh module with `GOWORK=off`, Go 1.27.4 and no replacements. `go mod download -json` reported `v0.4.0`, `Sum` `h1:8AKrz8SvUKib/V3mBxa4zIqIb4MIWsA2xU7wRTn5jPc=` and `GoModSum` `h1:XMvz6VbTXbIlHOBwdsz2biHzOW5cWCopafw9lOg6hDw=`. `go list -m` printed `v0.4.0 <nil>`. All `core`, `std` and `testkit` packages built. The quickstart printed `Hello, quickstart!`.

Run directory: `scratchpad/gohan-v040-consumer.bs6iGj9B/`. Download paths within it: `modcache/cache/download/github.com/victorzhuk/gohan/@v/v0.4.0.info`, `v0.4.0.mod` and `v0.4.0.zip` in that same directory. The extracted module was in `modcache/github.com/victorzhuk/gohan@v0.4.0`.

Root [`v0.4.1`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.1) was published on 2026-11-29 at signed commit `b4306cfdf90830413a5f17edc38ea0f8d7a5aa66`. The public proxy `.info` reported the same origin hash. The fresh public-only build from `scratchpad/gohan-v041-consumer.97T9Tglt/` in the release checkout reported `v0.4.1 <nil>`, built all `core`, `std` and `testkit` packages, and printed `Hello, quickstart!`. Module sum: `h1:YXUF3RAFxEmdutugzFL5g1gxXKMqsZnrghELoUcdsgo=`. Go module file sum: `h1:XMvz6VbTXbIlHOBwdsz2biHzOW5cWCopafw9lOg6hDw=`.

The local M4 gate covered all 939 scenarios. [PR CI](https://github.com/victorzhuk/gohan/actions/runs/46253387336), [PR performance](https://github.com/victorzhuk/gohan/actions/runs/46253387283), [master CI](https://github.com/victorzhuk/gohan/actions/runs/46254183672) and the [release workflow](https://github.com/victorzhuk/gohan/actions/runs/46258236840) passed at that SHA. The master spec job passed on one same-commit retry. Its first attempt reported a root package failure but did not retain the failing test output.

The baseline adapter inventory reported `jev`, `mcp`, `openfeature` and `otel` eligible, 12 pending and `e2b` blocked on live credentials and network transport.

### Adapter publication

All 15 tags peel to signed master commit `d10d9244b1ebee401e15931c172257f44dcd432a`. [PR CI](https://github.com/victorzhuk/gohan/actions/runs/46266722177), [performance](https://github.com/victorzhuk/gohan/actions/runs/46266722145), and [master CI](https://github.com/victorzhuk/gohan/actions/runs/46267771529) passed at that commit. The hosted sweep passed 15 and skipped PostgreSQL and E2B. The local M4 gate covered 939/939 scenarios.

Each GitHub release is neither a draft nor a prerelease. The latest release remains root `v0.4.1`. A consumer pass means the public proxy listed the exact tag version, `.info` matched the tagged commit, and a fresh module tidied and built every adapter package with root `v0.4.1` and the listed adapter version. `go list -m` reported `<nil>` replacements for both modules.

| GitHub release | Published (UTC, 2026-11-29) | Verify and publish | Public consumer |
|---|---|---|---|
| [adkgo v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/adkgo/v0.1.0) | 13:41:53 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268681891) | pass |
| [agui v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/agui/v0.1.0) | 13:41:44 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268692941) | pass |
| [anthropic v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/anthropic/v0.1.0) | 13:41:37 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268706470) | proxy `.info` returns 404 |
| [cel v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/cel/v0.1.0) | 13:41:49 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268717381) | pass |
| [docker v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/docker/v0.1.0) | 13:45:31 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268729570) | pass |
| [eino v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/eino/v0.1.0) | 13:43:01 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268741738) | pass |
| [httpapi v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/httpapi/v0.1.0) | 13:42:37 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268753032) | pass |
| [jev v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/jev/v0.1.0) | 13:43:01 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268763675) | pass |
| [langfuse v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/langfuse/v0.1.0) | 13:43:05 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268797198) | proxy `.info` returns 404 |
| [lispico v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/lispico/v0.1.0) | 13:43:42 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268835497) | proxy `.info` returns 404 |
| [mcp v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/mcp/v0.1.0) | 13:44:14 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268846422) | pass |
| [openai v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.0) | 13:43:58 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268857309) | pass |
| [openfeature v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/openfeature/v0.1.0) | 13:44:27 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268870080) | proxy list and `.info` return 404 |
| [otel v0.1.1](https://github.com/victorzhuk/gohan/releases/tag/adapter/otel/v0.1.1) | 13:44:25 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268925825) | pass |
| [redis v0.1.0](https://github.com/victorzhuk/gohan/releases/tag/adapter/redis/v0.1.0) | 13:45:10 | [pass](https://github.com/victorzhuk/gohan/actions/runs/46268944107) | pass |

The four 404 responses reported that the proxy could not reach GitHub. No direct-origin fallback was used. The proxy and consumer gates for these releases remain open.

## ConsumerReadiness

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | Install and release docs deny the published root (ADOPT-01 to ADOPT-03) | README Install and Modules, architecture §5, and the compatibility publication timeline now state the published root. Adapter publication entries still require tag and proxy evidence. | root wording fixed (B task 8.1) |
| medium | Additive-only after M2 contradicts v0.4.0 breaks (ADOPT-04) | Architecture §5 and the compatibility policy distinguish the port freeze from other v0.x breaks. | fixed (B task 8.1) |
| medium | Go floor bump and migration entries lack instructions (ADOPT-05, ADOPT-06) | The v0.4.0 changelog records Go 1.27.4 and the migration steps. | fixed (A task 5.1, B task 8.2) |
| medium | Quickstart offline wording omits build prerequisites (ADOPT-09) | README Quickstart distinguishes build prerequisites from offline execution. | fixed (B task 8.1) |
| medium | Exported default tables alias stack cfg (ADOPT-07) | `std/defaults.go:18`, `core/build_options.go:84-86` | accepted (documented data customized before `Build`) |
| medium | `skills.Wire` and nil options can panic (ADOPT-08) | `std/skills/skills.go:170`, `core/build.go:216`, `core/tool.go:181` | accepted (documented intent and caller error) |

Totals: 4 fixed, 2 accepted. Adapter publication documentation remains open.

## ConsumerSecurity

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | `DecodeJSON` has no size or step limit (F1) | `core/flowdef/flowdef.go:194` | fixed (A task 2.6, documentation) |
| medium | Tool arguments have no general byte or depth cap (F2) | `core/types/tool_args.go:27` | open (needs a tools spec decision) |
| medium | `ExplainHandler` serves prompts without auth (F3) | `std/explain_handler.go:12-37` | fixed (A task 2.6, documentation) |
| low | Unbounded skill file reads (F4) | `std/skills/fs.go:171,380` | open (operator-deployed tree, cap needs a skills spec decision) |
| info | Root expression budgets are opt-in (F5) | `std/flow/defcompile.go:212-217` | accepted (adapters enforce their own limits) |

Totals: 2 fixed, 2 open, 1 accepted.

## RapidOracle

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | The pinned manifest round trip cannot detect semantic drift (QR-02) | `std/manifest.go:45-69` | fixed (A task 3.2) |
| low | Documented token threshold is unasserted (N4) | `std/tokens/heuristic.go:22-27` | fixed (A task 3.7) |
| low | Frontend lacks a regression for both quoted sequence counterexamples (N6) | `std/flowdef/frontend_test.go` | fixed (A task 3.8) |
| info | `DecodeJSON` success path has no property (QR-09) | `decode_property_test.go` | accepted (stdlib decoding and unknown-field refusal, covered by A task 3.3) |

Totals: 3 fixed, 1 accepted.

## RapidGenerator

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | Three enum generators draw undefined values (QR-01) | `message_property_test.go:63`, `manifest_property_test.go:65,67` | fixed (A tasks 3.1, 3.2) |
| low | Message generator excludes numbers and control characters (N5) | `message_property_test.go:13-49`; pins confirm `Meta` numbers decode as `float64` and nil `Blocks` decode as a non-nil empty slice | fixed (A task 3.1) |
| low | Retry loops, unreachable `Fatalf` and inconsistent file name (QR-03 to QR-05) | `std/flowdef/frontend_property_test.go`, `std/internal/yamlmini/yamlmini_property_test.go` | fixed (A tasks 3.3, 3.4) |
| low | Shared-generator rule conflicts with depguard (QR-06) | `docs/design/testing.md:9`, `.golangci.yml` `rapid-test-only` | fixed (A task 4.3) |
| low | CI runs 20 draws and no deep sweep (QR-08) | `task test:properties` passed all 16 properties at 1000 draws each; the release PR ran the same step successfully | fixed (A tasks 4.1, 4.2) |
| info | Recursive `any` generators have no hard depth bound (QR-07) | `message_property_test.go:40-49` | accepted (probabilistically bounded, as in `std/state`) |

Totals: 5 fixed, 1 accepted.

## CodecGaps

| Sev | Finding | Evidence | State |
|---|---|---|---|
| medium | YAML and JSON disagree on fractional numbers (N1) | `parseScalar` and `TestFrontendJSONAndYAMLAgreeProperty` with generated floats | fixed (A tasks 2.4, 3.3) |
| medium | `canonicalSchema` rounds doc numbers through `float64` (N2) | `core/flowdef/flowdef.go` `canonicalSchema` | fixed (A task 2.5) |
| low | Canonical flow JSON changed nil switch cases to an empty array | `TestFrontendCanonicalStableProperty`, seed `442202318932073749`; `TestCanonicalJSONPreservesNilSwitchCases` pins both forms | fixed (A task 3.3) |
| medium | `Parse` and `Decode` key grammars differ (N3) | `yamlmini.go:113`, `decode.go:53` | accepted (restricted front matter has its own contract, both fail fast) |
| low | Uncanonicalizable arguments share a fingerprint (gap-2) | `core/tool_fingerprint.go:27` | fixed (A task 2.2) |
| low | Taint report order depends on map iteration (gap-7) | `std/taint/taint.go:72`, `native_conversation.go:229` | fixed (A task 2.3) |
| info | Candidate properties: redact round trip, cache key framing, checkpoint envelope, notice codecs (gap-3, gap-4, gap-5, gap-8) | `std/redact`, `std/cache`, `core/checkpoint_envelope.go`, `core/types/event.go` | open (not needed for this release) |

Totals: 5 fixed, 1 open, 1 accepted.

## Driver

| Sev | Finding | Evidence | State |
|---|---|---|---|
| low | `CanonicalJSONValue` has unbounded decimal expansion | `exact_json.go` `canonicalNumber`, journal, approval and fingerprint callers | fixed (A task 2.1) |
| low | Tool results with invalid UTF-8 are not validated | Validation is confined to tool arguments | open (needs a tools spec decision) |
| info | 16 adapters lack independent v0.4.x qualification | All 16 isolated `task adapters:verify -- -mod adapter/<name>` trials passed with root `v0.4.1` and no replacement. `e2b` retains `v0.2.0`; its live credential and transport are unavailable. | fixed (B task 6.2) |
| info | Docker fixture assumes a `go.work` ancestor | `adapter/docker/baseimage_test.go` uses the package-relative cache; `task adapters:verify -- -mod adapter/docker` passed from the isolated copy | fixed (B task 7.2) |
| info | PostgreSQL failed hosted release verification | [PR release verification](https://github.com/victorzhuk/gohan/actions/runs/46264818160/job/141352329072) hit the 10-minute Go test deadline in isolated `TestMigrations`; 15 adapters passed and E2B was skipped. Local isolated PostgreSQL verification passed. | withheld (B task 9.1); checkout retains root `v0.4.1`, no tag |

Totals: 3 fixed, 1 open, 1 withheld.
