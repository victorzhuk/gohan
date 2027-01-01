# Proposal

## Why

The `std/` security, egress, credential, skill, taint, guard, redaction, notes, outputs, sandbox, tool, and toolsearch packages contain 3 critical and 27 high/medium/low defects at baseline `4356bc5`. Most critically: `std/notify` never uses `WithEgressPolicy` or its `client` parameter (complete SSRF bypass); `std/keys` leaks platform API keys under `TenantKey` when principal or tenant is empty; `std/skills/scripts.go` interpolates unquoted names/paths into `sh -c` (command injection); multi-hop redirects leak `Authorization`/`Cookie`; `std/taint` evicts oversized blocks to `[]` and has an O(|text|*|value|) scan; guards and redactor skip `Document`/`ToolResult`/`Reasoning`; `Windowed.GuardStream` panics and breaks pseudonym rehydration; `notes_write` skips `StageContext`; `read_output` has an `int64` overflow panic; and `std/sandbox` allows unbounded `read_file`, leaks workspaces on canceled `Close`, and leaks overlapping secret suffixes.

Findings owned here: `stdg5-1`, `stdg5-2`, `stdg5-3`, `stdg5-7`, `stdg5-8`, `stdg5-9`, `stdg5-10`, `stdg5-11`, `stdg5-12`, `stdg5-13`, `stdg5-14`, `stdg5-17`, `stdg5-18`, `stdg5-19`, `stdg5-20`, `stdg5-25`, `stdg5-29`, `stdg5-30`, `stdg5-31`, `stdg5-32`, `stdg5-33`, `stdg5-36`, `stdg5-37`, `stdg5-38`, `stdg5-39`, `stdg5-41`, `stdg5-43`, `stdg5-44` (guard side), `stdg5-45`, `stdg5-46` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

## What Changes

- `std/notify/`: bind `d.client`/`WithEgressPolicy` onto notice delivery, eliminate 16-item head-of-line starvation, guard nil `client` in `webhook.New`, and surface disallowed schemes as immediate `types.EgressDenied`.
- `std/keys/`: fail closed under `TenantKey` when principal is missing or `Tenant == ""` in both `EnvSource` and `MapSource`; populate non-secret `ProviderCredential.ID` in `EnvSource`.
- `std/egress/`: strip `Authorization`/`Cookie` against `via[0].URL` across multi-hop redirects, support IPv6 literals and explicit default ports in `hostAllowed`/`literalAllowed`, and bound request + redirect + body wall time under one deadline.
- `std/skills/`: preserve relative paths and POSIX-quote arguments (or pass argv directly) in `run_skill_script`, re-verify pinned hashes in `runScript`, bound custom-source reads, refuse symlinked intermediate dirs in `fsSource`, fix `scriptRel`, CRLF frontmatter, and `WithTrust(Trusted)` precedence.
- `std/taint/`: filter `OriginSystem`/`OriginUser` before `truncateWindow` and intra-block-truncate oversized blocks, replace O(|text|*|value|) scan with a rolling-hash index and skip empty strings, prefer nested `BlockOrigin()`, and fail closed on malformed JSON args.
- `std/guard/` and `std/redact/`: recurse into `Document`/`ToolResult`/`Reasoning`, lowercase `Rule.Contains`, fix `Windowed.GuardStream` (safe assertions, no synthetic spaces, partial `<gohan:` prefix carry, idle timer on carry, fail-closed unknown `GuardAction`), fix overlapping-span data loss and single-pass deterministic `Rehydrate`, and remove `len(policy.Detectors) == 0` bypasses in `std/guard/redaction.go` and `std/notes/notes.go`.
- `std/notes/` and `std/outputs/`: enforce `StageContext` guard + `gohan.guard.context_rejected`, check `RunInfoFrom` ok, and guard `blocks[0]` in `notes_write`; fix `memory_write` (`args.ID`, `Rewrite`, `WithRedaction`, `policy`) and preserve `Origins` in `memory_read` and `Consolidation.Run`; fix `Notes.Provide` negative cap panic & UTF-8/token truncation; fix `read_output` `int64` overflow panic and `MaxOutput` page cap; align `StoreOutput` truncation to UTF-8 rune boundaries outside markers.
- `std/sandbox/`, `std/tool/`, and `std/toolsearch/`: bound `read_file` reads, derive `context.WithoutCancel` + timeout for `Close`, sort secrets longest-first and redact `blocks`/count `pubErr` on `perSession` `Publish` failure, narrow `Handles` global mutex and fix `Release`, pass tool/tel and `OriginModel` in `spiller.spill`, sync `r.spec.Timeout`, check `waitErr == nil` before `ctx.Err()`, and guard nil `cmd.Argv` in `std/tool/exec`, clone returned slices in `std/tool/provider`, and harden `std/toolsearch` `Save`/`Load`/`NewSearchTools`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This change sets `skip_specs: true` because every defect violates an already-normative capability contract (`streams`, `model`, `skills`, `taint`, `guards`, `redaction`, `working-state`, `sandbox`, `tools`).

## Impact

- Disjoint `std/` package ownership: runs in parallel with `repair-std-telemetry-and-evals` and `repair-std-runtime-policies-and-recipes`.
- No ADR required and no main capability spec edits.
- Existing `std/guard/output_test.go` fixtures assuming space-joining across chunks will be updated to match intact chunk rehydration.
