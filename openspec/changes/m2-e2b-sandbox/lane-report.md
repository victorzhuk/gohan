# Lane report: m2-e2b-sandbox

Acceptance floor for this apply round: everything authorable without a live sandbox. The
`adapter/e2b` module builds, its fixture tests cover the exec, file, env, timeout, snapshot
and egress paths, the repo gates pass, and the live conformance leg stays blocked. 13 of the
28 tasks are done and 15 stay unchecked with their blocked markers intact. A blocked task is
reported blocked, never passed. **No conformance run is claimed and no provider evidence
exists**: no E2B credential, API URL or sandbox domain is present in this repository or the
image.

Since the package was authored, E2B published the machine-readable wire contracts the
blocked tasks needed. They were read at `e2b-dev/E2B@main` on 2026-11-16:

- `spec/envd/envd.yaml` — envd OpenAPI: `/files` upload and download, the `AccessTokenAuth`
  header, the `/envs` surface.
- `spec/envd/process/process.proto` — the `process.Process` gRPC service: `Start` (server
  streaming), `SendInput`, `CloseStdin`, `SendSignal`, and every message shape.
- `spec/openapi.yml` — the control plane: the create/connect `Sandbox` schema
  (`envdAccessToken`, `domain`), `POST /sandboxes/{sandboxID}/snapshots` with
  `SnapshotInfo`/`SandboxSnapshotRequest`, and `SandboxNetworkConfig` (`allowOut`, `denyOut`,
  `dnsServers`, `allow_internet_access`).

The data plane is therefore implemented offline against a documented protocol instead of a
sentinel, on the same footing task 2.2 set for the control plane. The blocked checkboxes stay
unchecked because a documented shape is not an observed one.

## Delivered

