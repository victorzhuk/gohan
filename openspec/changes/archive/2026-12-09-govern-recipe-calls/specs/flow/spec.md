## ADDED Requirements

### Requirement: Governed recipe invocation

An invocation MUST apply the selected flow policy, its model chain then the stack middleware, around the primary attempt. Selection MUST be explicit and validated at construction: an unknown flow, a flow bound to another profile, or an invalid chain MUST fail before any provider call. Without a selection, construction stays profile-only. Configured system instructions and the output ceiling MUST apply to initial and repair requests without changing the schema strategy or tool choice.

#### Scenario: recipe policy path
ID: `flow.recipe-policy-path`
- **WHEN** a deprecated profile redirects a recipe to its successor
- **THEN** both attempts run the selected flow policy and the stack middleware once each, and each provider attempt enters admission exactly once with its own profile and credential identity
- **AND** the redirected request carries the same system instruction and output ceiling as the primary

#### Scenario: invalid policy selection
ID: `flow.recipe-policy-selection`
- **WHEN** a recipe is constructed with `WithFlow` naming an unknown flow or a flow bound to another profile
- **THEN** construction fails naming the flow before any provider call

#### Scenario: recipe request settings
ID: `flow.recipe-request-settings`
- **WHEN** a configured Extract or Classify invocation repairs an invalid result
- **THEN** both requests carry the system instruction and output ceiling and preserve the selected schema strategy

### Requirement: Recipe redirect across attempts

A deprecated attempt MUST redirect once to the declared successor, using the successor's own profile, credential and request settings. Before the successor provider call the request MUST be checked against the successor's capabilities, and an incompatible request MUST fail `ClassPermanent` before provider entry. A repair MUST restart at the selected profile. A successor that reports deprecation again MUST end the invocation after that attempt.

#### Scenario: redirect sequence across a repair
ID: `flow.recipe-redirect-sequence`
- **WHEN** the primary is deprecated on the initial attempt and on the repair attempt
- **THEN** the attempts run primary, successor, then primary again and its successor, each redirecting at most once, and the second deprecation ends the invocation with no third attempt

#### Scenario: successor cannot serve the request
ID: `flow.recipe-successor-compat`
- **WHEN** a redirect would send a request setting the successor profile cannot serve, such as a response schema without `Caps.Constrained`
- **THEN** the invocation fails `ClassPermanent` naming the setting before the successor provider call and never sends the request unchanged

### Requirement: Recipe settlement and accounting

A recipe call MUST run the stack's model chain around the primary attempt and the successor attempt. The recipe consumer MUST NOT charge the run ledger. A usage recorder carried by the invocation context MUST receive one record per ledger charge of that invocation and MUST NOT charge. Without a limit step in the chain nothing is charged or reported. An invocation without an inherited ledger MUST get a fresh one.

#### Scenario: recipe repair settles once
ID: `flow.recipe-settlement-once`
- **WHEN** a recipe repairs once inside a run capped by `MaxCost` and `MaxTotalTokens`
- **THEN** the limit step charges each attempt once, the consumer charges nothing, the recorder sees exactly one record per charge, and the run totals equal the reported usage

### Requirement: Recipe run limits

An invocation MUST inherit the run's ledger and resolved bounds when the context carries them. Without an inherited ledger it MUST get a fresh one seeded from the selected flow's resolved bounds. A selected policy MUST NOT replace an inherited bound, and a zero optional field MUST stay unbounded. Exact equality with a bound permits another attempt; only a total above it refuses. Exhausting an inherited limit means a hard overrun; a soft-ratio crossing warns and never refuses.

#### Scenario: recipe shared limits
ID: `flow.recipe-shared-limits`
- **WHEN** the first attempt's settlement makes the inherited cost tree exceed `MaxCost`
- **THEN** that attempt aborts with `*LimitExceededError{Limit: "MaxCost"}`, the repair is refused before provider entry through the same ledger, and the ledger records exactly that one attempt's spend

#### Scenario: standalone recipe gets a fresh ledger
ID: `flow.recipe-standalone-ledger`
- **WHEN** a recipe with a selected flow runs with no inherited ledger and settles past the flow's resolved `MaxTotalTokens`
- **THEN** exactly one fresh ledger is created at invocation entry and the abort names `MaxTotalTokens` with that ledger's total

### Requirement: Recipe usage recorder

A usage recorder MUST be carried by the invocation context and MUST receive one record per ledger charge of its invocation, without charging. A record MUST carry the serving profile, settled usage, pricing, cost and a reported flag. `Reported` MUST be false when the call ended without a usage chunk, so absent usage never reads as zero. Estimates count as reported, and a record MUST carry no credential identity.

#### Scenario: recipe usage scope
ID: `flow.recipe-usage-scope`
- **WHEN** two callers share a handle and one repairs its response
- **THEN** each context recorder sees only its own measured usage including repair attempts, and neither recorder charges the ledger

#### Scenario: recorder reports absence and estimates
ID: `flow.recipe-recorder-record`
- **WHEN** one attempt reports usage and another ends without a usage chunk
- **THEN** each charge yields one record, the first reports the settled usage and pricing, the second reports `Reported` false with zero usage, and neither carries a credential identity

### Requirement: Recipe attempt telemetry

Each provider attempt MUST emit one chat span, closed on success, error or cancellation, carrying its terminal outcome and any reported usage. A redirected invocation MUST emit one span per attempt. A span MUST NOT carry prompt content, credentials or other sensitive metadata.

#### Scenario: recipe span lifetime
ID: `flow.recipe-span-lifetime`
- **WHEN** a provider attempt succeeds, fails or is cancelled during consumption, and a redirect adds a second attempt
- **THEN** each attempt has exactly one chat span with its terminal outcome and reported usage, and no span carries prompt content or credentials

### Requirement: Recipe caller scope

`WithFlow` MUST apply to `Extract`, `Classify` and `Quarantine`. `Judge`, `Title` and declarative callers MUST keep profile-only construction. `Quarantine` MUST keep its no-tool rule and return the input origins it read.

#### Scenario: recipe scope
ID: `flow.recipe-scope`
- **WHEN** each governed recipe caller is constructed with and without `WithFlow`
- **THEN** Extract, Classify and Quarantine select the flow policy, Quarantine offers no tool and keeps its origins, and Judge, Title and declarative calls stay profile-only

### Requirement: Recipe construction compatibility

`Stack.RecipeModel` MUST keep its signature. The flow policy MUST arrive through `Stack.RecipeModelFor` and `std/flow.WithFlow`, and existing constructors with no new options MUST behave as before.

#### Scenario: profile-only construction unchanged
ID: `flow.recipe-profile-only`
- **WHEN** an existing recipe constructor is called with no new options
- **THEN** it composes the stack middleware and admission exactly as before, with no flow chain and no recorder requirement