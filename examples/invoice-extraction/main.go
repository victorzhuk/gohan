// Command invoice-extraction runs an offline invoice demo: a delivered
// PDF arrives as a File block, the extraction recipe decodes it into an
// Invoice under the derived strict schema, and the nightly batch books the
// invoice in a mock ERP through the journal-backed booking tool. No
// network, no keys, no daemon.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/flow"
	stdlimit "github.com/victorzhuk/gohan/std/limit"
	stdstructured "github.com/victorzhuk/gohan/std/structured"
	stdtokens "github.com/victorzhuk/gohan/std/tokens"
)

// flowName is the registered flow the batch composition drives and the
// explain endpoint reports.
const flowName = "invoice_extraction"

// demoReport is what one offline run produced: the extracted invoice, the
// booking result the journal recorded, and the ERP read-back that
// verifies the booking.
type demoReport struct {
	Invoice  Invoice
	Booking  string
	ReadBack string
}

// assembleHistory is the batch flow's assembly: the assembled request is
// the persisted history, which already carries the appended delivery.
func assembleHistory(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
	return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
}

// batchTools builds the fixture tools: the booking and the ERP read-back
// over the mock ERP.
func batchTools(erp *fakeERP) []types.Tool {
	readBack, err := gohan.NewTool("erp_invoice",
		"Read a booked invoice back from the ERP.",
		func(_ context.Context, args struct {
			InvoiceID string `json:"invoice_id"`
		}) (string, error) {
			b, ok := erp.lookup(args.InvoiceID)
			if !ok {
				return "no booking recorded for " + args.InvoiceID, nil
			}
			return readBackText(args.InvoiceID, b), nil
		},
		gohan.WithEffect(types.ReadOnly),
	)
	if err != nil {
		// Unreachable: the name and the argument schema are always valid.
		panic(err)
	}
	return []types.Tool{bookingTool{erp: erp}, readBack}
}

// buildBatchStack registers the invoice_extraction native flow over the
// fixture tools and stores: the flow declares its File block, the scripted
// profile carries it Preserved, and std.Journal owns reservation and
// completion of the side-effecting booking calls.
func buildBatchStack(model types.Model, erp *fakeERP, journal *stores.MemoryJournal) (*gohan.Stack, *stores.MemorySessionLog, error) {
	tools := batchTools(erp)
	specs := func(name string) (types.ToolSpec, bool) {
		for _, tool := range tools {
			if tool.Spec().Name == name {
				return tool.Spec(), true
			}
		}
		return types.ToolSpec{}, false
	}
	toolChain := chains.ToolChain{{
		Name: "journal",
		Kind: chains.KindJournal,
		Use:  std.Journal(journal, std.WithJournalSpecs(specs)),
	}}
	sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	batchLimits := types.RunLimits{
		MaxTurns:            20,
		MaxToolCalls:        40,
		MaxCost:             100,
		MaxWallClock:        time.Minute,
		SoftRatio:           0.8,
		MaxDepth:            1,
		MaxParallelChildren: 4,
		MaxParallelTools:    4,
	}
	stack, err := gohan.Build(append(std.Defaults(),
		gohan.WithStores(stores.Stores{SessionLog: sessions, Audit: stores.NewMemoryAuditLog(), Journal: journal}),
		gohan.WithModels(model),
		gohan.WithEstimator(stdtokens.Heuristic),
		gohan.WithLimitBaseline(batchLimits),
		gohan.WithModelMiddleware(stdlimit.Limits(batchLimits, types.Pricing{Input: 0.001, Output: 0.002})),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{
				Name:   flowName,
				Blocks: []types.BlockKind{types.KindFile},
			},
			Profile:   model.Profile().Name,
			Assemble:  assembleHistory,
			Tools:     tools,
			ToolChain: toolChain,
			Decider:   policyDecider{"book_invoice": permission.Allow, "erp_invoice": permission.Allow},
		}),
	)...)
	if err != nil {
		return nil, nil, err
	}
	return stack, sessions, nil
}

// batchConversation opens the governed conversation for the batch flow
// over fresh run and event stores; checkpoints wire in only where a
// suspension needs them.
func batchConversation(stack *gohan.Stack, checkpoints stores.Checkpoints) (gohan.Conversation, error) {
	opts := []gohan.ConversationOption{
		gohan.WithConversationRuns(stores.NewMemoryRuns()),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
	}
	if checkpoints != nil {
		opts = append(opts, gohan.WithConversationCheckpoints(checkpoints))
	}
	return gohan.NewNativeConversation(stack, flowName, opts...)
}

