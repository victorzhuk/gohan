// Package adkflow presents google.golang.org/adk/v2 workflow graphs as
// governed gohan flows.
//
// The builders are the only supported entry into an adk-go workflow. They
// accept governed gohan components and nothing else:
//
//	func ModelNode(m gohan_types.Model) (workflow.Node, error)
//	func ToolsNode(spec gohan_types.ToolSpec, tools ...gohan_types.Tool) (workflow.Node, error)
//	func NewWorkflow(name string, edges []workflow.Edge, opts ...workflow.Option) (*workflow.Workflow, error)
//
// ModelNode builds a node whose work is one governed model call. The model
// value owns its request assembly and its canonical chain, so the guard the
// component already carries stays inside the node and the caller's ctx
// reaches the governed Generate unchanged. ToolsNode builds a node that
// runs the named governed tool through its governed Call, so a tool round
// trip inside a graph traverses exactly the chains the native runtime runs.
//
// NewWorkflow is the only supported constructor. It audits every edge
// endpoint by builder type: a node that is not a *modelNode, a *toolsNode or
// workflow.Start is refused with an error wrapping ErrUnverifiedGraph. A
// workflow constructed directly through workflow.New carries no stamp and
// fails closed at export.
//
// FromWorkflow presents a constructed *workflow.Workflow as a gohan Flow:
//
//	func FromWorkflow[In, Out any](wf *workflow.Workflow) gohan.Flow[In, Out]
//
// The flow declares runtime.GranularityTurn: one Step is one whole graph
// run, so gohan.Drive owns the limits, the events, the journal, checkpoint
// publication, preemption and Done. Invocation requires a principal:
// without one, Invoke refuses with types.ErrNoPrincipal before any node
// executes. A nil workflow fails construction with a panic. A workflow not
// built by NewWorkflow fails closed: Invoke refuses with ErrUnverifiedGraph
// before the principal check and before any node executes.
//
// Graphs run only through a real adk invocation. Every run wraps the
// workflow in agent.New(agent.Config{Name: "adkflow", Run: wf-shaped}) and
// drives it through runner.NewInMemory, so the runner builds the genuine
// InvocationContext the workflow engine requires. Nothing in this package
// fabricates an agent.InvocationContext, agent.Context or
// agent.ReadonlyContext: the governed nodes receive the runner's context as
// their agent.Context parameter and must pass it unchanged to the governed
// components, which keeps the run-scoped sink and the limits ledger live.
//
// Check reports whether a workflow came from NewWorkflow:
//
//	func Check(wf *workflow.Workflow, in ...any) []string
//
// Check is a static audit with no execution probe. A nil workflow reports
// one message. A workflow without the NewWorkflow stamp reports one message
// naming ErrUnverifiedGraph. A stamped workflow reports nil. The optional
// entry input is ignored.
package adkflow
