// Command support-triage runs an offline support-desk triage demo: one
// ticket flows through the classify, route, extract, draft-and-refine
// pipeline, the refund delivery drives the governed conversation so the
// SideEffect ask suspends for the desk approval and the journaled effect
// executes once per redelivered ticket, and the skills catalog, taint
// policy, run limits and approval bookkeeping are exercised offline
// against the documented gates. No network, no API keys, no broker.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"

	"github.com/victorzhuk/gohan/adapter/jev"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	stdcontext "github.com/victorzhuk/gohan/std/context"
	"github.com/victorzhuk/gohan/std/flow"
	stdguard "github.com/victorzhuk/gohan/std/guard"
	"github.com/victorzhuk/gohan/std/limit"
	stdperm "github.com/victorzhuk/gohan/std/permission"
	"github.com/victorzhuk/gohan/std/skills"
	stdtaint "github.com/victorzhuk/gohan/std/taint"
	stdtokens "github.com/victorzhuk/gohan/std/tokens"
)

// jevEndpointEnv names the configuration that selects the Jev-backed
// classify decider; the default classifies through the scripted LLM path.
const jevEndpointEnv = "JEV_ENDPOINT"

// TriageReport is what one offline demo run produced: the routed label,
// the extracted entities, the refined reply, the scripted turns the
// pipeline spent, and the redelivery the deliverer replayed.
type TriageReport struct {
	Label        ticketLabel
	Entities     ticketEntities
	Reply        draftedReply
	Turns        int
	Redeliveries int
}

// newClearProjection keeps the last two tool results intact and clears
// older ones, so spent ticket lookups leave the assembled requests while
// the session log keeps the originals.
func newClearProjection() stdcontext.ClearToolResults {
	c := stdcontext.NewClearToolResults(stdcontext.WithClearEstimator(stdtokens.Heuristic))
	c.Keep = 2
	c.ClearAtLeast = 1
	return c
}

type stackOption func(*stackCfg)

type stackCfg struct {
	model     types.Model
	limits    *types.RunLimits
	journaled bool
}

func withModel(m types.Model) stackOption {
	return func(c *stackCfg) { c.model = m }
}

// withJournalTool wires the journal store and the journal tool-chain step;
// only the governed delivery stack carries them, so the journaled
// SideEffect replays once.
func withJournalTool() stackOption { return func(c *stackCfg) { c.journaled = true } }

// withLimits narrows the run limits of the support_triage flow; a stack
// without it runs on the defaults std.Defaults installs.
func withLimits(l types.RunLimits) stackOption { return func(c *stackCfg) { c.limits = &l } }

// buildStack assembles the demo stack: the support_triage native
// definition over the fixture tools, the skills registration, the taint
// policy and the desk decider. Every assembled request is recorded through
// requests.
func buildStack(requests *[]types.ModelRequest, opts ...stackOption) (*gohan.Stack, stores.Stores, []types.Tool, gohan.ToolSet, error) {
	cfg := stackCfg{model: pipelineModel()}
	for _, opt := range opts {
		opt(&cfg)
	}
	hook, err := stdtaint.New(stdtaint.TaintPolicy{
		ToExfil:      types.TaintDeny,
		ToSideEffect: types.TaintAsk,
		ToReadOnly:   types.TaintAllow,
		MinMatch:     16,
	}, nil)
	if err != nil {
		return nil, stores.Stores{}, nil, nil, err
	}
	sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	journal := stores.NewMemoryJournal()
	checkpoints := stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom))
	skillProvider, skillSet := skills.New(mapSkills(skillCatalog()), skills.WithTrust(types.Trusted))
	loadSkill, ok := skillSet.Tool("load_skill")
	if !ok {
		return nil, stores.Stores{}, nil, nil, fmt.Errorf("skills: load_skill missing from the registration")
	}
	readResource, ok := skillSet.Tool("read_skill_resource")
	if !ok {
		return nil, stores.Stores{}, nil, nil, fmt.Errorf("skills: read_skill_resource missing from the registration")
	}
	fixtures := fixtureTools()
	tools := append(append([]types.Tool{}, fixtures...), loadSkill, readResource)
	var toolChain chains.ToolChain
	if cfg.journaled {
		toolChain = chains.ToolChain{{
			Name: "journal",
			Kind: chains.KindJournal,
			Use:  std.Journal(journal, std.WithJournalSpecs(specLookup(tools))),
		}}
	}
	cfgStores := stores.Stores{
		SessionLog:  sessions,
		Audit:       stores.NewMemoryAuditLog(),
		EventLog:    stores.NewMemoryEventLog(),
		Checkpoints: checkpoints,
	}
	if cfg.journaled {
		cfgStores.Journal = journal
	}
	options := append(std.Defaults(),
		gohan.WithStores(cfgStores),
		gohan.WithModels(cfg.model),
		gohan.WithEstimator(stdtokens.Heuristic),
		gohan.WithCompactionGuard(stdguard.NewContextGuard()),
		gohan.WithCompactionFallback(stdcontext.NewTruncate(stdcontext.WithTruncateEstimator(stdtokens.Heuristic))),
		gohan.WithModelMiddleware(limit.Limits(types.BatchLimits, types.Pricing{Input: 0.001, Output: 0.002})),
		gohan.WithLimitBaseline(types.BatchLimits),
		skills.Wire(skillSet),
	)
	if cfg.limits != nil {
		options = append(options, gohan.WithLimits("support_triage", *cfg.limits))
	}
	options = append(options,
		gohan.WithApprovalPolicySource(stdperm.PolicySource{}),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "support_triage"},
			Profile: "scripted",
			ContextPolicy: stores.ContextPolicy{
				Projections: []stores.Projection{newClearProjection()},
				Compactor: stdcontext.NewSummarize(
					stdcontext.WithSummarizeEstimator(stdtokens.Heuristic),
					stdcontext.WithSummarizeSource(func(_ context.Context, h stores.History, _ types.ModelProfile) ([]types.Block, error) {
						return []types.Block{types.Text{Text: fmt.Sprintf("Triage so far: %d messages covered.", len(h.Messages))}}, nil
					}),
				),
			},
			Assemble: func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				req := types.ModelRequest{Messages: slices.Clone(in.History)}
				blocks, err := skillProvider.Provide(ctx, in.Run)
				if err != nil {
					return types.ModelRequest{}, err
				}
				if len(blocks) > 0 {
					req.Messages = append(req.Messages, types.Message{Role: types.RoleUser, Blocks: blocks})
				}
				*requests = append(*requests, req)
				return req, nil
			},
			Tools:       tools,
			ToolChain:   toolChain,
			TaintPolicy: hook,
			Decider: policyDecider{
				"lookup_ticket":       permission.Allow,
				"load_skill":          permission.Allow,
				"read_skill_resource": permission.Allow,
				"refund_ticket":       permission.Ask,
				"send_email":          permission.Ask,
			},
		}))
	stack, err := gohan.Build(options...)
	if err != nil {
		return nil, stores.Stores{}, nil, nil, err
	}
	return stack, stores.Stores{SessionLog: sessions, Journal: journal}, tools, skillSet, nil
}

