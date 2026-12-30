## 11. Testing strategy

- The `justfile` is the command inventory (`just` or `just --list`). `just test` and `just test-race` run the nineteen workspace legs (`LEGS` in `tools/spec_legs.py`) in `-short` mode. `just test-full` runs `-tags full` for `adapter/postgres`, `adapter/redis` and `examples` only. `just spec-gate` runs the nineteen legs and adds `-tags full` for `adapter/postgres` and `adapter/redis` (`FULL_LANE_LEGS`).
- `gohantest.ScriptedModel`: canned turns (text, tool calls, errors, per-chunk delays), assertions on received requests.
- `gohantest.Recorder` / `Replayer`: each model call is keyed by `hash(assembled request)` + profile `Version` (prefix-stable assembly keeps keys stable across unrelated edits); streams are recorded as timed chunk sequences and replayed under `synctest`. Modes: `Strict` (key must match, else the test fails with the first differing block), `ByTurn` (match by turn index and tool names when prompts were edited deliberately), `Rerecord`. Cassettes live in `t.ArtifactDir()`-relative fixtures and record the model version they came from.
- `evals` (contract in `openspec/specs/release/`): SHA-pinned datasets, delta gating with hard-block/review bands, judge ×3 median with spread flag, pairwise shadow runner, `Import(sessionID)` through the `Redactor`, online sampler; plus tolerance-band assertions (`>= baseline - tolerance`), `pass@k` and `pass^k`, trajectory assertions on tool sequences, structured-field checks; LLM-backed judges are `Decider`s with temperature 0, enum/boolean output through constrained decoding, pinned `Version`, and a sampled human-label comparison job.
- Conformance suites: `conformance.Runtime`, `conformance.Chain`, `conformance.Flow`, `conformance.Model`, `storetest.*`; adapters run them in their module tests. `conformance.Model(t, newModel, fixtures)` replays a fixture set every provider adapter ships (recorded responses for 429 with `Retry-After`, 5xx, 401, 400, context overflow, retired model, no-usage response, `max_tokens` truncation mid tool call, unmodelled block, explicit cache markers) and asserts the provider adapter contract in `openspec/specs/model/`: error classes, `RetryAfter`, `Usage` incl. cached/cache-write tokens, `ModelVersion` and `Estimated`, delta ordering, complete `ToolUse`, truncation marking, cancellation within 100 ms, `Idle` timeout, `Raw` round-trip, declared fidelity honoured, iterator contract.
- Round-trip property tests for message converters and other pure codecs use `pgregory.net/rapid`, a test-only dependency of the root module (ADR-0222). Depguard denies it outside test files.
- Put one property per `Test<Subject><Property>Property` function in `<subject>_property_test.go`, with one `rapid.Check`. Keep rapid generators beside their property. Depguard denies `pgregory.net/rapid` outside `_test.go` files, so duplicate a generator on purpose when two packages need it. Do not use subtests: the spec gate reads a two-part dotted subtest name as a scenario ID.
- Record the residual risk that example tests and deterministic end-to-end runs cannot cover economically in the change's design. Explain any restriction on generated inputs next to the generator, such as wire normalization of nil slices or JSON-stable `any` values.
- Start with the cheapest oracle that detects the defect: no panic or hang on arbitrary input, codec round trip, agreement between front-ends, an independent reference implementation, or invariance under changes that preserve meaning. A clean run is a reason to widen the generator.
- Seeds are random by default: `-short` runs 20 generated cases per property, otherwise 100. CI runs the deep sweep, `just test-properties`, on every push and pull request, with 1000 draws per property by default. To set the draw count, run `just test-properties 50` with the desired count in place of `50`. On failure, rapid prints a replay command (`go test ./<pkg> -run '^<Test>$' -rapid.seed=<n>`) and saves a minimized case under the package's ignored `testdata/rapid/` directory. It replays that file on later runs. After the fix, add the shrunk case as an example, then remove the fail file. Coverage-guided search: `go test ./std/internal/yamlmini -run '^$' -fuzz '^FuzzParse$' -fuzztime 30s -parallel 2`.
- Scenario tests for S1–S4 in `examples/excursions` are the acceptance suite of the spec.
- Real-provider integration tests behind a build tag; load test for S3 in a separate pipeline.
- `TESTS_USE_PODMAN=true` runs the container legs (postgres stores, redis stores, examples) over rootless Podman instead of Docker: the Podman socket resolves from `PODMAN_SOCKET`, then `$XDG_RUNTIME_DIR/podman/podman.sock`, then `/run/user/<uid>/podman/podman.sock`; only still-empty `DOCKER_HOST` (as `unix://<socket>`) and `TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE` are set, existing values are kept, and a missing socket fails fast with the hint `systemctl --user enable --now podman.socket`. Ryuk stays enabled by default; `TESTCONTAINERS_RYUK_DISABLED=true` is the fallback when the reaper cannot start.
- Scenario binding: each scenario ID in `openspec/scenarios.json` is the exact name of its covering subtest; by default that subtest is the only owner, and an approved multi-owner entry in `openspec/scenario_bindings.json` (`CONTEXT.md`) lists the packages and test paths that may also carry it. `just spec-coverage` reports missing and unregistered IDs. It shares the nineteen-leg producer in `tools/spec_legs.py` with `just spec-gate`. Both use `-p 2`. The gate also runs PostgreSQL and Redis with `-tags full` and defaults to `M4`. Pass a milestone as the first argument to override it, for example `just spec-gate M1`.
- A full M4 run needs a container runtime. Start the disposable Kafka, Temporal, and Zeebe instances with `just live-engines`, export the six `LIVE_*` assignments it prints, then run `just spec-gate`. Use `just live-engines-down` even if the gate fails. `ci.spec` handles setup and teardown. A skipped live test does not satisfy its binding.
- The Python gate tools under `tools/` support CPython 3.12. The [Ubuntu 24.04 LTS release notes](https://documentation.ubuntu.com/release-notes/24.04/#toolchain-upgrades) state that Python defaults to 3.12, so 3.12 is the stable baseline of the `ubuntu-latest` runners; `ci.spec` installs it with `actions/setup-python` before any Python use. The baseline selects the interpreter and is not evidence by itself: `just tools-test` must pass on CPython 3.12.
- Use `t.Parallel()` and `t.Cleanup()` throughout, except that rapid properties run serially. Use `synctest` for harness-time tests (budgets, timeouts, heartbeats). For memory store-time tests, use `stores.WithMemoryRunClock` and `stores.WithMemoryCheckpointClock` (`postgres.WithClock` overrides `clock_timestamp()` for tests). Store-time tests are separate from harness-time tests (`stores` *Two clocks*). Conformance checks goroutine leaks. `gohantest` uses hand-written fakes.
- Recovery contract tests cover an empty consumed `Continue()`, obsolete tokens, pending human approval, and run stores without `CheckpointRuns` (`TestRecoveryContract`). `TestRecoveryEventTail` checks a second conversation's `Attach` and completion writes after reaper cancellation. `TestRuntimeFinishError` checks that a failed terminal write emits an error, not `Done`; `TestRuntimeResumeToolBudget` checks cumulative admissions and prepaid calls across resume and recovery.
- Provider composition acceptance uses controlled `httptest` HTTP SSE through `Build` and `NewNativeConversation` for provider scenarios. The Eino identity scenario uses `Build` and `NewForeignConversation` with a controlled model. Where conversation success cannot expose iterator state, public `Generate` tests cover finality and cancellation residuals, including `synctest` silent cancellation and response-body close counters.
- Shipped-fixture wire-boundary tests assert raw fixture boundaries independently of the provider decoder, so a decoder false positive cannot validate its own input.
- The admitted full-workspace race sweep uses `-p=2`, `-parallel=2` and `GOMAXPROCS=2`, including all four affected adapter packages: `adapter/anthropic`, `adapter/openai`, `adapter/eino` and `adapter/eino/einoflow`.
- Network acceptance runs real forwarding peers under controlled divergent DNS: the client and the proxy resolve hostnames independently, a raw wire observer records the absolute request target and `Host` header before `net/http` parses them, and HTTPS leaves use distinct proxy and destination certificate identities under one ephemeral fixture CA in bounded subprocesses. The network-global fixtures mutate package-level resolution seams, so the network tests run serially (`-p=2 -parallel=2`) with bounded, verified cleanup. `go test ./std/egress -run '^TestNetworkPinningScenarios$'` covers the `tools.cgnat-destination-denied`, `tools.proxy-destination-pinned` and `tools.proxy-tls-authority-preserved` leaves, and `go test ./std/egress -run '^TestEgressCGNATPolicy$'` covers the shared-address policy unit contract. `TestEgressProxyPinning`, `TestEgressProxyAuthority` and `TestEgressProxyLifetime` land with the proxy implementation chunk and pin the same contract at unit level: pinned dial to the validated address, CONNECT carrying the checked authority with original-host certificate verification, and lifetime release unchanged by the proxied path. Sandbox evidence stays in the `adapter/docker` acceptance suite; the network tests do not prove sandbox isolation.
- Package-level green results, fixture repairs and documentation changes are workspace verification, not independent release verification. `just api-check` and the spec gate belong to the parent milestone.
- Independent adapter release verification uses `just adapters-verify`. It copies each eligible adapter outside the workspace with `GOWORK=off` and requires the version its `go.mod` pins. It rejects replacements and module-graph errors, checks `go mod tidy -diff`, downloads and verifies dependencies, and requires copied manifests to remain byte-identical. An eligible module runs its full conformance, including the Docker sandbox and the `-tags full` store tests for PostgreSQL and Redis. Each required entry point must have a passing `go test -json` event. Full test legs use `-timeout 10m`, `-p 2` and `-parallel 2`. CI's `release-verify` job provisions the Alpine image and APK cache and sets a 45-minute aggregate deadline; the local default is 20 minutes. Missing prerequisites fail verification. A default sweep skips pending and blocked modules and reports an incomplete result. PostgreSQL is pending after a hosted isolated migration test timeout. E2B remains blocked on a live credential and transport. See [architecture §5](architecture.md#5-repository-layout-and-modules) for all pins and statuses. A workspace pass cannot substitute for isolated verification. The recipe does not tag or publish.
- Container egress to `dl-cdn.alpinelinux.org` depends on the host's policy routing. Docker conformance provisions its base image from the host-side cache (`adapter/docker/scripts/fetch-apk-cache.sh`), so the fixture does not need that route.
- `just examples-test` checks examples as a development workspace consumer, separately from adapter release verification. The API comparison contract requires separate module-aware type graphs, imported-type identity detection and failure on unrelated load errors; see `docs/design/compatibility.md`.

### Telemetry export acceptance

- `telemetry.export-acceptance` in `std/telemetry` covers partial acknowledgements, same-ID retries, cancellation, and permanent and ambiguous outcomes.
- `telemetry.export-lifecycle` in `adapter/otel` covers bounded flush and shutdown, unresolved work, repeated shutdown, post-shutdown refusal, and worker cleanup. It also checks that borrowed providers remain usable and do not expose `TelemetryLifecycle`, unlike the owned pipeline.
- `telemetry.export-signal-fidelity` in `adapter/otel` covers span ancestry, timestamps and outcomes, metric instrument semantics, and destination rejection. Its rejection cases also live in `std/telemetry`.
- `telemetry.export-bounds-privacy` covers instrument limits in `adapter/otel` and admission bounds, content filtering, redaction and forbidden identity dimensions in `std/telemetry`.
- `telemetry.wal-corruption` and `telemetry.wal-capacity-ownership` in `std/telemetry` cover tail repair versus interior corruption rejection, exclusive flock ownership, atomic quota refusal without eviction, and reopen recoverability.
- `telemetry.wal-durable-restart`, `telemetry.wal-destination-cursors` and `telemetry.wal-content-erasure` in `std/telemetry` cover restart replay with stable IDs, divergent per-destination cursors, and crash-safe subject erasure.

### Online evaluation acceptance

- `TestReleaseOnline` in `std/evals` binds the exact IDs `release.online-bounded`, `release.online-unscored`, `release.online-provenance` and `release.online-calibration`. Deadline legs use `synctest`; focused tests must cover budget accounting, queue and worker bounds, retries and shutdown races under `-race`.
- The provenance fixture admits an evaluation to a spool with an unavailable destination, shuts it down, then reopens the same directory with a healthy destination. Replay must preserve both the export record ID and evaluation ID.


## Testkit shapes (illustrative tier — testkit is not a capability; names may change in task 29)

```go
// gohantest
func NewScriptedModel(profile gohan.ModelProfile, turns ...Turn) *ScriptedModel
func Text(s string) Turn
func ToolCall(name string, args any) Turn
func Fail(class gohan.ErrorClass) Turn
func Refuse() Turn
func Delay(d time.Duration) Turn
func WithUsage(u gohan.Usage) Turn
func (m *ScriptedModel) Requests() []gohan.ModelRequest

func Record(t *testing.T, real gohan.Model) gohan.Model
func Replay(t *testing.T) gohan.Model
// cassette: testdata/cassettes/<TestName>.json — {"version": "<profile version>", "calls": [{"key": "<sha256 of assembled request>", "chunks": [{"at_ms": 12, "chunk": {...}}, …], "usage": {...}}]}
// mode from GOHAN_CASSETTES = strict | byturn | rerecord (default strict)

func Flaky(m gohan.Model, plan FaultPlan) gohan.Model
type FaultPlan struct{ Every int; Class gohan.ErrorClass; AfterChunks int }
func LeakCheck(t *testing.T)

// conformance
type Harness interface {
	Run(ctx context.Context, input []types.Message) ([]types.Event, error)
	Observed() Observations
}
type Scenario string     // ScenarioPlainAnswer, ScenarioForeignTool, …
type Observations struct{ Steps, ToolCalls []string }
type Fixtures []Fixture
func DefaultFixtures() Fixtures

func Runtime(t *testing.T, newHarness func(Scenario) Harness)                // runtime.* scenarios
func Chain(t *testing.T, newHarness func(Scenario) Harness)                  // chains.* ordering scenarios
func Flow(t *testing.T)                                                     // flow.*, suspension.* scenarios
func Model(t *testing.T, newModel func(Fixture) types.Model, fixtures Fixtures) // model.status-to-class … model.raw-round-trip
func EmbedScenarios(t *testing.T, newEmbedder func(types.ModelProfile, Fixture) (types.Embedder, func() int), fixtures Fixtures) // model.embed-error-classes … model.embed-empty-refused
func TranscribeScenarios(t *testing.T, newTranscriber func(types.ModelProfile, Fixture) (types.Transcriber, func() int), fixtures Fixtures) // model.transcribe-error-classes

// storetest — each suite takes a factory, not a store, so a fresh instance
// per subtest is the suite's own business
func SessionLog(t *testing.T, factory SessionLogFactory)
func Checkpoints(t *testing.T, factory CheckpointsFactory)
func CheckpointsResumer(t *testing.T, factory CheckpointResumerFactory)
func Journal(t *testing.T, newJournal JournalFactory)
func Runs(t *testing.T, newRuns RunFactory) // RunFactory returns (RunStore, RunClock)
func AuditLog(t *testing.T, newLog AuditFactory)
func EventLog(t *testing.T, newLog EventLogFactory)
func Schemas(t *testing.T, factory SchemasFactory)
```

`storetest.Migrations` and `storetest.Bloat` ship in `testkit/storetest`: the bloat run checks p99 `Reserve` latency and dead-tuple bounds over 1,000 reserve/complete cycles in the short lane and 1,000,000 in the full lane, with autovacuum enabled and a process deadline.

Every suite runs the scenarios listed against its capability in `openspec/scenarios.json`, using subtest names equal to the IDs, so `just spec-gate` counts each adapter's conformance runs in that module's own test stream.

Performance gates are specified in `openspec/specs/performance/spec.md`.
