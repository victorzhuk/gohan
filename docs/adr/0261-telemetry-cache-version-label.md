# ADR-0261: Telemetry cache-hit version label

Status: accepted

## Context

The telemetry label allow-list rejects `version`, but cache-hit metrics carry the cached prompt version. Wave 3 admitted raw sinks receive `version` while registration and export were deferred pending a spec and ADR. The chains failover label parenthetical also disagrees with the allow-list. This ADR closes that deferral.

## Decision

1. **Admit `version` on cache-hit metrics.** Extend the telemetry label allow-list with `version`, bounded to cache-hit metrics carrying the cached prompt version. Registration and emission admit it there; `version` on any other metric fails registration.
2. **Align the chains failover parenthetical.** The `chains` failover/hedge metric label set matches the telemetry allow-list: `class`, `target` carrying a bounded profile or endpoint key as its value. Code already matches; the spec parenthetical is editorial.

## Consequences

- A cache-hit metric with the cached prompt `version` label passes registration and emission.
- The same label on any other metric still fails registration.
- `chains.metric-labels-aligned` and `telemetry.label-allowlist-aligned` agree on the permitted label set.