// specLookup resolves a tool name onto its registered spec, so the journal
// step reads the effect it journals.
func specLookup(tools []types.Tool) func(string) (types.ToolSpec, bool) {
	return func(name string) (types.ToolSpec, bool) {
		for _, tool := range tools {
			if tool.Spec().Name == name {
				return tool.Spec(), true
			}
		}
		return types.ToolSpec{}, false
	}
}

// classifyLeg selects the classify recipe: the scripted LLM path by
// default, the Jev-backed decider when the desk configures a Jev
// endpoint. The live provider call stays a blocked leg: no official Jev
// API exists, so an offline run constructs no Jev decider and no client.
func classifyLeg(stack *gohan.Stack, jevEndpoint string) gohan.Flow[[]types.Block, ticketLabel] {
	if jevEndpoint == "" {
		return flow.Classify(stack, "scripted", []ticketLabel{"billing", "technical", "refund"})
	}
	decider := jev.New[string, ticketLabel](
		jev.WithClient(jevEndpointClient{endpoint: jevEndpoint}),
		jev.WithStep("classify"),
	)
	return gohan.FlowFunc[[]types.Block, ticketLabel]("classify_jev", func(ctx context.Context, doc []types.Block) (ticketLabel, error) {
		d, err := decider.Decide(ctx, ticketText(doc))
		if err != nil {
			return "", fmt.Errorf("classify via jev: %w", err)
		}
		return d.Value, nil
	})
}

