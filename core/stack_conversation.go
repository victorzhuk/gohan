package gohan

import "fmt"

// Conversation resolves a registered flow to its streaming conversation and
// pre-binds the stack's own stores as defaults: caller options run after
// them, so a caller binding wins on duplicates.
func (s *Stack) Conversation(flow string, opts ...ConversationOption) (Conversation, error) {
	var bound []ConversationOption
	if s.stores.Runs != nil {
		bound = append(bound, WithConversationRuns(s.stores.Runs))
	}
	if s.stores.EventLog != nil {
		bound = append(bound, WithConversationEventLog(s.stores.EventLog))
	}
	bound = append(bound, opts...)
	// Foreign wins: an admitted definition registers through both maps —
	// the native pipeline resolves its governed wiring, the foreign map
	// carries its backend runtime — so a definition name must resolve to
	// its foreign conversation, never the native agent loop.
	if _, ok := s.resolvedForeign(flow); ok {
		return NewForeignConversation(s, flow, bound...)
	}
	if _, ok := s.resolvedNative(flow); ok {
		return NewNativeConversation(s, flow, bound...)
	}
	return nil, fmt.Errorf("gohan: flow %q is not registered", flow)
}
