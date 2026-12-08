# ADR-0242: Bound telemetry decoration and online evaluation

Status: accepted

## Decision

The chat span opened for a model call ends exactly once on every exit path, including the journal reserve failure, completed-step replay and reconciliation refusal returns. The run-identity telemetry decorator forwards gauge observations when the wrapped sink implements the optional gauge surface, matching the rule the contract already sets for the decoration wrapper; without that support it drops them silently.

Online evaluation settlement exports records under the shutdown context, never a background context, so a blocked record sink cannot hold a worker past the shutdown deadline; unsettled work is accounted per the closure policy. Judge output parsing reads the score the rubric requests on its 0..1 scale and never reads list numbering as the score.

Clarification from authoring review: bounded return does not require a cooperating sink: shutdown stops waiting at its deadline, reports unacknowledged records as unresolved rather than delivered, and never retries them on a background context; sink cooperation is needed only for acknowledgement. A stated judge score of zero is scored, while output with no score token is unscored (`judge_failed`) and cannot pass a required gate or calibration agreement.

## Consequences

No frozen port changes: the gauge surface is the existing optional interface and decorators may grow. Runs stop leaking chat spans on refusal and replay paths. Bulkhead occupancy gauges reach gauge-capable sinks again, carrying release and variant attributes. Shutdown returns within its deadline even when a sink is stuck. Judge scores from numbered answers stop being read as perfect scores.
