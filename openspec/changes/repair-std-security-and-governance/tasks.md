# Tasks

## 1. Notice egress, provider keys, and HTTP egress

- [ ] 1.1 Update `std/notify/notify.go` to enforce `WithEgressPolicy`/`d.client` on notice delivery and avoid 16-item head-of-line outbox starvation. Update `std/notify/webhook/webhook.go` to guard nil `client` and surface non-HTTP(S) schemes as `types.EgressDenied`. Add negative SSRF and scheme tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/notify/...`.
- [ ] 1.2 Update `std/keys/keys.go` so `EnvSource` and `MapSource` fail closed under `types.TenantKey` when principal is missing or `Tenant == ""`, and set non-secret `ProviderCredential.ID` in `EnvSource`. Add tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/keys/...`.
- [ ] 1.3 Update `std/egress/client.go` to strip `Authorization`/`Cookie` against `via[0].URL` across multi-hop redirects, support IPv6 literals and explicit default ports in `hostAllowed`/`literalAllowed`, and bound the whole request + redirect + body read under one deadline. Add regression tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/egress/...`.

## 2. Skills and taint

- [ ] 2.1 Update `std/skills/scripts.go`, `std/skills/fs.go`, and `std/skills/skills.go` to preserve validated relative paths and POSIX-quote shell args (or pass argv directly) in `run_skill_script`, re-verify pinned hashes in `runScript`, bound custom-source reads, refuse symlinked intermediate dirs in `fsSource`, fix `scriptRel`, trim `\r` in frontmatter delimiters, and honor explicit `WithTrust(Trusted)`. Add injection, symlink, pin, and CRLF tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/skills/...`.
- [ ] 2.2 Update `std/taint/taint.go` to exclude `OriginSystem`/`OriginUser` before `truncateWindow`, intra-block-truncate oversized single blocks, reject empty strings and implement a rolling-hash `min`-byte index in `secretOccurs`, prefer nested `BlockOrigin()`, and fail closed on malformed JSON args. Add oversized-block, performance, and empty-string tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/taint/...`.

## 3. Guards and redaction

- [ ] 3.1 Update `std/guard/{rules,origin,context,output,redaction}.go` to recurse into `Document`/`ToolResult`/`Reasoning`, lowercase `Rule.Contains`, remove `len(policy.Detectors) == 0` bypass, fix `Windowed.GuardStream` (safe `types.Text` assertion, no synthetic spaces, partial `<gohan:` prefix carry, idle timer on carry, fail-closed unknown `GuardAction`). Update `std/guard/output_test.go` fixtures expecting space joining and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/guard/...`.
- [ ] 3.2 Update `std/redact/redact.go` to recurse into `ToolResult`/`Document`/`Reasoning`, store merged slice bytes for overlapping spans, and rehydrate in one deterministic pass with `strings.NewReplacer`. Add regression tests and verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/redact/...`.

## 4. Notes, outputs, sandbox, tools, and toolsearch

- [ ] 4.1 Update `std/notes/{notes,memory,consolidate}.go` to enforce `StageContext` guard (`gohan.guard.context_rejected`), check `RunInfoFrom` ok, remove `len(policy.Detectors) == 0` bypass, guard `blocks[0]`, fix `memory_write` (`args.ID`, `guards.Rewrite`, `WithRedaction`, `policy`), preserve `Origins` in `memory_read` and `Consolidation.Run`, and clamp `WithMaxNotes`/UTF-8/token truncation in `Notes.Provide`. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/notes/...`.
- [ ] 4.2 Update `std/outputs/{read_output,store_output}.go` to prevent `int64` overflow panic, cap returned page size to `MaxOutput`, and truncate on UTF-8 rune boundaries outside `<gohan:secret:...>` markers. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/outputs/...`.
- [ ] 4.3 Update `std/sandbox/{sandbox,percall,persession,secrets,handles,output}.go` to cap `read_file`, close workspaces under `context.WithoutCancel` + timeout, sort overlapping secrets longest-first, redact `blocks`/count `pubErr` on `perSession` `Publish` error, narrow `Handles` locking and fix `Release`, and pass tool/tel + `OriginModel` in `spiller.spill`. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/sandbox/...`.
- [ ] 4.4 Update `std/tool/exec/{exec,process}.go`, `std/tool/provider/provider.go`, and `std/toolsearch/{activation,search}.go` to sync `r.spec.Timeout`, check `waitErr == nil` before `ctx.Err()`, guard nil `cmd.Argv`, clone returned slices, distinguish absent `"active"` key in `Load`, avoid clobbering `cp.Data`, validate `registry != nil`, and cap `search_tools` output. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/tool/... ./std/toolsearch/...`.

## 5. Integration check

- [ ] 5.1 Run `just lint` and `timeout 3m go test -timeout 3m -short -race -p 2 -parallel 2 ./std/notify/... ./std/keys/... ./std/egress/... ./std/skills/... ./std/taint/... ./std/guard/... ./std/redact/... ./std/notes/... ./std/outputs/... ./std/sandbox/... ./std/tool/... ./std/toolsearch/...`; record outputs and exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
