# Lane report: m2-e2b-sandbox

Acceptance floor for this apply round: the credential-free static half of the lane. The
`adapter/e2b` module builds, its fixture tests pass, the repo gates pass, and the live
conformance leg stays blocked. 13 of the 28 tasks are done and 15 stay unchecked with their
blocked markers intact. A blocked task is reported blocked, never passed. **No conformance
run is claimed and no provider evidence exists**: no E2B credential, API URL or sandbox
domain is present in this repository or the image.

## Delivered

| Task | State | Evidence |
|---|---|---|
| 1.1 Module | done | `adapter/e2b/go.mod`: `go 1.27.1`, one direct requirement `github.com/victorzhuk/gohan v0.2.0`, no `replace`, no third-party E2B dependency; `go.sum` holds only the root module. `go -C adapter/e2b build ./...` exits zero |
| 1.2 Wiring | done | `go.work` carries `use ./adapter/e2b`; `Taskfile.yml` carries the E2B leg after the Docker line in `spec:coverage`, `spec:gate`, `test`, `test:race`. `go work sync` and `task --list` exit zero; `task test` runs the leg; `task spec:gate` reports `missing_in_scope=0 unregistered=0 failed_legs=0` |
| 1.3 Configuration | done | `adapter/e2b/client.go`: key from `WithAPIKey` or `E2B_API_KEY`, base URL from `WithAPIURL`/`E2B_API_URL`/`https://api.e2b.app`, domain from `WithSandboxDomain`/`E2B_SANDBOX_URL`/`E2B_DOMAIN`, `ErrNoCredential` on an empty key, `X-API-Key` on every request; `TestClientConfig` |
| 2.2 Control plane | done | `adapter/e2b/client.go`: `POST /v2/sandboxes`, `POST /v2/sandboxes/{id}/connect`, `POST /sandboxes/{id}/pause`, `DELETE /sandboxes/{id}`, `GET /sandboxes?limit=100&state=&nextToken=`, `PUT /sandboxes/{id}/network`; 401/404/409 wrap `ErrUnauthorized`/`ErrNotFound`/`ErrConflict`, transport failures stay untyped; `TestControlPlaneClient` |
| 3.1 `Open` | done | `adapter/e2b/sandbox.go`: empty ref creates from the configured template with `metadata: {"gohan.adapter": "e2b"}` and `allow_internet_access: false` for the zero policy; a non-empty ref goes in the template position; 404 wraps `ErrNotFound` and names the ref; `ErrNoTemplate` before any request; `TestOpen` |
| 4.4 Observation sink | done | `adapter/e2b/recorder.go`: `RecordDenial` appends `stores.AuditEgressDenied`, `Reset` clears, `Kinds` returns a copy, no metric name; `TestEgressDenialObserved` |
| 7.1 Durable resources | done | `adapter/e2b/resources.go`: `Enumerate` over `running` then `paused` with `nextToken` paging at `limit=100`, filtered on the adapter marker; `CloseByRef` kills by identity, tolerates an already-killed sandbox, rejects an unknown prefix with `ErrUnknownRef`; `ResourceRef` returns `gohan-e2b-sandbox:v1:<id>`; no port method added; `TestResources` |
| 7.3 Lifecycle contract | done | the section below records the supplied E2B provider contract and its owner |
| 8.1 Binding | done | `adapter/e2b/sandbox_conformance_test.go` with one `sandboxtest.Sandbox(t, f)` call and a skip guard; `Factory`, `Probe`, `Recorder` and the `NetworkFixtureProvider` companion in `adapter/e2b/factory_test.go`; `go -C adapter/e2b vet ./...` clean; the run skips with its reason |
| 8.3 No private id | done | `grep -c 'sandboxtest.Sandbox' adapter/e2b/sandbox_conformance_test.go` prints `1`; the four owned ids match nothing under `adapter/e2b` (exit 1) |
| 9.1 Static floor | done | `task lint` 0 issues on four legs; `go build ./...` clean; `task test` green on every module including the E2B leg; `task spec:gate` clean |
| 9.3 Validation | done | `openspec validate m2-e2b-sandbox --strict --no-interactive` reports the change is valid |
| 10.1 Report | done | this report |

## Blocked

None of the rows below is passed. Each names the exact condition that unblocks it.

