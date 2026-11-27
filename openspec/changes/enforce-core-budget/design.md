# Design

## Defaults record

Correct `WithSunsetNoticeWindow`, `WithControlWait`, `WithStreamBuffer` and `WithLatencyTimeouts` to name the `Build` default and its `std` twin. Inventory `DefaultSunsetNoticeWindow`, `permission.DefaultControlWait`, `DefaultStreamBuffer`, `defaultTimeouts` and `core/limits.go` zero fills with parity tests. Include typed defaults and composite literals. Cite the prescribing spec or an exception for each default. Preserve values.

## Boundaries

Remove `**/core/suspension/**` and `**/core/streams/**` from `.golangci.yml`. `core-no-std-or-adapter` permits `$gostd` and project packages `core` and `internal`. `std-no-adapter` also permits `std`. `types-floor` covers non-test `core/types` files, permits `$gostd` and denies project core imports. `root-stdlib-only` covers non-test `internal`, `tools` and `testkit` files and permits `$gostd` plus project packages `core`, `std`, `internal` and `testkit`. Match package boundaries, not arbitrary string prefixes. Preserve the existing leaf rule and Redis lint invocation. Add allowed and denied controls for each rule, including a lookalike prefix such as `corex`. Record justified existing exceptions and update the architecture tooling note.

Move `types.KeySource` to `std/redact/key.go` and update its consumers. Remove its illustrative declaration from the redaction Contract. Apply the separate normative `std/redact.KeySource` requirement in the redaction delta. Preserve `Key(ctx context.Context, tenant string) ([]byte, error)`. Extend `tools/apicheck -dump-ports` and `tools/gen_types_index.py` narrowly to check the qualified owner and full method signature together for this port. Update `tools/package_map.json` as needed. The check must accept the exact owner and signature and reject both a wrong owner and a wrong signature. Classify `Block` and `Event` as vocabulary, not ports, and exclude them from port method sets.

## Surface

Remove `ResumePreempted` in `core/preemption_resume.go`. Preserve its behavior through `conv.Resume(ctx, token, Continue())` in the existing resume tests. Unexport `ValidateProviderKeys`. For each registered model whose adapter implements `types.ProviderKeyValidator`, real `Build` validates its platform-key profile using that adapter and the source configured by `WithProviderKeys`. Do not require validation when the adapter does not implement the port or add a new option. Replace helper-only tests with valid and invalid keys through `Build`, plus a no-validator control. An invalid key names its profile, refuses construction and causes no model call. Preserve `model.key-validated-at-build` and its existing owner.

Keep `types.ClassifyProviderError` and its tests through the published two-minor v0 deprecation period. Keep live adapter mapping tests. Preserve underlying `chains` cache marks, the egress counter and resume assertions. Move hedge tests to the active sink seam rather than deleting behavior witnesses. Remove or unexport only verified dead exports without weakening these behaviors. Record each approved break in `CHANGELOG.md`.

Keep the `DriveResume` signature. Correct the runtime Contract replay paragraph: callers apply the input before `DriveResume` receives the state. Coordinate that prose edit with packet 26's runtime resume-strategy ownership.

## Keep list

Keep `std/keys` (sole shipped `ProviderKeySource`), `retry.Exponential`, `retry.RetryAfter`, `std.ModelChain`, `ModelError.Retryable`, `EncodeMessages`/`DecodeMessages`, the adk-go fallback API and `agui.WithFrontendToolOptions`. They carry contracts or have a consumer in this repair wave.

## Verification

Run targeted core and std tests, depguard controls, `task spec:types` and `task api:check` with bounded workers. Enumerate additions, removals and changed signatures across the entire wave, including graph constructors and untagged modules. A zero `task api:check` exit is not an API inventory. Preserve the inherited redaction and model scenario bindings. Close only after required gates pass.

The inventory includes `core/permission.ErrGrantRefused` as an addition and the `std/permission.ErrGrantRefused` identity change as a same-signature redefinition.
