# API compatibility

Normative process for `github.com/victorzhuk/gohan` and the `adapter/*` modules (ADR-0117).

## Versions and timeline

- The root module remains `v0.x`. M2 froze the documented port method sets (see below). The plan to tag `v1.0.0` at the M2 exit is retired (ADR-0173). Other breaking changes remain possible in `v0.x` and are listed in the changelog under *Breaking*.
- Each adapter is its own module with its own version line (`adapter/<name>/vX.Y.Z`). An adapter reaches `v1.0.0` when its conformance suite passes against core `v1`. An adapter's `go.mod` requires the lowest core version its conformance suite ran against.
- Release order is core, then adapters. `examples/` is a development workspace consumer. `go.work` is not the source of truth for released versions.
- Major bumps are reserved for overhauls, never for a single removal.

- Publication evidence, dated 2026-11-10 (ADR-0173): root `v0.2.0` published. `adapter/otel/v0.1.0` was the only published adapter tag at that point. The seven never-pushed local `v1.0.0` draft tags are retired. First adapter releases use `v0.1.0`; `adapter/otel` next publishes `v0.1.1`.
- Publication evidence, dated 2026-11-15: root `v0.3.0` published (`CHANGELOG.md` `[0.3.0]`, tag `v0.3.0` on origin, module-proxy entry).
- Publication evidence, dated 2026-11-29: root [`v0.4.0`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.0) and [`v0.4.1`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.1) published. Both versions build in a fresh module via the public Go proxy.
- Publication evidence, dated 2026-11-29: 15 adapter releases published on GitHub at `d10d9244b1ebee401e15931c172257f44dcd432a`; all 15 pass the [public consumer proof](review-2026-11-29-readiness-findings.md#adapter-publication). PostgreSQL and E2B received no tag.
- On 2026-11-30, root `v0.4.2` published at `f032459`. A fresh consumer downloaded that commit from the public Go proxy, built the root packages and ran the offline quickstart. [Release and consumer evidence](review-2026-11-30-final-grill-findings.md#release-evidence).
- On 2026-12-02, root [`v0.4.3`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.3) published at `f355fb8`. A fresh public Go proxy consumer built the root packages and ran the quickstart. [Release and consumer evidence](review-2026-11-30-final-grill-findings.md#release-evidence).
- On 2026-12-02, `adkgo`, `agui`, `anthropic`, `cel`, `docker`, `eino`, `mcp` and `openai` published `v0.1.1` at `f355fb8`. Fresh public Go proxy consumers passed for all eight. Anthropic and OpenAI pin root `v0.4.2`; the other six pin `v0.4.1`. PostgreSQL and E2B remain untagged. [Release and consumer evidence](review-2026-11-30-final-grill-findings.md#release-evidence).
- On 2026-12-03, root [`v0.4.4`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.4) published. The tag peels to `c45305f07d9f9abadb637b78e4edbe56d44bb272`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.4.info). See the [release notes](../../CHANGELOG.md#044---2026-12-03).
- On 2026-12-03, root [`v0.4.5`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.5) published. The tag peels to `d7b645f64b7d6e97b43f76a09d4d739317d7b6d4`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.5.info). See the [release notes](../../CHANGELOG.md#045---2026-12-03).
- On 2026-12-10, root [`v0.4.6`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.6) published. The tag peels to `e786f60c6d5ba11078af96b7670654fb7c456cd1`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.6.info). A fresh module ran `go get github.com/victorzhuk/gohan/core@v0.4.6` through the public Go proxy without direct fallback or a replacement. See the [migration notes](../../CHANGELOG.md#046---2026-12-10).
- On 2026-12-10, [`adapter/openai/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.2) published at `7511eea6d9e93b21ddb00252eddf8d622de19002`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/openai/@v/v0.1.2.info). A fresh consumer installed and built the adapter through the public Go proxy with root `v0.4.6`, no workspace, no direct fallback and no replacements.
- On 2026-12-10, [`adapter/eino/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/eino/v0.1.2) published at `561f80f9a3d7931e99c1878fa93d70a3c3a8741f`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/eino/@v/v0.1.2.info). A fresh consumer built both adapter packages through the public Go proxy with root `v0.4.6` and Eino `v0.9.23`, no workspace, no direct fallback and no replacements.
- On 2026-12-11, root [`v0.4.7`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.7) published. The tag peels to `4d91fbb3e54b0ad3bfa2e13c8559111f4778ed1f`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.7.info). A fresh module ran `go get github.com/victorzhuk/gohan/core@v0.4.7` through the public Go proxy without direct fallback or a replacement. See the [release notes](../../CHANGELOG.md#047---2026-12-11).
- On 2026-12-11, [`adapter/openai/v0.1.3`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.3) published at `4d91fbb3e54b0ad3bfa2e13c8559111f4778ed1f` and [`adapter/openai/v0.1.4`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.4) published at `6a189615ad734e8964d60b63d1b4b75c9868caeb`, matching the public Go proxy metadata ([v0.1.3](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/openai/@v/v0.1.3.info), [v0.1.4](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/openai/@v/v0.1.4.info)). A fresh consumer installed and built `v0.1.4` through the public Go proxy with root `v0.4.6`, no workspace, no direct fallback and no replacements.
- On 2026-12-12, [`adapter/anthropic/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/anthropic/v0.1.2), [`adapter/adkgo/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/adkgo/v0.1.2), [`adapter/httpapi/v0.1.1`](https://github.com/victorzhuk/gohan/releases/tag/adapter/httpapi/v0.1.1) and [`adapter/mcp/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/mcp/v0.1.2) published at `6a189615ad734e8964d60b63d1b4b75c9868caeb`, matching the public Go proxy metadata ([anthropic](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/anthropic/@v/v0.1.2.info), [adkgo](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/adkgo/@v/v0.1.2.info), [httpapi](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/httpapi/@v/v0.1.1.info), [mcp](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/mcp/@v/v0.1.2.info)). Fresh public Go proxy consumers built all four without workspace, direct fallback or replacements; Anthropic and ADK Go pin root `v0.4.6`, and HTTP API and MCP pin root `v0.4.1`.
- On 2026-12-13, root [`v0.4.8`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.8) published. The tag peels to `54604ded7119e1bb4130b7c767f5892f622eef51`, matching the [public Go proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.8.info). A fresh module ran `go get github.com/victorzhuk/gohan/core@v0.4.8` through the public Go proxy without direct fallback or a replacement. See the [release notes](../../CHANGELOG.md#048---2026-12-13).
- On 2027-01-01, root [`v0.4.9`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.9) published. The tag peels to `2dc16a6550c1c4bd2efd14de73d9b11ae383cb56`. A fresh module installed `github.com/victorzhuk/gohan/core@v0.4.9` through the public Go proxy. See the [release notes](../../CHANGELOG.md#049---2027-01-01).

The [published OpenAI `v0.1.4` manifest](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/openai/@v/v0.1.4.mod) requires root `v0.4.6`. It carries unary completions, streaming usage observation and negative reported token count handling on top of the `v0.1.2` stream wire repair, streamed tool-call and usage validation (`0017a98`), and rejection of invalid rate-limit reset delays (`280eed7`).

Per-adapter pins, verifier-required roots and statuses are recorded in [architecture §5](architecture.md#5-repository-layout-and-modules). Run `just adapters-verify -- -list` to inspect the current verifier inventory.

`examples/` remains a development workspace consumer, not a release baseline. Its workspace dependencies do not establish an independent release verdict.

## Ports and handles

Every exported interface is one of three kinds, recorded in `docs/design/types.md`:

- **Port** — implemented by users or adapters (`Model`, `Tool`, `Decider`, `SessionLog`, `Runs`, `Checkpoints`, `Journal`, `AuditLog`, `EventLog`, `OutputStore`, `NotesStore`, `Sandbox`, `Workspace`, `Waker`, `CredentialSource`, `ContextProvider`, `Runtime`, `Stepper`, and the rest). From `v1` a port never gains, loses or changes a method. New capability arrives as a **new optional interface** discovered by type assertion, and the spec that introduces it states core's behaviour when the assertion fails. `storetest` and `conformance.*` exercise both paths. `PreemptedLister` (`stores`) and `MemoryStore` (`working-state`) are the first two.

`stores.CheckpointRuns` is the newest optional `Runs` surface: `SuspensionToken` reads the current suspension token, and `ResumingCheckpoint` fences lease acquisition by that token. The `Runs` method set remains unchanged.

`stores.SessionRetentionReader` is an optional `SessionLog` surface: `RetentionSession` reads one session's metadata for the eviction recheck. `SessionRetentionLister` keeps `RetentionSessions` alone (ADR-0249). A session log without the reader is skipped for run eviction whole, with no error; session purges, event expiry and backend maintenance still run.

`gohan.SessionRunFinder` (package `github.com/victorzhuk/gohan/core`) and `stores.SessionLeaseProbe` are optional `Runs` surfaces reached by type assertion. Finder precedence: when `RunForSession` is present its liveness decision is authoritative, and `ActiveRun` accepts a locally held candidate only when the returned run ID matches; a store without the finder falls back to the local run index and `RunActive`. Probe precedence: where lease inspection controls progress (`Cancel`, `TakeOver`, session delete, fork, erasure and the workspace-cleanup claim), `SessionLease` is authoritative; a probe error propagates and the operation refuses without falling back to the bool-only `SessionLeaseActive` path. A store without the probe keeps the bool-only behavior, and neither surface adds a method to `Runs`.

`stores.SessionErasureDependent` on a `SessionDependent` and `stores.RunErasureCompleter` on `Runs` are optional surfaces reached by type assertion. A dependent without the first follows the ordinary cascade during erasure. A run store without the second keeps no run record.

The sandbox lifecycle work (ADR-0168) adds no method to any port: `Sandbox` and `Workspace` keep their exact method sets, and the growth is the optional `types.SandboxHandles` coordinator port and the optional `stores.SessionWorkspaceMeta` surface (with its `SessionWorkspaceOwnerGuard` seam and `ImportWorkspaceMeta` operation), each discovered by type assertion with core's absent-assertion behaviour stated in its capability spec. `stores.Checkpoint` gains only the additive `WorkspaceGeneration` field, which its zero value preserves.
- **Handle** — implemented by gohan only and called by users (`Conversation`, `Flow[In, Out]`). Handles may gain methods in a minor release. Users do not implement handles; `testkit/gohantest` ships the fakes.
- **Vocabulary** — a sealed interface only gohan's own value types implement (`types.Block`, `types.Event`). Users match on it and never implement it; the types index records kind `vocabulary` and no port method set (ADR-0220).

Before `v1` a port may still change, but every growth is expressed as an optional interface from the start so the pattern is real, not aspirational.

## Functions, structs, options

- Behaviour is extended with functional options (`Option`, `notes.Option`, …) or new functions; signatures never change within a major.
- New behaviour within a major is opt-in; defaults do not change.
- Exported value structs in every module (`core`, `std`, `adapter/*`) are *not comparable, keyed literals only*: fields may be added when the zero value preserves behaviour. The first growth of a struct not yet documented so is listed under *Breaking* with the unkeyed-literal note.
- Sentinel errors and error types are part of the API: their identity is stable; their messages are not.

### Egress proxy routing correction (security)

`Client`, `WithProxy` and `Option` keep their exact signatures. Both `http` and `https` proxy schemes remain supported. A supported proxy route now connects to the destination address the client policy validated; proxies that reject IP-destination request targets fail explicitly, and `ErrEgressProxyUnsupported` remains the error for an unsupported proxy mode. Rolling back to the previous proxy-side-DNS source reopens the proxy-DNS and CGNAT destination vulnerabilities; it is not a security-preserving fallback (ADR-0170, `docs/adr/0170-governed-call-authority-and-runtime-repair-baseline.md`).

### Standard model chain default correction

The standard model chain binds fallback without `WithEndpointChain`. Each candidate runs through the canonical endpoint pipeline. Stack model middleware wraps the flow chain, and an endpoint chain supplied with `WithEndpointChain` wraps the selected candidate's terminal. A stack admission hook supplies the same per-attempt admission for routed calls and direct recipe calls.

This restores the documented standard chain rather than adding an opt-in policy. It changes no port or option signature. See [ADR-0238](../adr/0238-repair-routing-breaker-hedge.md).

## Approval and journal fingerprint transition

An ordinary approval receipt authorizes only its recorded session, run, argument generation, call ID, tool and complete arguments. It is not a reusable session grant. A scoped approval uses a subject-keyed, time-bounded grant instead. Resume checks eligibility and current policy, including scopes, exclusions, separation and each recorded quorum vote; an ineligible decision leaves the token pending.

New approval and journal fingerprints carry the `exact-v1:` prefix and canonicalize numbers by their exact decimal values. Legacy rounded scoped grants do not match and must be renewed. New journal lookup treats a legacy fingerprint only as an unresolved-intent candidate: it reuses the entry and its key only when the complete stored arguments prove an exact match. Missing, unreadable or unequal evidence is refused.

Drain old side-effect workers before transferring ownership to the new fingerprint format. Do not mix old and new intent lookup indefinitely. Before rollback, drain new workers and preserve journal records; old fingerprint lookup must not resume uncertain new-format intents.

## Deprecation

- `// Deprecated: use X.` is the one comment that is not a *why* and is still allowed (Go tooling reads it).
- A deprecated symbol survives at least two minor releases in `v0` and for the whole `v1` line.

## Gate

- `just api-check` compares each root or adapter module with its baseline using separate, module-aware `go/types` graphs. The baseline is the module's newest stable tag that is reachable from HEAD and does not point at HEAD. A tag on the candidate commit or on a later commit is never a baseline. It reports generic method removals and inferred variable type changes, and permits additive fields under the keyed-struct rule. Incompatibilities are reported without failing for `v0` and fail at `v1` or later. A module with no baseline is skipped with a note, and the recipe fails when no module was compared.
- A release run exports `RELEASE_TAG`. The released module is compared unless the release is its first. Any other missing baseline is skipped with a note.
- The compatibility contract requires detection of package-path-qualified imported type identity changes. Unrelated load errors must fail comparison.
- Only the verified published `adapter/otel/v0.1.0` baseline may receive a historical correction. Its tag and root `v0.1.0` must peel to the same release commit. The correction changes root `v0.0.0` and its workspace replacement to published root `v0.1.0` in a temporary comparison copy, prints the exception and changes no other dependencies.
- `just adapters-verify` checks isolated copies with `GOWORK=off` and requires the published root named in `expectedRoots` (`tools/adapterverify/main.go`). See [architecture §5](architecture.md#5-repository-layout-and-modules) for the current pins and statuses. The verifier rejects replacements and module-graph errors, checks `go mod tidy -diff`, downloads and verifies dependencies, and requires copied manifests to remain byte-identical. Each required conformance entry point must pass. A default sweep that skips a pending or blocked module reports an incomplete result. An explicit `-mod` request for one exits nonzero, and `-list` prints the inventory without verifying. CI's `release-verify` job runs the same recipe with Docker fixtures. Verification does not publish anything, and the historical comparison correction does not apply.
- `just api-check` regenerates `adapter/httpapi/gen` from `api/gohan.yaml` with ogen v1.25.0 in an isolated temp directory and fails on any missing, unexpected or divergent generated file, naming a divergent route; a missing document or generation failure also fails; the tagged-module comparison is unchanged; the check needs module-proxy access.
- `just spec-types` records the kind of every interface and emits the `## Port method sets` table in `docs/design/types.md`, with declared and shipped sets marked `match`, `not shipped` or `drift`. It fails when a port with both a normative declaration and a shipped interface gains or loses an explicit method; only `drift` fails, while `not shipped` stays green. The shipped set comes from `go run ./tools/apicheck -dump-ports` over the root module, so the recipe requires the Go toolchain. For a port whose requirement states it MUST be owned by an import path, the run also requires the shipped interface in that package and each declared method's full signature; a wrong owner or a wrong signature fails the run.

## v1-candidate (M0.5)

Core types and ports are declared **v1-candidate** in `docs/design/api-review-m0-5.md` (2026-10-05, after the three offline acceptance processes passed). What that means and does not mean:

- The port method sets, the handle shapes (`Conversation`, `Flow[In, Out]`), the sentinel and typed error set, and the optional-interface growth pattern are fixed in shape and intended to survive into `v1.0.0`. Ports grow only through new optional interfaces whose absent-assertion behaviour the introducing spec states.
- The root remains `v0.x`. The M2 port freeze does not prohibit other breaking changes. See the *Breaking* sections in `CHANGELOG.md`.
- Illustrative-tier types may still change before the freeze; v1-candidate covers the normative tier's shape and the process.
- `just api-check` regenerates `adapter/httpapi/gen` from `api/gohan.yaml` with ogen v1.25.0 in an isolated temp directory and fails on any missing, unexpected or divergent generated file, naming a divergent route; a missing document or generation failure also fails; the tagged-module comparison is unchanged; the check needs module-proxy access.
- The `spec-types` port-method-set clause is implemented in M4: it compares explicit method membership in normative port declarations with shipped interfaces and exits nonzero on `drift`; a port with no shipped interface stays `not shipped`. `just api-check` covers removal and signature drift against the port's tag.

## M2 freeze

M2's exit criteria passed, so the shapes recorded as v1-candidate above are frozen. The `v1.0.0` tags cut at that exit were never pushed and are retired as drafts (ADR-0173); the tag plan and the observed transcript below are their historical record. The stance is recorded at `openspec/changes/archive/2026-11-08-m2/tasks.md:63`: the port shapes recorded in the three first-wave designs are settled before the freeze — `runtime.Runtime` unchanged, `runtime.AgentRun` grown only when two shipped backends need it, `State.Backend` the only backend state carrier, `StepGranularity` two values, the sandbox port and `SecretResolver` as declared.

### Frozen port shapes

| Port | Declared method set | Ships at | Stance |
|---|---|---|---|
| `runtime.Runtime` (embeds `runtime.Stepper`) | `Start`, `Step`, `Name`, `Granularity` | `core/runtime/runtime.go:62-67` (`Stepper` `:55-58`) | unchanged |
| `runtime.AgentRun` | value struct: `Model`, `Tools`, `Assemble`, `History`, `Input`, `Save`, `ModelEffect`, `BatchEffect`, `Mode` | `core/runtime/runtime.go:83-97` | grown (`ModelEffect`, `BatchEffect`) only when two shipped backends need it |
| `runtime.State.Backend` | `[]byte`, the only backend-specific state carrier | `core/runtime/runtime.go:36` | the only backend state carrier |
| `runtime.StepGranularity` | two values: `GranularityEffect`, `GranularityTurn` | `core/runtime/runtime.go:70-75` | two values |
| `types.Sandbox` | `Open` | `core/types/sandbox.go:71-73` | as declared |
| `types.Workspace` | `Exec`, `Put`, `Get`, `SetEnv`, `Snapshot`, `Close` | `core/types/sandbox.go:77-84` | as declared |
| `types.SecretResolver` | `Resolve` | `core/types/secret.go:8-10` | as declared |

Every row names a `core/...` file:line that ships its method set. Growth beyond these sets arrives only as a new optional interface reached by type assertion (`WorkspaceLister`, `SandboxResources`, `SandboxHandles`, `stores.SessionWorkspaceMeta`), as the section above records, never as a new method on a frozen port.

### Historical: per-module `v1.0.0` tag plan (retired local drafts)

This table and the transcript below record the retired local drafts, not published release identity. See ADR-0173 for the superseding identity.

The `api-check` recipe in [`justfile`](../../justfile) visits `.` and `adapter/*`. Release order is root, then adapters; each adapter's precondition is its conformance suite green against core `v1`. The current-baseline cell records the tag the API check printed for that module before the freeze.

| Module dir | Module path | Current baseline | Freeze tag | Precondition |
|---|---|---|---|---|
| `.` | `github.com/victorzhuk/gohan` | `v0.1.0` | `v1.0.0` | M2 gate `missing_in_scope=0` |
| `adapter/anthropic` | `github.com/victorzhuk/gohan/adapter/anthropic` | none | `adapter/anthropic/v1.0.0` | conformance suite green against core `v1` |
| `adapter/docker` | `github.com/victorzhuk/gohan/adapter/docker` | none | `adapter/docker/v1.0.0` | conformance suite green against core `v1` |
| `adapter/eino` | `github.com/victorzhuk/gohan/adapter/eino` | none | `adapter/eino/v1.0.0` | conformance suite green against core `v1` |
| `adapter/openai` | `github.com/victorzhuk/gohan/adapter/openai` | none | `adapter/openai/v1.0.0` | conformance suite green against core `v1` |
| `adapter/otel` | `github.com/victorzhuk/gohan/adapter/otel` | `adapter/otel/v0.1.0` | `adapter/otel/v1.0.0` | conformance suite green against core `v1` |
| `adapter/postgres` | `github.com/victorzhuk/gohan/adapter/postgres` | none | `adapter/postgres/v1.0.0` | conformance suite green against core `v1` |
| `adapter/e2b` (conditional) | `github.com/victorzhuk/gohan/adapter/e2b` | none | `adapter/e2b/v1.0.0` | only when `m2-e2b-sandbox` lands |

`adapter/e2b` has not landed (`m2-e2b-sandbox` is open), so the freeze cuts seven tags and leaves that row conditional: the module carries no version line and no tag yet, exactly as the loop's `[ -f "$dir/go.mod" ] || continue` guard reports.

### Historical: `examples/` exclusion at the freeze

The `api-check` recipe in [`justfile`](../../justfile) visits only `.` and `adapter/*`, so the `examples` module has no version line to baseline and carried no tag after the freeze. The `examples-test` and `examples-run` recipes in the same file are its witnesses. The `tools/apicheck` loader skips any directory that holds its own `go.mod` (`tools/apicheck/main.go:205-244`), so a root run reports no `examples/**` or `adapter/**` symbol under the root module.

### Historical: observed `api:check` at the retired drafts

`timeout 5m task api:check` at the frozen HEAD:

```
api:check: github.com/victorzhuk/gohan: diffing HEAD against v1.0.0
api:check: github.com/victorzhuk/gohan: exported API compatible with v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/anthropic: diffing HEAD against adapter/anthropic/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/anthropic: exported API compatible with adapter/anthropic/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/docker: diffing HEAD against adapter/docker/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/docker: exported API compatible with adapter/docker/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/eino: diffing HEAD against adapter/eino/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/eino: exported API compatible with adapter/eino/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/openai: diffing HEAD against adapter/openai/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/openai: exported API compatible with adapter/openai/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/otel: diffing HEAD against adapter/otel/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/otel: exported API compatible with adapter/otel/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/postgres: diffing HEAD against adapter/postgres/v1.0.0
api:check: github.com/victorzhuk/gohan/adapter/postgres: exported API compatible with adapter/postgres/v1.0.0
```

Seven `diffing HEAD against <module>/v1.0.0` lines and zero `no tag yet, skipped (no baseline to diff against)` lines (five before the freeze).

## Third wave v0 API inventory (ADR-0220)

Baseline: `a1832a0`, the last pre-wave commit. The comparison covers all 18 release modules in `go.work`, including untagged adapters. It excludes `examples`. No module was created in the wave. Additions count exported Go names, including methods and names in internal packages. They exclude test declarations, comment changes and fields added to existing structs. Removals and incompatible signatures come from `apicheck` against the same commit.

| Module | Added | Removed | Changed signatures |
|---|---:|---:|---:|
| Root | 28 | 4 | 1 |
| `adapter/adkgo` | 1 | 0 | 1 |
| `adapter/agui` | 0 | 0 | 0 |
| `adapter/anthropic` | 0 | 0 | 0 |
| `adapter/cel` | 0 | 0 | 0 |
| `adapter/docker` | 0 | 0 | 0 |
| `adapter/e2b` | 0 | 0 | 0 |
| `adapter/eino` | 1 | 0 | 1 |
| `adapter/httpapi` | 0 | 0 | 0 |
| `adapter/jev` | 0 | 0 | 0 |
| `adapter/langfuse` | 0 | 0 | 0 |
| `adapter/lispico` | 0 | 0 | 0 |
| `adapter/mcp` | 0 | 0 | 0 |
| `adapter/openai` | 0 | 0 | 0 |
| `adapter/openfeature` | 0 | 0 | 0 |
| `adapter/otel` | 0 | 0 | 0 |
| `adapter/postgres` | 2 | 0 | 0 |
| `adapter/redis` | 0 | 0 | 0 |
| **Total** | **32** | **4** | **3** |

### Added

Root module, grouped by package:

- `adapter/internal/sse` (new): `ErrFrameTooLarge`, `Frame`, `Frames`, `MaxFrame`.
- `core/chains`: `Attempt`, `AttemptFrom`, `NewAttempt`, `UsageCost`, `WithAttempt`, `(*Attempt).Meter`, `(*Attempt).Metered`, `(*Attempt).Serve`, `(*Attempt).Served`, `(*LimitsState).SubtreeCost`.
- `core/permission`: `ErrGrantRefused`.
- `core/stores`: `ErrCompactionConflict`, `ErrCompactionPayload`, `SessionLeaseProbe`, `(*MemoryRuns).SessionLease`.
- `core/types`: `ParseRetryAfter`.
- `internal/attemptkey` (new): `Key`.
- `std`: `WithEndpointChain`.
- `std/redact`: `KeySource`, moved from `core/types` with the same method.
- `std/retry`: `Eligibility`, `Eligible`.
- `testkit/storetest`: `AuditCompactionRefusals`, `EventCompactionRefusals`, `SessionCompactionRefusals`.

Adapters: `adapter/adkgo` and `adapter/eino` each add `(*Runtime).DecodeBackend`. `adapter/postgres` adds `(*Runs).SessionLease` and `(*SessionLog).Owner`.

### Removed

- `core.ResumePreempted`: call `Conversation.Resume(ctx, token, Continue())`.
- `gohan.ValidateProviderKeys` (`core`): now unexported. `Build` validates configured platform keys for models that implement the validator.
- `core/types.KeySource`: use `std/redact.KeySource`.
- `std/hedge.WithLedger`: hedge usage charges the ledger carried by the call context.

### Changed signatures

| Symbol | Before | After |
|---|---|---|
| `std/redact.New` | `func(types.KeySource, ...redact.Option) *redact.Redactor` | `func(redact.KeySource, ...redact.Option) *redact.Redactor` |
| `einoflow.FromRunnable` | `func[In, Out any](*gohan.Stack, compose.Runnable[In, Out]) gohan.Flow[In, Out]` | `func[In, Out any](compose.Runnable[In, Out]) gohan.Flow[In, Out]` |
| `adkflow.FromWorkflow` | `func[In, Out any](*gohan.Stack, *workflow.Workflow) gohan.Flow[In, Out]` | `func[In, Out any](*workflow.Workflow) gohan.Flow[In, Out]` |

ADR-0219 removes the stack parameter from both graph constructors. Each removal and signature change has a *Breaking* entry in `CHANGELOG.md`.

### Sentinel identity

`std/permission.ErrGrantRefused` previously held a distinct error value. It now shares the new `core/permission.ErrGrantRefused` sentinel. Both revisions expose it as `error`, so this is an identity change, not a signature change. The changelog records it separately.
