# Repair session authorization and egress boundaries

## Why

Attach and feedback do not enforce the documented session boundary. E2B response drains, egress wildcard matching and Docker IPv4 classification need bounded behavior.

## What Changes

- Authorize `Attach`, `AttachStream`, `Inspect` and `Stack.Feedback` before payload access or side effects.
- Add metadata-only PostgreSQL `SessionOwnerReader.Owner` support for session admission.
- Normalize and validate feedback targets before storage, audit or event publication.
- Bound E2B response drains and correct wildcard and Docker IPv4 policy enforcement.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `identity`: attach, inspect and feedback authorization.
- `flow`: feedback target consistency.
- `sandbox`: E2B response bounds and Docker address classification.
- `tools`: egress host patterns.

## Impact

Attach, inspect and feedback fail closed before payload access or writes. ADR-0215 records the boundary and bounds decisions.