| Task | Unblock condition |
|---|---|
| 2.1 Data-plane spike | a live E2B sandbox: the envd endpoints, payload shapes and kill semantics recorded, and `Exec`/`Put`/`Get` proven through them (O4) |
| 3.2 `Exec` | the spike completed: `Exec` compiles into a real envd call |
| 3.3 `Put`/`Get`/`SetEnv` injection/`Close` | the spike completed: the accumulated environment actually travels to each exec |
| 4.1 Deny-all | a live sandbox to observe that `allow_internet_access: false` refuses the dial and name resolution |
| 4.2 Allowlist | a live sandbox plus the O2 confirmation that a non-empty `allowOut` implies default-deny |
| 4.3 Private ranges | a live sandbox plus O2 (rule grammar) and O3 (a provider-controlled RFC1918 endpoint) |
| 5.1 Process timeout | a live sandbox: `MaxExecTime` expiry observed killing the process group inside it |
| 6.1 `Snapshot` | a live sandbox: snapshot creation and the resume-before-exec after the provider pauses it |
| 6.2 Snapshot survival | a live sandbox: files restored through `Open` on a snapshot ref after the sandbox was killed |
| 6.3 Missing ref | a live sandbox: an unknown snapshot ref erroring and opening no fresh workspace |
| 6.4 Snapshot retention | a live sandbox: snapshots persisting until explicitly removed |
| 7.2 Reclamation | a live sandbox: a sandbox left by a simulated dead pod enumerated and killed by the next pod |
| 8.2 Suite run | an E2B credential, the reconciled network fixture and provider evidence |
| 8.4 Conformance leg | the same three: until then `archive/2026-10-12-m2-sandbox-adapter-conformance` task 5.4 stays blocked |
| 9.2 Coverage per id | the observed live run, so the four ids can be matched with a non-zero count |

## Static acceptance

- Module builds: `go -C adapter/e2b build ./...` exit 0.
- Fixture tests: `go -C adapter/e2b test -timeout 2m ./...` green; `TestClientConfig`,
  `TestControlPlaneClient`, `TestOpen`, `TestSetEnv`, `TestClose`, `TestCloseAlreadyKilled`,
  `TestSpikePending`, `TestResources`, `TestEgressDenialObserved` pass over `httptest` fakes.
- Behaviour proof: `TestOpen` shows `allow_internet_access: false` for the zero policy, the
  ref in the template position, and a 404 naming the ref while satisfying
  `errors.Is(err, ErrNotFound)`; `TestControlPlaneClient` asserts method, path, auth header
  and body for each of the six calls.
- Skip guard: `go -C adapter/e2b test -timeout 2m -v -run TestSandboxConformance ./...`
  prints `gohan: conformance run needs a live E2B credential; skipped` and reports `SKIP`.
- Lint: `golangci-lint run -c ../../.golangci.yml ./...` from `adapter/e2b` reports 0 issues.

## Verification floor

| Command | Result |
|---|---|
| `go -C adapter/e2b build ./...` | exit 0 |
| `go -C adapter/e2b vet ./...` | exit 0 |
| `go -C adapter/e2b test -timeout 2m ./...` | ok |
| `go -C adapter/e2b test -timeout 2m -v -run TestSandboxConformance ./...` | SKIP, credential reason printed |
| `go -C adapter/e2b test -timeout 2m -v -run 'TestOpen|TestControlPlaneClient' ./...` | PASS, all 16 subtests |
| `bin/golangci-lint run -c ../../.golangci.yml ./...` in `adapter/e2b` | 0 issues |
| `go work sync` | exit 0 |
| `task --list` | exit 0, four E2B legs present |
| `go build ./...` | exit 0 |
| `task lint` | 0 issues on all four legs |
| `task test` | green on the root module, every adapter module and `examples`, including `adapter/e2b` |
| `task spec:gate` | `missing_in_scope=0 unregistered=0 failed_legs=0` |
| `openspec validate m2-e2b-sandbox --strict --no-interactive` | change is valid |

## Blocked admission

- **Credential and endpoint — absent.** No `E2B_API_KEY`, `E2B_API_URL`, `E2B_SANDBOX_URL`
  or `E2B_DOMAIN` exists in the repository or the image, and no E2B dependency exists in any
  `go.mod`. The client is in-house `net/http`; no third-party E2B package is adopted.
