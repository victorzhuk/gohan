## MODIFIED Requirements

### Requirement: Build validation

`Build` and every flow constructor MUST validate everything knowable at build time and fail on rejected combinations.

#### Scenario: exfil derived from egress
ID: `build.exfil-derived-from-egress`
- WHEN a tool's `EgressPolicy.Allow` lists only `*.internal.example` with `PrivateRanges: AllowPrivate`
- THEN `Capabilities.Exfil` is false; adding `api.example.com` makes it true and the trifecta check counts it

#### Scenario: blob caps
ID: `build.blob-caps`
- WHEN a flow declares `File` input and the profile's `Caps.Blobs.Formats` has no PDF entry
- THEN `Build` fails naming the block kind and the profile

#### Scenario: provider tool unsupported
ID: `build.provider-tool-unsupported`
- WHEN a flow registers `provider.CodeExec()` and the profile's `Caps.ProviderTools` has no `code_exec` entry
- THEN `Build` fails naming the tool and the profile

#### Scenario: impossible combination
ID: `build.impossible-combination`
- WHEN a flow requests `Constrained` on a profile without `Caps.Constrained`
- THEN the flow constructor returns an error naming flow, profile and strategy

#### Scenario: opaque compaction under cross-provider fallback
ID: `build.opaque-compaction-fallback`
- WHEN a flow resolves `ProviderCompact` on a profile with `Caps.Compaction == CompactionOpaqueCap` and its `Fallback` crosses providers
- THEN `Build` returns an error naming flow, profile and strategy

#### Scenario: resolved matrix
ID: `build.resolved-matrix`
- WHEN `Build` succeeds
- THEN one structured log record lists every flow × profile × strategy resolution

#### Scenario: reason first strategy removed
ID: `build.reason-first-strategy-removed`
- WHEN `Build` resolves the `StructuredOutput` strategy set and reports the resolved matrix
- THEN the declared strategies are `Constrained`, `ToolSchema` and `ValidateRepair`, the `ReasonFirst` option is absent, and `Explain` names only a strategy of those three