| Task | State | Evidence |
|---|---|---|
| 1.1 Module | done | `adapter/e2b/go.mod`: `go 1.27.1`, one direct requirement `github.com/victorzhuk/gohan v0.2.0`, no `replace`, no third-party E2B dependency; `go.sum` holds only the root module |
| 1.2 Wiring | done | `go.work` carries `use ./adapter/e2b`; `Taskfile.yml` carries the E2B leg in `spec:coverage`, `spec:gate`, `test`, `test:race` |
| 1.3 Configuration | done | `adapter/e2b/client.go`: key from `WithAPIKey` or `E2B_API_KEY`, base URL from `WithAPIURL`/`E2B_API_URL`/`https://api.e2b.app`, domain from `WithSandboxDomain`/`E2B_SANDBOX_URL`/`E2B_DOMAIN`, `ErrNoCredential` on an empty key, `X-API-Key` on every control-plane request; `TestClientConfig` |
| 2.1 Data-plane spike | authored, blocked | `adapter/e2b/envd.go`: in-house client — `/files` REST with `X-Access-Token`, and gRPC-over-Connect on `process.Process` with the JSON codec (`Start` server-streaming with 5-byte envelopes, unary `SendInput`/`CloseStdin`/`SendSignal`). `TestEnvDSpike` performs the live round-trip and skips without `E2B_API_KEY` and `E2B_TEMPLATE` |
| 2.2 Control plane | done | `adapter/e2b/client.go`: create, connect, pause, kill, list with paging, network update; 401/404/409 wrap `ErrUnauthorized`/`ErrNotFound`/`ErrConflict`, transport failures stay untyped; `TestControlPlaneClient` |
| 3.1 `Open` | done | `adapter/e2b/sandbox.go`: empty ref creates from the configured template with `metadata: {"gohan.adapter": "e2b"}`, the network block per D4, and the envd client built from `domain`/`envdAccessToken`; a non-empty ref goes in the template position; 404 wraps `ErrNotFound` and names the ref; `ErrNoTemplate` before any request; `TestOpen` |
| 3.2 `Exec` | authored, blocked | `adapter/e2b/workspace.go`: `Start` with `process.cmd`/`args`/`envs`/`cwd`, start-event-gated `SendInput`+`CloseStdin`, `data.stdout`/`data.stderr` accumulation until `end`, `Truncated: false`, non-zero exit as a result, transport failure as an error; `TestExec` |
| 3.3 `Put`/`Get`/`SetEnv`/`Close` | authored, blocked | `adapter/e2b/workspace.go`: `POST`/`GET /files?path=`, 404 → `ErrNotFound`, streamed download, accumulated env carried by the next exec, kill-once `Close`; `TestPutGet`, `TestSetEnv`, `TestClose`, `TestCloseAlreadyKilled` |
| 4.1 Deny-all | code landed in 3.1, blocked | zero policy sends `allow_internet_access: false` and no `network` block; `TestOpen`, `TestEgressPrivateRanges`. The task itself needs the live refusal observation |
| 4.2 Allowlist | authored, blocked | `networkForPolicy` sends `Egress.Allow` as `network.allowOut`; `Open` attaches the block when it carries rules; `TestEgressAllowlist`, `TestOpen`'s `non-empty allow sends allowOut` |
| 4.3 Private ranges | authored, blocked | `DenyPrivate` sends the nine private CIDRs as `network.denyOut` and strips literal private entries from `allowOut`; `AllowPrivate` sends neither; `TestEgressPrivateRanges` |
| 4.4 Observation sink | done | `adapter/e2b/recorder.go`: `RecordDenial` appends `stores.AuditEgressDenied`, `Reset` clears, `Kinds` returns a copy, no metric name; `TestEgressDenialObserved` |
| 5.1 Process timeout | authored, blocked | `adapter/e2b/workspace.go`: earliest of `ExecRequest.Timeout` and `MaxExecTime`, `SendSignal SIGNAL_SIGKILL` under a detached context, 2s grace drain for `end`, otherwise the timeout error; `TestExecTimeoutKill` covers both paths |
| 6.1 `Snapshot` | authored, blocked | `adapter/e2b/snapshot.go`: `POST /sandboxes/{id}/snapshots` with `{}` (documented default: full memory snapshot), ref = `snapshotID`; `TestSnapshotCreate` asserts the body, the ref, and that a later exec issues no control-plane request |
| 7.1 Durable resources | done | `adapter/e2b/resources.go`: `Enumerate` over `running` then `paused` with `nextToken` paging, filtered on the adapter marker; `CloseByRef` kills by identity and tolerates an already-killed sandbox; `ResourceRef` returns `gohan-e2b-sandbox:v1:<id>`; `TestResources` |
| 7.3 Lifecycle contract | done | the section below records the supplied E2B provider contract and its owner |
| 8.1 Binding | done | `adapter/e2b/sandbox_conformance_test.go` with one `sandboxtest.Sandbox(t, f)` call and a skip guard; `Factory`, `Probe`, `Recorder` and the `NetworkFixtureProvider` companion in `factory_test.go` |
| 8.3 No private id | done | `grep -c 'sandboxtest.Sandbox' adapter/e2b/sandbox_conformance_test.go` prints `1`; the four owned ids match nothing under `adapter/e2b` |
| 9.1 Static floor | done | `task lint` 0 issues on four legs; `task test` green on every module including the E2B leg; `task spec:gate` clean; `go -C adapter/e2b vet ./...` clean |
| 9.3 Validation | done | `openspec validate m2-e2b-sandbox --strict --no-interactive` reports the change is valid |
| 10.1 Report | done | this report |

## Data-plane path decision (O4, authoring half)

The envd client is implemented in-house over `net/http`. No third-party E2B dependency is
adopted and no gRPC or protobuf module is added: the provider's own SDK builds its envd
transport with `@connectrpc/connect/protocol-connect`, `useBinaryFormat: false` and
`acceptCompression: []`, so the wire is Connect with the JSON codec and needs no generated
stubs. What remains for the live spike is the observation the task asks for: the endpoint and
envd version, and confirmation that the provider accepts the JSON codec unchanged. If it does
not, the pre-decided fallback is grpc-go with stubs generated from the published proto.

Wire shapes the adapter sends and decodes, all from the published specs:

- envd base `https://49983-<sandboxID>.<domain>`; `X-Access-Token` on every envd request.
- Files: `GET /files?path=` returns the raw bytes; `POST /files?path=` with
  `application/octet-stream` uploads; relative paths resolve against the sandbox home.