// ticketText flattens the ticket document into the string state the Jev
// classify decider marshals.
func ticketText(doc []types.Block) string {
	var b strings.Builder
	for _, blk := range doc {
		if t, ok := blk.(types.Text); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// composePipeline wires the desk's flow recipes: classify the ticket,
// route on the label, and on the refund route extract the entities and
// draft the reply under the refine loop with its rubric judge. A
// non-empty jevEndpoint selects the Jev-backed classify decider; the
// empty default classifies through the scripted LLM path.
func composePipeline(stack *gohan.Stack, jevEndpoint string) gohan.Flow[[]types.Block, ticketTriage] {
	classify := classifyLeg(stack, jevEndpoint)
	extractEntities := flow.Extract[ticketEntities](stack, "scripted")
	draft := flow.Extract[draftedReply](stack, "scripted")
	judge := flow.Judge[draftedReply](stack, "scripted",
		"Score the drafted reply: does it resolve the dispute and state the refunded amount?")
	refinedDraft := flow.Refine(stack, draft, judge, 0.7, 2)
	routes := map[string]gohan.Flow[ticketLabel, ticketTriage]{
		"billing":   gohan.FlowFunc[ticketLabel, ticketTriage]("route_billing", cannedReply),
		"technical": gohan.FlowFunc[ticketLabel, ticketTriage]("route_technical", cannedReply),
		"refund_dispute": gohan.FlowFunc[ticketLabel, ticketTriage]("route_refund_dispute", func(ctx context.Context, l ticketLabel) (ticketTriage, error) {
			blocks := ticketDocument(l)
			ents, err := extractEntities.Invoke(ctx, blocks)
			if err != nil {
				return ticketTriage{}, err
			}
			withEntities := append(slices.Clone(blocks), types.Text{Text: fmt.Sprintf("Extracted entities: order %s, %d cents.", ents.OrderID, ents.AmountCents)})
			reply, err := refinedDraft.Invoke(ctx, withEntities)
			if err != nil {
				return ticketTriage{}, err
			}
			return ticketTriage{Label: l, Entities: ents, Reply: reply}, nil
		}),
	}
	router := flow.Route(stack, labelRouter{}, routes)
	return flow.Pipeline(classify, router)
}

func cannedReply(_ context.Context, l ticketLabel) (ticketTriage, error) {
	return ticketTriage{Label: l, Reply: draftedReply{Subject: "We are on your ticket", Body: "A specialist answers shortly."}}, nil
}

// Run performs the offline demo: one ticket through the triage pipeline,
// then one refund delivery through the governed conversation, where the
// SideEffect ask suspends and the desk approval resumes it, and finally
// the redelivery that replays the recorded journal result.
func Run(ctx context.Context) (TriageReport, error) {
	var requests []types.ModelRequest
	model := pipelineModel()
	stack, _, _, _, err := buildStack(&requests, withModel(model))
	if err != nil {
		return TriageReport{}, err
	}
	pipeline := composePipeline(stack, os.Getenv(jevEndpointEnv))
	ctx = types.WithPrincipal(ctx, triagePrincipal())
	out, err := pipeline.Invoke(ctx, ticketDocument("refund"))
	if err != nil {
		return TriageReport{}, err
	}
	report := TriageReport{Label: out.Label, Entities: out.Entities, Reply: out.Reply, Turns: model.i}

	var deliveryRequests []types.ModelRequest
	deliveryStack, deliveryStores, _, _, err := buildStack(&deliveryRequests, withModel(refundDeliveryModel()), withJournalTool())
	if err != nil {
		return report, err
	}
	conv, err := gohan.NewNativeConversation(deliveryStack, "support_triage",
		gohan.WithConversationRuns(stores.NewMemoryRuns()),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
	)
	if err != nil {
		return report, err
	}
	deliverer := newTopicDeliverer(conv, deliveryStores.Journal)
	ticket := refundTicket{Ticket: "T-1001", Order: "A-1001", Cents: 4990}
	if _, replayed, err := deliverer.deliver(ctx, "topic-ticket-1001", ticket); err != nil {
		return report, err
	} else if replayed {
		return report, fmt.Errorf("first delivery of ticket T-1001 replayed instead of executing")
	}
	if _, replayed, err := deliverer.deliver(ctx, "topic-ticket-1001", ticket); err != nil {
		return report, err
	} else if !replayed {
		return report, fmt.Errorf("redelivery of ticket T-1001 executed a second refund")
	}
	report.Redeliveries = 1
	return report, nil
}

// hasDurableCompaction reports whether the history holds a published
// compaction message.
func hasDurableCompaction(history []types.Message) bool {
	for _, m := range history {
		for _, b := range m.Blocks {
			if _, ok := b.(types.Compaction); ok {
				return true
			}
		}
	}
	return false
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "explain" {
		if _, err := os.Stdout.Stat(); err == nil && !isTerminal(os.Stdout) {
			if err := runExplain(os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "support-triage:", err)
				os.Exit(1)
			}
			return
		}
		var buf bytes.Buffer
		if err := runExplain(&buf); err != nil {
			fmt.Fprintln(os.Stderr, "support-triage:", err)
			os.Exit(1)
		}
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, buf.Bytes(), "", "  "); err == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Print(buf.String())
		}
		return
	}
	report, err := Run(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "support-triage:", err)
		os.Exit(1)
	}
	fmt.Printf("routed %s ticket for order %s (%d cents); reply %q; scripted turns %d; redeliveries replayed %d\n",
		report.Label, report.Entities.OrderID, report.Entities.AmountCents, report.Reply.Subject, report.Turns, report.Redeliveries)
}

// isTerminal reports whether w is a character device such as an
// interactive terminal.
func isTerminal(w *os.File) bool {
	st, err := w.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// runExplain prints the resolved configuration of the support_triage flow
// exactly as std.ExplainHandler serves it: no provider call runs and no run
// budget is spent. The output is JSON when stdout is not a terminal.
func runExplain(w io.Writer) error {
	stack, _, _, _, err := buildStack(&[]types.ModelRequest{})
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explain?flow=support_triage", nil)
	std.ExplainHandler(stack).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("explain: status %d: %s", rec.Code, rec.Body.String())
	}
	_, err = w.Write(rec.Body.Bytes())
	return err
}
