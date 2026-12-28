## ADDED Requirements

### Requirement: Independent adapter verification

Independent verification MUST check each eligible adapter against its published root pin in `expectedRoots`. Use isolated copies with `GOWORK=off`. Reject manifest replacements and check availability, checksums, compilation, tidy cleanliness and conformance. Keep examples on their workspace acceptance wrapper. Verification MUST leave tags and publications unchanged.

#### Scenario: Workspace success cannot mask standalone failure
ID: `release.adapter-isolation-required`
- **WHEN** a manifest contains a replacement or the adapter compiles only in the workspace
- **THEN** isolated verification refuses qualification without tagging or publishing

### Requirement: Release API compatibility verification policy

API comparison MUST load separate baseline and candidate type graphs under the same build configuration. It MUST preserve v0/v1 reporting and allow documented keyed-struct additions. An unrelated load failure MUST fail comparison. The release contract MUST declare `ShadowSuppressed` in a normative Go block.

#### Scenario: Release compatibility policy matches current multi-module pins
ID: `release.api-check-policy-current`
- **WHEN** the comparison checks public types in files selected for the target build
- **THEN** it reports incompatible generic methods, constraints, variadic parameters, inferred variable types and imported identities. Permitted keyed additions pass

### Requirement: Historical baseline correction remains narrowly bounded

Only a temporary comparison copy of `adapter/otel/v0.1.0` may change after verification that its release commit matches root `v0.1.0`. Report the original and corrected pins. Replace only the `v0.0.0` root requirement and its workspace replacement with published `v0.1.0`. Independent adapter verification MUST use the published manifest unchanged.

#### Scenario: Historical baseline exception stays bounded
ID: `release.historical-baseline-bounded`
- **WHEN** `task api:check` inspects a different baseline, a mismatched release commit or an unrelated load failure
- **THEN** no manifest rewrite exception is applied and unresolved loads fail comparison
- **WHEN** the verified historical pair needs the approved correction
- **THEN** the report identifies the correction and every unrelated dependency stays unchanged
