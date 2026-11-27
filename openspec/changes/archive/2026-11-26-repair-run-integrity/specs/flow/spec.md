## ADDED Requirements

### Requirement: Native constructors refuse foreign registrations

The native constructors SHALL refuse a name registered as foreign.

#### Scenario: Foreign name at native construction
ID: `flow.native-constructor-refuses-foreign`
- WHEN `NewNativeConversation` or `NewNativeConversationWithTools` receives a name registered foreign
- THEN it returns an error and no conversation
