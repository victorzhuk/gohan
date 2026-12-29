## ADDED Requirements

### Requirement: Idempotency replay authorizes target session

`Send` and `Continue` idempotency replays (`OperationExistsError`) MUST verify that the recorded run belongs to the target session and authorize the caller before attaching.

#### Scenario: Idempotency replay authorizes session ownership
ID: `flow.idempotency-replay-authorized`
- **WHEN** a same-tenant caller without access to the original session submits a duplicate operation ID on `Send` or `Continue`
- **THEN** replay fails with `ErrSessionForbidden` and emits no events

### Requirement: Duplicate added tool names are rejected

`NewNativeConversationWithTools` MUST reject duplicate tool names across both the base set and added tools.

#### Scenario: Duplicate added tool names are rejected
ID: `flow.duplicate-tool-rejected`
- **WHEN** `NewNativeConversationWithTools` receives two added tools with the same name
- **THEN** construction returns an error instead of binding mismatched specs and implementations

### Requirement: Chained resume keeps verified approver

Chained resume MUST preserve the verified decision approver independently of the originator principal.

#### Scenario: Chained resume keeps verified approver
ID: `flow.chained-resume-keeps-approver`
- **WHEN** a separate approver resumes a parent run suspended on a child flow's approval
- **THEN** the child receives the verified approver identity for eligibility and audit while execution runs under the originator's credentials

### Requirement: Control fencing against takeover

Primary lease admission and automatic preempted recovery MUST refuse to start under `ControlHuman`. When the session log supports takeover, model-initiated handoff MUST transition only from `ControlAgent`. Repeating a handoff request MUST leave `ControlHandoffRequested` unchanged. The lease admission fence applies within a Stack.

#### Scenario: Takeover fences competing admission
ID: `flow.takeover-fences-admission`
- **WHEN** `TakeOver` transitions a session to `ControlHuman` concurrently with `Send` or `Resume`
- **THEN** an admission ordered after the human transition starts no work and acquires no lease. Takeover cancels any run admitted first

#### Scenario: Handoff write is conditional on agent control
ID: `flow.handoff-conditional-control`
- **WHEN** a model-requested handoff commits after `TakeOver` has already set `ControlHuman`
- **THEN** `ControlHuman` is preserved and not overwritten

#### Scenario: Preempted recovery respects human control
ID: `flow.preempted-respects-human-control`
- **WHEN** `Stack.Recover` encounters a `Preempted` checkpoint on a session under `ControlHuman`
- **THEN** recovery leaves the token unconsumed and starts no run
