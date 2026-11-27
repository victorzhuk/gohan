## ADDED Requirements

### Requirement: Feedback targets identify the authorized session

The flow Contract SHALL declare `func (s *Stack) Feedback(ctx context.Context, sessionID string, f stores.Feedback) error`. Audit requires a configured sink.

Before admission, `Feedback` SHALL fill an empty target session from `sessionID`. It SHALL reject an empty `sessionID`, a different target session, or a run from another session. Refusal or lookup failure SHALL precede storage, audit, events and telemetry.

#### Scenario: Feedback target session consistency
ID: `flow.feedback-target-session-consistent`
- WHEN an authorized caller submits feedback with an empty target session ID
- THEN the method argument supplies the target session ID before authorization and storage
- WHEN the target session ID contradicts the method argument or the target run belongs to another session
- THEN the call fails before feedback storage, audit, event publication or telemetry