- Exec: one Connect request envelope (`0x00`, big-endian length, JSON `StartRequest`) on
  `POST /process.Process/Start` with `application/connect+json`; responses are envelopes of
  flag `0x00` (a `StartResponse`) until the flag `0x02` end-of-stream, whose non-null `error`
  is a failure. `end.exitCode` uses the protojson name.
- `SendInput`/`CloseStdin`/`SendSignal` are unary Connect calls with
  `application/json` bodies; the kill signal is the enum name `SIGNAL_SIGKILL`.

## Blocked

None of the rows below is passed. Each names the exact condition that unblocks it; the
repository-side half is recorded in the `applied:` note on the task.

| Task | Unblock condition |
|---|---|
| 2.1 Data-plane spike | one live sandbox: the endpoint, envd version and kill semantics observed, and `Exec`/`Put`/`Get` proven through them |
| 3.2 `Exec` | the same live run: envd accepts the `Start` shapes and the exec result is observed |
| 3.3 `Put`/`Get`/`SetEnv`/`Close` | the same live run: a real file round-trip and the accumulated environment reaching a real exec |
| 4.1 Deny-all | one live sandbox to observe that `allow_internet_access: false` refuses the dial and name resolution |
| 4.2 Allowlist | one live sandbox plus the O2 confirmation that a non-empty `allowOut` implies default-deny |
| 4.3 Private ranges | one live sandbox plus O2 (domain resolves private) and O3 (a provider-controlled RFC1918 endpoint) |
| 5.1 Process timeout | one live sandbox: `MaxExecTime` expiry observed killing the process, and whether `end` follows SIGKILL |
| 6.1 `Snapshot` | one live sandbox: a snapshot created and the source handle still executing afterwards |
| 6.2 Snapshot survival | one live sandbox: files restored through `Open` on a snapshot ref after the sandbox was killed |
| 6.3 Missing ref | one live sandbox: an unknown snapshot ref erroring and opening no fresh workspace |
| 6.4 Snapshot retention | one live sandbox: snapshots persisting until explicitly removed |
| 7.2 Reclamation | one live sandbox: a sandbox left by a simulated dead pod enumerated and killed by the next pod |
| 8.2 Suite run | an E2B credential, the reconciled network fixture and provider evidence |
| 8.4 Conformance leg | the same three: until then `archive/2026-10-12-m2-sandbox-adapter-conformance` task 5.4 stays blocked |
| 9.2 Coverage per id | the observed live run, so the four ids can be matched with a non-zero count |

## Static acceptance

- Module builds and vets: `go -C adapter/e2b build ./...` and `go -C adapter/e2b vet ./...`
  exit 0; `gofmt -l adapter/e2b` prints nothing.
- Fixture tests: `go -C adapter/e2b test -timeout 2m ./...` green. Covered behaviour:
  `TestClientConfig`, `TestControlPlaneClient`, `TestOpen`, `TestExec`, `TestPutGet`,
  `TestSetEnv`, `TestClose`, `TestCloseAlreadyKilled`, `TestExecTimeoutKill`,
  `TestSnapshotCreate`, `TestResources`, `TestEgressDenialObserved`, `TestEgressAllowlist`,
  `TestEgressPrivateRanges`, and the envd wire fixtures (`TestNewEnvdClientBase`,
  `TestEnvDGet`, `TestEnvDGetNotFound`, `TestEnvDPut`, `TestEnvDStartStream`,
  `TestEnvDEndStreamError`, `TestEnvDUnexpectedFlag`, `TestEnvDUnary`, `TestEnvDEmptyBase`).
- Behaviour proof: `TestExec` asserts argv, cwd, envs, the stdin path and a non-zero exit as
  a result; `TestExecTimeoutKill` asserts the `SendSignal SIGNAL_SIGKILL` body, the
  post-kill result and the grace-expiry error; `TestSnapshotCreate` asserts the `{}` body and
  that the source handle stays usable; `TestOpen` asserts the create body's `network` block.
- Skip guards: `TestSandboxConformance` and `TestEnvDSpike` both skip in short mode and
  without a credential, and print the reason.
