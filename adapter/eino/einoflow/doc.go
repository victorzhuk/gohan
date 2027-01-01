// Package einoflow presents cloudwego/eino graphs as governed gohan flows.
//
// The builders are the only supported entry into an eino graph. They accept
// governed gohan components and nothing else:
//
//	func ModelNode(m gohan_types.Model) model.ToolCallingChatModel
//	func ToolsNode(ctx context.Context, tools ...gohan_types.Tool) (*compose.ToolsNode, error)
//
// ModelNode bridges a governed gohan model into the eino chat model port.
// The bridge is non-mutating: WithTools records nothing, because the
// governed model owns its request assembly and the tool inventory binds at
// the tools node, not at the model. ToolsNode composes every tool through
// its governed Call — the canonical tool chain and the guards the component
// already carries — so a tool round trip inside a graph traverses exactly
// the chains the native runtime runs.
//
// Compile compiles a graph, chain or workflow and audits every node instance
// eino reports at compile time:
//
//	func Compile[In, Out any](ctx context.Context, g compilable[In, Out], opts ...compose.GraphCompileOption) (compose.Runnable[In, Out], error)
//
// A chat model that did not come from ModelNode is refused, and a tools node
// or tool that did not come from ToolsNode is refused, with an error wrapping
// ErrUnverifiedGraph. Compiling never executes a node.
//
// FromRunnable presents a compiled eino compose.Runnable[In, Out] as a
// gohan Flow:
//
//	func FromRunnable[In, Out any](r compose.Runnable[In, Out]) gohan.Flow[In, Out]
//
// The flow declares runtime.GranularityTurn: one Step is one whole graph
// run, so gohan.Drive owns the limits, the events, the journal, checkpoint
// publication, preemption and Done. The graph runtime declares the graph
// flow kind (stores.FlowGraph) and its checkpoint envelope version, so the
// harness resume plan can refuse a foreign BackendVersion instead of
// replaying a compiled shape the running adapter can no longer decode.
// Invocation requires a principal: without one, Invoke refuses with
// types.ErrNoPrincipal before any node executes. A nil runnable fails
// construction with a panic. A runnable that did not come from Compile fails
// closed: Invoke refuses with ErrUnverifiedGraph before the principal check
// and before any node executes.
//
// Check reports a component a graph carries outside the builders:
//
//	func Check(nodes ...any) []Issue
//
// Pass the node values the graph was built with. A chat model that did not
// come from ModelNode is reported; a tools node or tool that did not come
// from ToolsNode is reported; a nil value is skipped. The builders remain
// the only way to place governed components.
package einoflow