// extractFlow builds the extraction recipe over the delivered File block:
// the strict schema NewToolSchema(true) derives for Invoice pins the
// request, and NewValidateRepair(1) bounds the repair turns before
// ErrStructuredOutput. The model's own answer is the scripted fixture.
func extractFlow(model types.Model) (gohan.Flow[[]types.Block, Invoice], error) {
	schema, err := stdstructured.NewToolSchema(true).Schema(reflect.TypeFor[Invoice]())
	if err != nil {
		return nil, err
	}
	stack, err := gohan.Build(
		gohan.WithModels(model),
		gohan.WithPrompts(chains.PromptSet{}),
	)
	if err != nil {
		return nil, err
	}
	return flow.Extract[Invoice](stack, model.Profile().Name,
		flow.WithSchema(schema),
		flow.WithRepairs(stdstructured.NewValidateRepair(1).Max),
	), nil
}

func extractInvoice(ctx context.Context, model types.Model) (Invoice, error) {
	extract, err := extractFlow(model)
	if err != nil {
		return Invoice{}, err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	return extract.Invoke(ctx, []types.Block{fixtureInvoiceFile()})
}

// readResults pairs the persisted tool uses with their results and returns
// the booking and read-back texts the run recorded.
func readResults(ctx context.Context, sessions *stores.MemorySessionLog) (string, string, error) {
	loaded, err := sessions.Load(ctx, batchSession)
	if err != nil {
		return "", "", err
	}
	ids := make(map[string]string)
	var booking, readBack string
	for _, m := range loaded.Messages {
		for _, b := range m.Blocks {
			switch v := b.(type) {
			case types.ToolUse:
				ids[v.ID] = v.Name
			case types.ToolResult:
				switch ids[v.ID] {
				case "book_invoice":
					booking = resultText(v)
				case "erp_invoice":
					readBack = resultText(v)
				}
			}
		}
	}
	return booking, readBack, nil
}

func resultText(res types.ToolResult) string {
	for _, b := range res.Content {
		if t, ok := b.(types.Text); ok {
			return t.Text
		}
	}
	return ""
}

// Run extracts the delivered invoice, books it through the nightly batch
// and verifies the ERP read-back against the booked reference and the
// extracted total: one offline pass over the extraction recipe and the
// governed flow, with no provider, no network and no credential.
func Run(ctx context.Context) (demoReport, error) {
	extract, err := extractFlow(answerModel(constrainedProfile(), types.DeltaText, fixtureInvoiceText))
	if err != nil {
		return demoReport{}, fmt.Errorf("extract %s: %w", fixtureInvoiceID, err)
	}
	book := gohan.FlowFunc[Invoice, demoReport]("book_invoice", func(ctx context.Context, inv Invoice) (demoReport, error) {
		erp := newFakeERP()
		journal := stores.NewMemoryJournal()
		model := &scriptedModel{profile: fixtureProfile("scripted", types.Preserved), turns: [][]types.ModelChunk{
			bookTurn("call_book_1", bookingArgs(inv)),
			readBackTurn("call_readback_1", inv.ID),
			closeTurn("Batch booked " + inv.ID + "."),
		}}
		booking, readBack, err := runNightlyBatch(ctx, erp, journal, model)
		if err != nil {
			return demoReport{}, fmt.Errorf("book %s: %w", inv.ID, err)
		}
		b, ok := erp.lookup(inv.ID)
		if !ok {
			return demoReport{}, fmt.Errorf("the batch booked no %s in the ERP", inv.ID)
		}
		if b.Cents != invoiceCents(inv.Total) {
			return demoReport{}, fmt.Errorf("the ERP booked %d cents for %s: want the extracted total %d", b.Cents, inv.ID, invoiceCents(inv.Total))
		}
		if !strings.Contains(booking, b.Ref) {
			return demoReport{}, fmt.Errorf("booking result %q does not name the booked reference %q", booking, b.Ref)
		}
		if want := readBackText(inv.ID, b); readBack != want {
			return demoReport{}, fmt.Errorf("ERP read-back %q: want %q", readBack, want)
		}
		return demoReport{Invoice: inv, Booking: booking, ReadBack: readBack}, nil
	})
	return flow.Pipeline(extract, book).Invoke(types.WithPrincipal(ctx, fixturePrincipal()), []types.Block{fixtureInvoiceFile()})
}

// runNightlyBatch drives one batch delivery through the governed flow: the
// scripted model books the invoice and reads it back, the harness
// persists the history, and the recorded results are read from the
// session log.
func runNightlyBatch(ctx context.Context, erp *fakeERP, journal *stores.MemoryJournal, model types.Model) (string, string, error) {
	stack, sessions, err := buildBatchStack(model, erp, journal)
	if err != nil {
		return "", "", err
	}
	conv, err := batchConversation(stack, nil)
	if err != nil {
		return "", "", err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	for _, err := range conv.Send(ctx, batchSession, fixtureDelivery()) {
		if err != nil {
			return "", "", err
		}
	}
	return readResults(ctx, sessions)
}

// batchRun is one nightly batch pass that suspended on the provider batch
// and resumed: the suspension the run recorded, the checkpoint the token
// resolves to, the terminal events the resume delivered, and the booking
// the resumed run wrote, as the ERP recorded it.
type batchRun struct {
	Suspension    types.Suspended
	Checkpoint    stores.Checkpoint
	ResumeEvents  []types.Event
	Booking       string
	ReadBack      string
	Booked        erpBooking
	ERPWrites     int
	TokenConsumed bool
}

// composeNightlyBatch runs the batch delivery the way a nightly schedule
// would: the scripted model suspends the submission with AwaitingBatch
// before its first answer, the checkpoint persists, and Resume delivers
// the completed batch result and drives the booking through the journal.
func composeNightlyBatch(ctx context.Context) (batchRun, error) {
	erp := newFakeERP()
	journal := stores.NewMemoryJournal()
	model := &scriptedModel{
		profile: fixtureProfile("scripted", types.Preserved),
		turns: [][]types.ModelChunk{
			bookTurn("call_book_1", bookingArgs(fixtureInvoice())),
			readBackTurn("call_readback_1", fixtureInvoiceID),
			closeTurn("Batch booked " + fixtureInvoiceID + " after the provider batch completed."),
		},
		suspendAt: 1,
	}
	stack, sessions, err := buildBatchStack(model, erp, journal)
	if err != nil {
		return batchRun{}, err
	}
	checkpoints := stores.NewMemoryCheckpoints()
	conv, err := batchConversation(stack, checkpoints)
	if err != nil {
		return batchRun{}, err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	var rep batchRun
	for ev, err := range conv.Send(ctx, batchSession, fixtureDelivery()) {
		if err != nil {
			return rep, err
		}
		if s, ok := ev.(types.Suspended); ok {
			rep.Suspension = s
		}
	}
	if rep.Suspension.Token == "" {
		return rep, errors.New("the batch submission suspended without a resume token")
	}
	if rep.Suspension.Reason != types.AwaitingBatch {
		return rep, fmt.Errorf("suspension reason %q: want %q", rep.Suspension.Reason, types.AwaitingBatch)
	}
	cp, err := checkpoints.Peek(ctx, rep.Suspension.Token)
	if err != nil {
		return rep, fmt.Errorf("peek resume token: %w", err)
	}
	if cp.RunID == "" || cp.SessionID != batchSession || cp.Flow != flowName || cp.Reason != types.AwaitingBatch {
		return rep, fmt.Errorf("checkpoint names run %q session %q flow %q reason %q: want the suspended batch run", cp.RunID, cp.SessionID, cp.Flow, cp.Reason)
	}
	rep.Checkpoint = cp
	batchResult := json.RawMessage(`{"batch_id":"batch-2026-06-01","status":"completed","output_file_id":"out-0042.jsonl"}`)
	for ev, err := range conv.Resume(ctx, rep.Suspension.Token, gohan.Deliver(batchResult)) {
		if err != nil {
			return rep, fmt.Errorf("resume: %w", err)
		}
		rep.ResumeEvents = append(rep.ResumeEvents, ev)
	}
	dones := 0
	for _, ev := range rep.ResumeEvents {
		if s, ok := ev.(types.Suspended); ok {
			return rep, fmt.Errorf("the resumed run suspended again with reason %q", s.Reason)
		}
		if d, ok := ev.(types.Done); ok && d.Reason == types.StopCompleted {
			dones++
		}
	}
	if dones != 1 {
		return rep, fmt.Errorf("the resumed run recorded %d completing terminals: want one", dones)
	}
	booking, readBack, err := readResults(ctx, sessions)
	if err != nil {
		return rep, err
	}
	rep.Booking = booking
	rep.ReadBack = readBack
	booked, ok := erp.lookup(fixtureInvoiceID)
	if !ok {
		return rep, fmt.Errorf("the resumed run booked no %s in the ERP", fixtureInvoiceID)
	}
	rep.Booked = booked
	rep.ERPWrites = erp.writeCount()
	_, err = checkpoints.Peek(ctx, rep.Suspension.Token)
	rep.TokenConsumed = errors.Is(err, types.ErrTokenConsumed)
	if !rep.TokenConsumed {
		return rep, fmt.Errorf("post-resume peek returned %v: want a consumed token", err)
	}
	return rep, nil
}

// replayRun is one batch session driven twice over the same delivery: the
// booking text each run recorded, the journal entries the fingerprint
// lists, and how often the ERP write ran.
type replayRun struct {
	FirstBooking  string
	ReplayBooking string
	Entries       []stores.Entry
	ERPWrites     int
}

// composeBatchReplay drives the same delivery twice: the second send is
// the redelivery whose model repeats the booking call, and the journal
// answers it with the recorded result instead of a second ERP write.
func composeBatchReplay(ctx context.Context) (replayRun, error) {
	erp := newFakeERP()
	journal := stores.NewMemoryJournal()
	model := &scriptedModel{
		profile: fixtureProfile("scripted", types.Preserved),
		turns: [][]types.ModelChunk{
			bookTurn("call_book_1", bookingArgs(fixtureInvoice())),
			closeTurn("Booked " + fixtureInvoiceID + " on the first delivery."),
			bookTurn("call_book_1", bookingArgs(fixtureInvoice())),
			closeTurn("Replayed the booking for " + fixtureInvoiceID + "."),
		},
	}
	stack, sessions, err := buildBatchStack(model, erp, journal)
	if err != nil {
		return replayRun{}, err
	}
	conv, err := batchConversation(stack, nil)
	if err != nil {
		return replayRun{}, err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	for range 2 {
		for _, err := range conv.Send(ctx, batchSession, fixtureDelivery()) {
			if err != nil {
				return replayRun{}, err
			}
		}
	}
	loaded, err := sessions.Load(ctx, batchSession)
	if err != nil {
		return replayRun{}, err
	}
	ids := make(map[string]string)
	var bookings []string
	for _, m := range loaded.Messages {
		for _, b := range m.Blocks {
			switch v := b.(type) {
			case types.ToolUse:
				ids[v.ID] = v.Name
			case types.ToolResult:
				if ids[v.ID] == "book_invoice" {
					bookings = append(bookings, resultText(v))
				}
			}
		}
	}
	if len(bookings) != 2 {
		return replayRun{}, fmt.Errorf("the session holds %d booking results: want one per delivery", len(bookings))
	}
	fp := std.CanonicalFingerprint("book_invoice", bookingArgs(fixtureInvoice()))
	entries, err := journal.ByFingerprint(ctx, batchSession, fp)
	if err != nil {
		return replayRun{}, err
	}
	return replayRun{
		FirstBooking:  bookings[0],
		ReplayBooking: bookings[1],
		Entries:       entries,
		ERPWrites:     erp.writeCount(),
	}, nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "explain" {
		if _, err := os.Stdout.Stat(); err == nil && !isTerminal(os.Stdout) {
			if err := runExplain(os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "invoice-extraction:", err)
				os.Exit(1)
			}
			return
		}
		var buf bytes.Buffer
		if err := runExplain(&buf); err != nil {
			fmt.Fprintln(os.Stderr, "invoice-extraction:", err)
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
		fmt.Fprintln(os.Stderr, "invoice-extraction:", err)
		os.Exit(1)
	}
	fmt.Printf("extracted %s: total %.2f, %d line(s)\n", report.Invoice.ID, report.Invoice.Total, len(report.Invoice.Lines))
	fmt.Println(report.Booking)
	fmt.Println(report.ReadBack)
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

// runExplain prints the resolved configuration of the invoice_extraction
// flow exactly as std.ExplainHandler serves it: no provider call runs and
// no run budget is spent. The output is JSON when stdout is not a terminal.
func runExplain(w io.Writer) error {
	model := &scriptedModel{profile: fixtureProfile("scripted", types.Preserved)}
	stack, _, err := buildBatchStack(model, newFakeERP(), stores.NewMemoryJournal())
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explain?flow=invoice_extraction", nil)
	std.ExplainHandler(stack).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("explain: status %d: %s", rec.Code, rec.Body.String())
	}
	_, err = w.Write(rec.Body.Bytes())
	return err
}
