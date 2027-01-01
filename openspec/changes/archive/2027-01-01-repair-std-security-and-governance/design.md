# Design

## Context

Every finding in this change violates an existing normative contract in `openspec/specs/` without needing new port signatures or ADR decisions. Keeping all 12 security/governance `std/` packages inside one non-overlapping package slice lets implementation proceed in parallel with `repair-std-telemetry-and-evals` and `repair-std-runtime-policies-and-recipes`.

`.openspec.yaml` sets `skip_specs: true` because no contract changes.

## Decisions

- **Notice egress binding:** In `std/notify/notify.go`, enforce the policy-built client through an explicit client-binding seam or check `egress.CheckURL` before `d.sink.Notify` so even a `webhook.Notifier` constructed with `http.DefaultClient` cannot bypass `WithEgressPolicy`. Surface non-HTTP(S) schemes from `webhook.Notify` as `types.EgressDenied` so `Dispatcher` settles immediately instead of retrying 72h.
- **Fail-closed `TenantKey`:** Both `EnvSource` and `MapSource` in `std/keys/keys.go` return `types.ErrNoPrincipal` when principal is missing and `types.ErrNoProviderKey` when `principal.Tenant == ""` under `types.TenantKey`. `EnvSource` sets `ProviderCredential.ID` to the resolved non-secret env variable name.
- **Origin-anchored redirect stripping:** `std/egress/client.go` compares every redirect hop against `via[0].URL` (scheme, host, effective port) and strips both `Authorization` and `Cookie` whenever any hop changes origin. Establish one outer request/response deadline shared across redirect hops. Parse IP literals and explicit default ports with `netip.ParseAddr`/`netip.ParseAddrPort` before host-pattern matching.
- **Skill script safety:** Preserve validated relative paths under `skill-scripts/<name>/<rel>` (reject `.`, `..`, `\`, NUL) and POSIX single-quote the path (or pass argv directly). Re-check `s.cfg.pinned[a.Name]` inside `runScript`, cap `io.ReadAll` with `readBounded`, refuse symlinked intermediate dirs in `fsSource`, trim `\r` in frontmatter delimiters, and honor explicit `WithTrust(Trusted)` (`s.cfg.trustSet`).
- **Taint window and scan performance:** Filter `OriginSystem`/`OriginUser` before `truncateWindow`. Truncate a single block larger than `MaxWindowBytes` to its tail/bounded bytes instead of dropping the whole window. Return `false` for empty strings in `secretOccurs` and build a rolling-hash `min`-byte index over the untrusted window. Fall back to raw-byte scanning when non-empty JSON args fail decode.
- **Nested guard/redaction parity:** Recurse into `Document`, `ToolResult`, and `Reasoning` blocks in `std/guard` and `std/redact`. Remove synthetic `' '` joining in `Windowed.GuardStream`, buffer trailing prefixes of `"<gohan:"`, guard `b.(types.Text)`, arm idle flush timer when `len(pending) > 0 || carry != ""`, and fail closed on unknown `GuardAction`. Map merged overlapping redaction spans to `original[m.start:m.end]` and rehydrate with `strings.NewReplacer` in one pass. Remove `len(policy.Detectors) == 0` short-circuits so default built-in detectors remain active.
- **Sandbox & tool bounds:** Cap `read_file` with `io.LimitReader(r, maxBytes+1)`. Always close workspaces with `context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)`. Deduplicate and sort secret values descending by length before building the replacer. Synchronize `Handles` per `(session, owner)` instead of holding global `h.mu` across I/O, keep `h.live` on `Close` failure, and remove the unclaimed `AbortWorkspaceCleanup` call.
- **Notes & outputs:** Guard `args.Notes` via `StageContext` (incrementing `gohan.guard.context_rejected`), check `RunInfoFrom` ok, guard both `args.ID` and `args.Value` in `memory_write`, honor `guards.Rewrite` and `WithRedaction`, propagate `Origins` in `memory_read` and `Consolidation.Run`, avoid `int64` overflow in `read_output`, and cap returned page size to `MaxOutput`.

## Verification

Run focused negative/regression tests per package under `-race` with outer timeouts (`timeout 2m go test -timeout 2m -race -p 2 -parallel 2 ./std/notify/... ./std/keys/... ./std/egress/... ./std/skills/... ./std/taint/... ./std/guard/... ./std/redact/... ./std/notes/... ./std/outputs/... ./std/sandbox/... ./std/tool/... ./std/toolsearch/...`), noting any sandbox-restricted `std/tool/exec` process-group tests separately for host verification, plus `just lint`.

## Grill 6 follow-up decisions

- **Explicit notice clients:** the caller-supplied policy-resolved client carries the same lane policy as `WithEgressPolicy`. Bind it through `ClientBinder` or check `egress.CheckURL` before delivery; refuse unbindable sinks rather than falling back to their original wiring. Filter `Only`/backoff before claiming so filtered lanes cannot reserve unrelated notices; denial witnesses assert acknowledgement.
- **Pinned execution bytes:** validation and execution share one handle (or hash the opened execution bytes), and symlink refusal holds during open. A changing source tree cannot substitute unchecked bytes between Load and exec.
- **Custom nested redaction:** configured detectors receive flattened nested text with span translation back to child coordinates; top-level custom-detector coordinates remain unchanged.
- **Memory write/read shape:** redact `args.ID`, keep persisted values valid JSON after redaction, and return one `memory_read` entry under `OriginTool{memory_read}` with attached source origins. Consolidation preserves nested origins. `Notes.Provide` preserves every pseudonym form the redactor emits.
- **Output contracts restored:** unqualified `read_output(ref)` returns full content and qualified ranges return the exact slice; page caps bound paged views with overflow served through the output store. `read_file` separates the safety ceiling from the inline cap so oversized files spill to a ref. No spec delta: the first round drifted from the contracts; this round restores them.
- **Detached cleanup and advertised timeout:** Release completes its durable cleanup record under a detached bounded context; `Spec.Timeout` advertises the effective default.
