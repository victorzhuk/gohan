// Package langfuse adapts gohan to the Langfuse public API over
// stdlib net/http. It ships four surfaces: a versioned prompt source
// for flow prompt references, an untrusted remote skill source,
// dataset items as evaluation cases and an evaluation export
// destination that translates eval records into score-create
// ingestion events. Telemetry delivery itself stays in adapter/otel.
package langfuse
