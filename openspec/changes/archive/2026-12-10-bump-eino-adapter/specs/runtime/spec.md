## ADDED Requirements

### Requirement: Eino foreign model bridge

`adapter/eino` MUST expose `NewForeignModel(cm model.ToolCallingChatModel, profile types.ModelProfile) (types.Model, error)` wrapping an eino chat model as a governed `types.Model`. Requests convert at the model boundary over a declared surface: `Text`, `ToolUse`, `ToolResult` map; anything else refuses `ClassPermanent`. Tool binding is per call; streaming folds per index with complete `ToolUse` blocks and final `Usage`. The bridge MUST NOT consult `ProviderKeySource`; `Usage.KeyID` is empty.

#### Scenario: message round trip
ID: `runtime.eino-foreign-model-roundtrip`
- **WHEN** a `ModelRequest` with a system message, multi-turn history and text, tool use and tool result blocks crosses the bridge in both directions through `NewForeignModel`
- **THEN** the system role, history order, block order and each tool-call ID are preserved per the bridge's declared fidelity

#### Scenario: streamed response folds to deltas
ID: `runtime.eino-foreign-model-stream`
- **WHEN** the eino model streams argument fragments for two tool calls with interleaved indices and then a text answer
- **THEN** the bridge folds fragments strictly per call index with no argument mixing, emits each `ToolUse` block complete in the exact provider output order, and fills `Usage` on exactly one chunk, the final one

#### Scenario: usage estimated when the eino model reports none
ID: `runtime.eino-foreign-model-usage-estimate`
- **WHEN** the eino model streams a response with no usage metadata
- **THEN** exactly one usage record is filled with `Usage.Estimated` true and a nonzero tokenizer estimate, and no zero usage is reported

#### Scenario: stream teardown
ID: `runtime.eino-foreign-model-stream-teardown`
- **WHEN** the caller cancels midstream or the consumer breaks after the first chunk
- **THEN** the eino stream reader is released before the iterator returns, the return happens within one read of `ctx.Done()`, and nothing is yielded after the break or the cancellation

#### Scenario: error mapping
ID: `runtime.eino-foreign-model-error-class`
- **WHEN** the bridge fails while opening the stream with an upstream deadline and a live caller context, fails during `Recv` with an arbitrary provider error, or the caller context is already ended
- **THEN** the first case returns `ClassTransient`, the second returns `ClassPermanent`, cancellation or deadline expiry propagates without retry, and in every case the single terminal `ModelError` is the last yield with no success chunk after it

#### Scenario: tool binding is per request
ID: `runtime.eino-foreign-model-tool-binding`
- **WHEN** two requests with distinct tool sets and one request with an empty tool set target the same wrapped model that carries preconfigured tools
- **THEN** each call binds exactly its request's tools through the eino option, the empty set binds no tools, and the wrapped model's preconfigured bindings are unchanged afterwards

#### Scenario: unsupported request parts refuse
ID: `runtime.eino-foreign-model-surface`
- **WHEN** a request carries a block kind outside the declared surface, an `Extra` key, or a `ResponseSchema` on a profile without `Caps.Constrained`
- **THEN** each call fails `ClassPermanent` naming the unsupported part before any chunk is yielded, and construction rejects a profile that declares `Caps.Constrained`

#### Scenario: governed under the native chain
ID: `runtime.eino-foreign-model-governed-chain`
- **WHEN** a foreign model serves a native flow
- **THEN** the call passes the full model chain: the telemetry span records profile and usage, a `ClassTransient` failure retries per policy, and run limits apply

### Requirement: Foreign model credential mode

`NewForeignModel` MUST accept only `PlatformKey` for the wrapped model’s fixed credential. It MUST reject tenant-key modes during construction.

#### Scenario: credential mode checked at construction
ID: `runtime.eino-foreign-model-key-mode`
- **WHEN** a caller constructs the bridge with `TenantKey` or `TenantOrPlatformKey`
- **THEN** the constructor returns a nil model and an error before any model call or key lookup
- **AND** the same wrapped model with a zero-value key mode constructs successfully and serves a call with an empty `Usage.KeyID`
