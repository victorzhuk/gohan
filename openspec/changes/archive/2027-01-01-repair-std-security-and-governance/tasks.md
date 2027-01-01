# Tasks

## 1. Notice egress, provider keys, and HTTP egress

- [x] 1.1 Update `std/notify/notify.go` to enforce `WithEgressPolicy`/`d.client` on notice delivery and avoid 16-item head-of-line outbox starvation. Update `std/notify/webhook/webhook.go` to guard nil `client` and surface non-HTTP(S) schemes as `types.EgressDenied`. Enforce the lane policy for caller-supplied policy-resolved clients too: a non-binding Notifier or nil-binding result must not deliver through its original wiring (`notify.go:165-174,252`). Filter `Only`/backoff before claiming so a pass cannot reserve unrelated notices for the lease interval (`notify.go:188-227`, `core/stores/runs_notices.go:184-203`); keep due notices beyond a saturated head reachable. Denial tests must assert actual acknowledgement, not re-claim invisibility (`dispatcher_test.go:279`, `egress_policy_test.go:108`). Add negative SSRF and scheme tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/notify/...`.
- [x] 1.2 Update `std/keys/keys.go` so `EnvSource` and `MapSource` fail closed under `types.TenantKey` when principal is missing or `Tenant == ""`, and set non-secret `ProviderCredential.ID` in `EnvSource`. Add tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/keys/...`.
- [x] 1.3 Update `std/egress/client.go` to strip `Authorization`/`Cookie` against `via[0].URL` across multi-hop redirects, support IPv6 literals and explicit default ports in `hostAllowed`/`literalAllowed`, and bound the whole request + redirect + body read under one deadline. Add regression tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/egress/...`.

## 2. Skills and taint

- [x] 2.1 Update `std/skills/scripts.go`, `std/skills/fs.go`, and `std/skills/skills.go` to preserve validated relative paths and POSIX-quote shell args (or pass argv directly) in `run_skill_script`, re-verify pinned hashes in `runScript`, bound custom-source reads, refuse symlinked intermediate dirs in `fsSource`, fix `scriptRel`, trim `\r` in frontmatter delimiters, and honor explicit `WithTrust(Trusted)`. Bind pinned validation to the executed bytes: hash the same handle opened for execution, not a separate `Resource` open (`scripts.go:53-69`, `fs.go:140-160,315-330`); enforce intermediate-directory symlink refusal during open (`fs.go:176-192`). Add injection, symlink, pin, CRLF, and drift-between-load-and-exec tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/skills/...`.
- [x] 2.2 Update `std/taint/taint.go` to exclude `OriginSystem`/`OriginUser` before `truncateWindow`, intra-block-truncate oversized single blocks, reject empty strings and implement a rolling-hash `min`-byte index in `secretOccurs`, prefer nested `BlockOrigin()`, and fail closed on malformed JSON args. Scope the index to the turn, not per hook invocation (`taint.go:52-78`, `openspec/specs/taint/spec.md:46`); store segment positions so shared fragments do not rescan all remaining segments (`taint.go:211-234`). Add oversized-block, performance, multi-segment shared-fragment, and empty-string tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/taint/...`.

## 3. Guards and redaction

- [x] 3.1 Update `std/guard/{rules,origin,context,output,redaction}.go` to recurse into `Document`/`ToolResult`/`Reasoning`, lowercase `Rule.Contains`, remove `len(policy.Detectors) == 0` bypass, fix `Windowed.GuardStream` (safe `types.Text` assertion, no synthetic spaces, partial `<gohan:` prefix carry, idle timer on carry, fail-closed unknown `GuardAction`). Update `std/guard/output_test.go` fixtures expecting space joining and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/guard/...`.
- [x] 3.2 Update `std/redact/redact.go` to recurse into `ToolResult`/`Document`/`Reasoning`, store merged slice bytes for overlapping spans, and rehydrate in one deterministic pass with `strings.NewReplacer`. Translate custom-detector spans addressing nested `Document`/`ToolResult` children while preserving existing top-level coordinates (`redact.go:94-113,196-223`); the nested regression must cover configured policies, not only default detectors (`redact_test.go:237,393`). Add regression tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/redact/...`.

## 4. Notes, outputs, sandbox, tools, and toolsearch

- [x] 4.1 Update `std/notes/{notes,memory,consolidate}.go` to enforce `StageContext` guard (`gohan.guard.context_rejected`), check `RunInfoFrom` ok, remove `len(policy.Detectors) == 0` bypass, guard `blocks[0]`, fix `memory_write` (`args.ID`, `guards.Rewrite`, `WithRedaction`, `policy`), preserve `Origins` in `memory_read` and `Consolidation.Run`, and clamp `WithMaxNotes`/UTF-8/token truncation in `Notes.Provide`. Redact persisted `args.ID` and validate redacted JSON before writing RawMessage so built-in detectors cannot persist invalid JSON (`memory.go:167-185,222-228`, `core/stores/optional.go:121-125`, `openspec/specs/redaction/spec.md:110`). `memory_read` returns one entry with `OriginTool{memory_read}` and attached source origins, not per-origin duplicates with replaced provenance (`memory.go:230-248`, `openspec/specs/working-state/spec.md:71`); update `memory_test.go:174-193` to the contract shape. Preserve nested consolidation origins (`memory.go:63-74`, `consolidate.go:68`). `Notes.Provide` keeps every entity pseudonym form intact at the byte cap (`notes.go:224-242`, `redact.go:410-413`). Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/notes/...`.
- [x] 4.2 Update `std/outputs/{read_output,store_output}.go` to prevent `int64` overflow panic, cap returned page size to `MaxOutput`, and truncate on UTF-8 rune boundaries outside `<gohan:secret:...>` markers. Preserve the normative full-read and exact-range contracts (`openspec/specs/tools/spec.md:353,545`, `openspec/specs/working-state/spec.md:161`): an unqualified `read_output(ref)` returns full content and a qualified range returns the requested slice; page caps apply to paged views with overflow served through the output store, not by trimming unqualified reads (`read_output.go:84-107`). Reconcile `examples/data-analyst/main_test.go:188-221` with the restored contract. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/outputs/...`.
- [x] 4.3 Update `std/sandbox/{sandbox,percall,persession,secrets,handles,output}.go` to cap `read_file`, close workspaces under `context.WithoutCancel` + timeout, sort overlapping secrets longest-first, redact `blocks`/count `pubErr` on `perSession` `Publish` error, narrow `Handles` locking and fix `Release`, and pass tool/tel + `OriginModel` in `spiller.spill`. Separate the file-read safety ceiling from the inline cap so ordinary files above the inline cap spill to the output store and return a ref (`sandbox.go:231-242`, `output.go:37-40`, `openspec/specs/sandbox/spec.md:93`); update the oversized witness (`sandbox_test.go:135-156`). Complete Release's durable cleanup record under a detached bounded context like Sweep (`handles.go:210-220,259-263`); witness the cleanup record, not only Close (`handles_test.go:495-522`). Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/sandbox/...`.
- [x] 4.4 Update `std/tool/exec/{exec,process}.go`, `std/tool/provider/provider.go`, and `std/toolsearch/{activation,search}.go` to sync `r.spec.Timeout`, check `waitErr == nil` before `ctx.Err()`, guard nil `cmd.Argv`, clone returned slices, distinguish absent `"active"` key in `Load`, avoid clobbering `cp.Data`, validate `registry != nil`, and cap `search_tools` output. Advertise the effective default timeout through `Spec.Timeout` for unset/negative inputs, not only positive overrides (`exec.go:71-90`); assert the advertised value, not the private runner field (`exec_test.go:272-275`). Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/tool/... ./std/toolsearch/...`.

## 5. Integration check

- [x] 5.1 Run `just lint` and `timeout 3m go test -timeout 3m -short -race -p 2 -parallel 2 ./std/notify/... ./std/keys/... ./std/egress/... ./std/skills/... ./std/taint/... ./std/guard/... ./std/redact/... ./std/notes/... ./std/outputs/... ./std/sandbox/... ./std/tool/... ./std/toolsearch/...`; record outputs and exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.

## Evidence

- revision: fc9c37154c (70 paths). `just lint` exited 0 across the
  workspace (0 issues; lintbudget 0 violations). The targeted race
  suite `go test -timeout 3m -short -race -p 2 -parallel 2` exited 0
  for std/notify, std/keys, std/egress, std/skills, std/taint,
  std/guard, std/redact, std/notes, std/outputs, std/sandbox,
  std/tool/..., and std/toolsearch.
- `just test` exited 0 across the root module, examples, and every
  adapter. `just spec` exited 0 at M4 with the disposable live
  engines: registered=1176 subtests=5740 covered=1175 missing=1
  (tools.activation-persists-across-resume, deferred_to post-v1),
  missing_in_scope=0, unregistered=0, failed_legs=0. Engines removed.
- The first `just spec` pass without live engines reported three
  missing_in_scope engines scenarios (crash-after-consume,
  duplicate-workers, redelivery-returns-the-same-result). The
  live-engine rerun covers them.
- `openspec validate repair-std-security-and-governance --type change
  --strict --no-interactive` exited 0.
- Caller adaptation: `core/stores` exports `ValidateMemoryValue` for
  the std/notes memory schema check; the data-analyst example adapts
  to the bounded `ReadOutput` page cap.
- grill6 review reopened 1.1, 2.1, 2.2, 3.2, 4.1-4.4, and 5.1 with follow-up clauses; 1.2, 1.3, and 3.1 hold. The first-round evidence above applies to revision fc9c37154c only. Follow-up findings: `docs/design/review-2027-01-01-grill6-findings.md`.
- Follow-up round revision: 25d0458b86 (28 paths). `just lint` exited 0
  (0 issues). The task 5.1 race suite exited 0 for all twelve package
  trees. `just test` exited 0. `just spec` exited 0 at M4 with the
  disposable live engines: registered=1176 subtests=5758 covered=1175
  missing=1 (tools.activation-persists-across-resume, deferred_to
  post-v1), missing_in_scope=0, unregistered=0, failed_legs=0. Engines
  removed. All reopened tasks closed with the grill6 clauses; witness
  logs in scratchpad/grill6/verify-final2.log.
