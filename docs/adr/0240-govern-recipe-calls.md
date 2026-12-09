# ADR-0240: Govern recipe calls across attempts

Status: accepted

## Decision

Bind a recipe's resolved flow policy at construction. Scope limits and usage reporting to the invocation and telemetry to the attempt. Add an optional context recorder for measured usage. Preserve existing recipe signatures.

## Consequences

Concurrent callers can reuse a handle with independent accounting. Repairs and successors observe the same invocation budget. Callers can distinguish reported consumption from a missing usage report.

Note. `Stack.RecipeModel` keeps its signature. The flow policy arrives through `Stack.RecipeModelFor` and `std/flow.WithFlow`, and settlement stays with the limit step: the recipe consumer and the usage recorder never charge, and the recorder receives one record per ledger charge of its invocation.
