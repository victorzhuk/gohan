# Design

## Decisions

- F01 → Annex B2: Check session control before resume admits a run or consumes the token.
- F02 → Annex B1: Persist deleted session IDs and refs until erasure completes.
- F03 → Annex B5: Deny E2B egress when the allow list is empty under either policy.
- F04 → Annex B1: Refuse erasure before deletion if the wired grant store cannot erase grants.
- F05 → Annex B1: Collect refs from the erased sessions, including archived sessions.
- F06 → Annex B3: Apply the resource cap to serving as well as hashing.
- F07 → Annex B4: Cap arguments before buffering each streamed fragment.
- F08 → Annex B2: Run preflight before effects and commit human control before cancellation and expiry.
- F09 → Annex B2: Admit `session:write` for `ControlHandoffRequested`.
- F10 → Annex B2/B8: Declare the shipped control ports and drop nonexistent stack methods.
- F11 → Annex B3/B8: Declare `MaxToolArgsBytes` and the `too_large` reason in the normative contract.
- F12 → Annex B7: Use a CI concurrency group per push SHA.
- F13 → Annex B7: Compare against the newest reachable stable tag before HEAD and fail if nothing was compared.
- F14 → Annex B7: Re-read the run after reading its jobs and refuse stale attempt evidence.
- F15 → Annex B7: Give release build, adapter witness, and API checks separate deadlines.
- F16 → Annex B6: Fold by tool call ID and let `adkflow.Check` take an entry input.
- F17 → Annex B6: Bound cumulative WebSocket write time and verify it against a stalled reader.
- F18 → Annex B5: Enforce Docker IPv6 egress and refuse link-local resolvers.
- F19 → Annex B3: Stream resource hashing and retain drift detection on refresh.
- F20 → Annex B1: Remove per-session driver reads, batch map erasure, and compact refs once.
- F21 → Annex B1: Prune expired grants at the next put or lookup.
- F22 → Annex B8 and steps D/F: Correct migration, testing, compatibility, and publication wording against evidence.
- F23 → Steps D–F: Publish the patches, prove public consumption, record evidence, and archive.
- F24 → Annex B7: Cancel superseded performance PR runs.
- F25 → Annex B7: Read actual adapter pins, exercise the API task, and use one stable-tag grammar. Retain the required grant sentinel identity assertion.
- F26 → Annex B2/B3/B4/B5: Correct inaccurate comments and drop redundant ones.
- F27 → Annex B3: State the hash attestation boundary and check the pin at load.
- F28 → Annex B4/B6: Specify which transport owns redirect refusal.
- F29 → Annex B6: Refuse negative CEL budgets and classify budget deadlines by cause.
- F30 → Annex B2: Record operator decisions before effects, using the stack audit sink when no context sink is bound.
- F31 → Annex B1: Count removed grants in the erasure report.
- F32 → Annex B5: Judge IPv4-mapped prefix ranges by the IPv4 space they cover.
- F33 → Annex B6: Return from the ADK probe at its deadline even if the node ignores cancellation.
- F34 → Annex B5: Install rules once per family and cap literal allow hosts.
- F35 → Annex B2: Read PostgreSQL control state without taking a row lock.
- F36 → Annex B6: Cover MCP const and enum equality across numeric forms.
- F37 → Annex B4: Estimate output usage from a tally instead of retained stream text.

### Amendments before implementation

- B1: Completion receives the session IDs that this call finished. It leaves records for other session IDs pending. The port is `CompleteErasure(ctx context.Context, tenant, subject string, sessionIDs []string) error`.
- B1: Built-in run stores record removed run IDs for replay until the event log releases them. PostgreSQL captures IDs in the deletion statement. `CompleteRunErasure` clears exactly the IDs returned to that driver call. Cascades use `SessionErasureDependent` only for sessions named in `Deleted`. Ordinary delete, purge and reaping write no run record. Migration 00011 carries both records. Mixed PostgreSQL and memory pairings are covered. Memory records last for the process lifetime.
- B1 limits: A run started after run deletion and cascade-only sessions outside `Deleted` are not covered. Session completion can clear a newer record for a recreated session with the same ID.
- B3: The capped resource wraps a named file field and exposes only `Read` and `Close`. Reads may probe one byte beyond the limit but never deliver it. Verify direct reads and `io.Copy` after the file grows.
- B5: An empty Docker allow list omits private-range and resolver accepts under either private-range policy, for IPv4 and IPv6. Loopback and IPv6 neighbor discovery remain available. Verify the policy for both families.
- B5 clarification: Docker keeps `NetworkMode none` for an empty allow list. `Open` requires `ip6tables` only when it installs firewall chains.

## Verification

- C: Review all eight package diffs and acceptance results. Run `task lint`, `task test`, `task tools:test`, `task api:check` against `v0.4.2`, and `task spec` with disposable engines. Require green PR CI and performance runs on the candidate SHA, then a green exact-SHA master push CI run with lint, spec, test, security, API check, and release verification.
- D: Sign and tag the verified master SHA as `v0.4.3`. Require successful `verify` and `publish` jobs, a public stable release marked latest, matching public Go proxy origin and version listing, and a fresh proxy-only consumer that builds and runs the offline quickstart without replacements.
- E: Require all eight target adapters to be eligible and the exact-SHA isolated sweep to pass. Require each tag to peel to the verified master SHA. Check GitHub release status, release jobs, the public Go proxy origin and version list, and a fresh proxy-only consumer that resolves the expected root pin without replacements. Build all packages from each downloaded module zip and confirm the root remains latest.