- Lint: `task lint` reports 0 issues on the root, `examples` and `adapter/redis` legs,
  including the postgres query lint.

## Verification floor

| Command | Result |
|---|---|
| `go -C adapter/e2b build ./...` | exit 0 |
| `go -C adapter/e2b vet ./...` | exit 0 |
| `go -C adapter/e2b test -timeout 2m ./...` | ok |
| `go -C adapter/e2b test -timeout 2m ./... -v -run 'TestExec\|TestPutGet\|TestSetEnv\|TestExecTimeoutKill\|TestSnapshotCreate\|TestEgressAllowlist\|TestEgressPrivateRanges'` | PASS |
| `go -C adapter/e2b test -timeout 2m ./... -v -run 'TestSandboxConformance\|TestEnvDSpike'` | SKIP, credential reasons printed |
| `gofmt -l adapter/e2b` | no output |
| `task lint` | 0 issues on four legs |
| `task test` | green on the root module, every adapter module and `examples`, including `adapter/e2b` |
| `task spec:gate` | `registered=820 subtests=2989 covered=771 missing=49 missing_in_scope=0 unregistered=0 failed_legs=0` |
| `openspec validate m2-e2b-sandbox --strict --no-interactive` | change is valid |

## Blocked admission

- **Credential and endpoint — absent.** No `E2B_API_KEY`, `E2B_API_URL`, `E2B_SANDBOX_URL`
  or `E2B_DOMAIN` exists in the repository or the image, and no E2B dependency exists in any
  `go.mod`.
- **O2 — network rule grammar.** Documented, not observed. `allowOut` takes CIDRs, bare IPs
  or domains and allowed entries take precedence; `denyOut` takes CIDRs and bare IPs only;
  `allow_internet_access: false` equals `denyOut: 0.0.0.0/0`. Two questions stay live:
  whether a non-empty `allowOut` alone implies default-deny, and whether a domain that
  resolves to a private address bypasses `denyOut`.
- **O3 — cloud fixture shape.** `NetworkFixture` fails construction: no provider-controlled
  RFC1918 endpoint is reachable from a cloud sandbox. This is the suite's designed signal for
  an unreconciled fixture, not a skip.
- **O4 — data-plane client path.** Decided and implemented in-house (above); the live
  observation remains.
- **O5 — sandbox TTL versus run budget.** No create `timeout` is sent and the published proto
  has no per-exec timeout, so the adapter's own deadline is the only one. The mapping from
  `RunLimits.MaxSandboxSeconds` is still unconfirmed.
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
- `networkConfig` carries no `dnsServers` field: nothing in the adapter sets it, and the
  provider's default nameserver applies whenever `allowOut` names a domain. Adding an
  unwired field would be dead surface.
- The kill grace window is a fixed 2s constant. The task text says "return the `ExecResult`
  rather than hang"; whether `end` arrives after `SIGKILL` is a live observation, and both
  paths are covered offline.
- Design D6's pause claim is corrected to the published snapshot semantics: the source
  sandbox keeps running in both memory modes, so no resume-before-exec machinery exists.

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
- The image carries no `golangci-lint` on `PATH`. Version v2.14.0 — the version CI pins —
  lives in the gitignored `bin/` and the lint leg runs with that directory on `PATH`.

## Open items

- **O1 — denial counter name.** Inherited from the conformance change: the adapter reports
  through the observation seam and asserts no metric name.
- **O2 — E2B network rule grammar.** Documented; the default-deny implication and the
  domain-resolves-private precedence still need one live confirmation before tasks 4.2 and
  4.3 leave blocked.
- **O3 — cloud fixture shape.** Needs a self-hosted E2B deployment or an amendment to the
  fixture companion's definition, owned by `m2-sandbox-adapter-conformance`.
- **O4 — data-plane client path.** In-house Connect-JSON decided; the live acceptance of the
  codec and the observed endpoint remain for task 2.1.
- **O5 — sandbox TTL versus run budget.** No create `timeout` is sent; the mapping from
  `RunLimits.MaxSandboxSeconds` is unconfirmed.