- **O2 — network rule grammar.** Whether a non-empty `allowOut` implies default-deny, what a
  `denyOut` entry may be, and how RFC1918/link-local destinations are expressed are all
  unconfirmed. `networkForPolicy` therefore returns `ErrEgressGrammarPending` for every
  policy other than the zero policy. No rule shape is invented.
- **O3 — cloud fixture shape.** `NetworkFixture` fails construction: no provider-controlled
  RFC1918 endpoint is reachable from a cloud sandbox. This is the suite's designed signal for
  an unreconciled fixture, not a skip.
- **O4 — data-plane client path.** `Exec`, `Put`, `Get` and `Snapshot` return the sentinel
  `errSpikePending`. The envd protocol is unknown until the spike; nothing is stubbed into a
  plausible-looking shape.
- **Response field names.** `sandboxID`, row `state`/`metadata` and `nextToken` are pinned by
  the `httptest` fixtures. They are not confirmed against the live API; the spike confirms
  them before the live tasks are claimed.
- **No provider evidence.** Nothing was run against E2B. No historical result, socket
  presence or credential presence establishes any leg.

## Owned ids

This adapter must pass four ids that it does not own. All four stay owned once by
`archive/2026-10-12-m2-sandbox-adapter-conformance`:

| Id | Owner |
|---|---|
| `sandbox.egress-denied` | `m2-sandbox-adapter-conformance` |
| `sandbox.egress-allowlisted` | `m2-sandbox-adapter-conformance` |
| `sandbox.exec-timeout` | `m2-sandbox-adapter-conformance` |
| `sandbox.egress-shares-policy-type` | `m2-sandbox-adapter-conformance` |

The binding file declares none of them; the suite names them once.

## Lifecycle provider contract

This lane supplies the E2B leg of the durable enumeration and close-by-resource-identity
contract that `archive/2026-10-12-m2-sandbox-lifecycle-resume` task 6.5 requests, complementing
the Docker leg `m2-docker-sandbox` supplies. `Enumerate` returns live sandbox identities in
both `running` and `paused` states and `CloseByRef` kills one by that identity. The lifecycle
change keeps the sweep wiring and the ADR that records the provider; the adapter only
supplies the interface. `Enumerate` never returns snapshots and `CloseByRef` never deletes
one, so snapshot retention stays explicit.

## Deviations from the authored task text

- `adapter/e2b/go.mod` pins `github.com/victorzhuk/gohan v0.2.0`, the version
  `adapter/docker/go.mod` pins today; the design's `v0.1.0` text is stale.
- The `Factory` lives in `factory_test.go`, mirroring `adapter/docker/factory_test.go`: a
  production `factory.go` would make the shipped package import `testing` and
  `testkit/sandboxtest`, and that package documents that production code never imports it.
- `Open` sends no `envVars` — the port states that `Open` carries no environment and `SetEnv`
  is the injection path — and no `timeout`, because the TTL mapping is O5.

## Decision record

The accept-new-work decision is `revisit-e2b-sandbox-static-half` (status accepted,
2026-11-16) in this workstation's `.spego` artifact store, which the repository keeps out of
version control: it amends `defer-e2b-sandbox-admission` so the credential-free static half
may land while the live half stays deferred on the unchanged unblock condition. This report is
the in-repo record of that decision.

## Environment notes

- `go work sync` also rewrites the `go.mod`/`go.sum` of seven sibling modules
  (`docker`, `eino`, `mcp`, `otel`, `postgres`, `redis`, `examples`) from version drift that
  predates this change — `adapter/otel` and `adapter/docker` disagree on the otel pin at
  `HEAD`. That collateral is reverted and not part of this change.
- The image carries no `golangci-lint`. Version v2.14.0 — the version CI pins — was built into
  the gitignored `bin/` for the lint leg.

## Open items

- **O1 — denial counter name.** Inherited from the conformance change: the adapter reports
  through the observation seam and asserts no metric name.
- **O2 — E2B network rule grammar.** Needs one live confirmation before the allowlist and
  private-range work leaves blocked.
- **O3 — cloud fixture shape.** Needs a self-hosted E2B deployment or an amendment to the
  fixture companion's definition, owned by `m2-sandbox-adapter-conformance`.
- **O4 — data-plane client path.** The spike records whether the in-house envd path or the
  pinned unofficial client is kept.
- **O5 — sandbox TTL versus run budget.** No create `timeout` is sent; the mapping from
  `RunLimits.MaxSandboxSeconds` is unconfirmed.
