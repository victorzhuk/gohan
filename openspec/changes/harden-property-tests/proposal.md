# Harden property tests and release root v0.4.1

## Why

The readiness review found five defects in shipped code, including YAML and JSON schema numbers that produce different results. The existing property suite excludes the inputs that expose that difference, and CI has no deep property sweep.

## What Changes

- Bound exact-number expansion, distinguish unparsed argument fingerprints, and make taint reports deterministic.
- Preserve the spelling of numbers in canonical schema docs. **BREAKING:** unquoted YAML fractions and exponent forms decode as numbers. Quote them to retain strings.
- Strengthen property generators and oracles. Run the deep sweep on pushes and pull requests.
- Document trust boundaries, prepare root v0.4.1, and verify the published module from a clean consumer.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. No spec delta.

## Impact

Affects tool arguments, approval identities, taint reporting, flow-definition codecs and root CI. No new production dependency. Adapter publication belongs to `publish-adapters-for-root-v0-4-1`.
