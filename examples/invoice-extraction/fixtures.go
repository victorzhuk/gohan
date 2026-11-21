// Fixture layer of the invoice-extraction demo: the delivered invoice PDF,
// the scripted model turns, the mock ERP and the journal-backed booking
// tool. Everything runs in-process; nothing reaches a network, a
// filesystem, a credential or a daemon.
package main

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"math"
	"sync"

	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

// Invoice is the document the extraction flow yields for one delivered
// PDF: the supplier id, the total and the priced lines the booking posts.
type Invoice struct {
	ID    string        `json:"invoice_id" desc:"supplier invoice id"`
	Total float64       `json:"total" min:"0.01" bounds:"min=0.01"`
	Lines []InvoiceLine `json:"lines"`
}

// InvoiceLine is one priced position on an Invoice.
type InvoiceLine struct {
	SKU   string  `json:"sku" desc:"stock keeping unit"`
	Qty   int     `json:"qty" min:"1" bounds:"min=1"`
	Price float64 `json:"price" min:"0"`
}

// fixtureInvoiceID is the invoice every fixture turn and assertion names.
const fixtureInvoiceID = "INV-2026-0042"

// batchSession is the session id the nightly batch drives; it keys the
// run rows and the journal entries the booking reserves.
const batchSession = "invoice-batch-0042"

// fixtureInvoiceText is the extracted answer the scripted model streams:
// the fixture invoice exactly as Extract[Invoice] decodes it.
const fixtureInvoiceText = `{"invoice_id":"INV-2026-0042","total":1495,"lines":[{"sku":"GWN-TILE-40","qty":40,"price":37.375}]}`

// fixtureInvoice is the invoice the fixture delivery carries: the fixture
// answer decoded, so the booking payload cannot drift from the extraction
// answer.
func fixtureInvoice() Invoice {
	var inv Invoice
	if err := json.Unmarshal([]byte(fixtureInvoiceText), &inv); err != nil {
		panic("fixture invoice: " + err.Error())
	}
	return inv
}

// fixtureDeliveryText is the note that rides the nightly delivery message.
const fixtureDeliveryText = "Book invoice INV-2026-0042 from tonight's delivery."

// fixtureDelivery is the nightly delivery message: the invoice PDF as a
// File block plus the booking instruction.
func fixtureDelivery() types.Message {
	return types.Message{
		Role: types.RoleUser,
		Blocks: []types.Block{
			fixtureInvoiceFile(),
			types.Text{Text: fixtureDeliveryText},
		},
	}
}

// fixtureInvoiceFile is the delivered PDF as a File block: a small
// in-memory stand-in for the scanned document.
func fixtureInvoiceFile() types.File {
	return types.File{
		MIME: "application/pdf",
		Name: fixtureInvoiceID + ".pdf",
		Data: []byte("%PDF-1.4 fixture scan of invoice INV-2026-0042, total 1495.00"),
	}
}

// fixtureProfile is a scripted provider profile. The batch flow declares
// its File block, so the profile must carry a fidelity entry for it; the
// blob caps admit the fixture document inline.
func fixtureProfile(name string, file types.Fidelity) types.ModelProfile {
	return types.ModelProfile{
		Name:          name,
		ContextWindow: 8000,
		Caps: types.Caps{
			Fidelity: map[types.BlockKind]types.Fidelity{types.KindFile: file},
			Blobs:    types.BlobCaps{MaxBytes: 1 << 20, MaxPerRequest: 4},
		},
	}
}

// constrainedProfile declares the constrained cap, so Extract pins the
// derived schema on the request instead of offering gohan_respond.
func constrainedProfile() types.ModelProfile {
	p := fixtureProfile("paper", types.Preserved)
	p.Caps.Constrained = true
	return p
}

// fallbackProfile omits the cap, so Extract offers gohan_respond with the
// derived schema and repairs under the validate/repair loop.
func fallbackProfile() types.ModelProfile {
	return fixtureProfile("paper", types.Preserved)
}

// fixturePrincipal is the accounts-payable clerk that owns the batch
// session: read and write scopes, no approve scope, so the fixture
// decider rules every call.
func fixturePrincipal() types.Principal {
	return types.Principal{
		Tenant:  "acme",
		Subject: "ap-clerk",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
	}
}

// jsontextArgs wraps raw JSON as the jsontext.Value tool arguments carry.
func jsontextArgs(s string) (v jsontext.Value) {
	return jsontext.Value(s)
}

func turnUsage(in, out int) *types.Usage {
	return &types.Usage{InputTokens: in, OutputTokens: out}
}

// scriptedModel replays fixed chunk sequences, one per model call, and
// records every request it received. suspendAt suspends that provider
// entry with AwaitingBatch before any answer; zero runs every entry. It is
// safe for one sequential run, which is all a demo needs.
type scriptedModel struct {
	profile   types.ModelProfile
	turns     [][]types.ModelChunk
	i         int
	suspendAt int
	requests  []types.ModelRequest
}

func (m *scriptedModel) Profile() types.ModelProfile { return m.profile }

func (m *scriptedModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	// The detached title child run reuses this model: it gets a fixed
	// answer that leaves the scripted primary turns and the recorded
	// requests untouched.
	if req.Metadata.CostTags.Feature == "title" {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: `"Invoice INV-2026-0042 Booked"`}, nil)
		}
	}
	m.requests = append(m.requests, req)
	if m.suspendAt > 0 && len(m.requests) == m.suspendAt {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{}, &types.SuspendError{Reason: types.AwaitingBatch})
		}
	}
	return func(yield func(types.ModelChunk, error) bool) {
		if m.i >= len(m.turns) {
			yield(types.ModelChunk{}, errors.New("fixture: no scripted turns left"))
			return
		}
		for _, c := range m.turns[m.i] {
			if !yield(c, nil) {
				return
			}
		}
		m.i++
	}
}

// answerModel scripts one chunk-streamed answer per model call under the
// given chunk kind: DeltaText for the constrained decoding, DeltaToolArgs
// for the schema-tool fallback.
func answerModel(profile types.ModelProfile, kind types.DeltaKind, answers ...string) *scriptedModel {
	turns := make([][]types.ModelChunk, 0, len(answers))
	for _, a := range answers {
		turns = append(turns, []types.ModelChunk{
			{Kind: kind, Delta: a},
			{Finish: types.FinishStop, Usage: turnUsage(90, 24)},
		})
	}
	return &scriptedModel{profile: profile, turns: turns}
}

// bookTurn is the model turn that books an invoice with the given
// arguments.
func bookTurn(callID string, args json.RawMessage) []types.ModelChunk {
	return []types.ModelChunk{
		{ToolUse: &types.ToolUse{ID: callID, Name: "book_invoice", Args: jsontextArgs(string(args))}},
		{Finish: types.FinishToolUse, Usage: turnUsage(120, 24)},
	}
}

// readBackTurn is the model turn that verifies an invoice's booking in the
// ERP.
func readBackTurn(callID, invoiceID string) []types.ModelChunk {
	return []types.ModelChunk{
		{ToolUse: &types.ToolUse{ID: callID, Name: "erp_invoice", Args: jsontextArgs(`{"invoice_id":"` + invoiceID + `"}`)}},
		{Finish: types.FinishToolUse, Usage: turnUsage(48, 12)},
	}
}

// closeTurn is the assistant text that ends a run.
func closeTurn(text string) []types.ModelChunk {
	return []types.ModelChunk{
		{Kind: types.DeltaText, Delta: text},
		{Finish: types.FinishStop, Usage: turnUsage(40, 10)},
	}
}

// invoiceCents is an invoice total as the whole cents the booking posts.
func invoiceCents(total float64) int64 {
	return int64(math.Round(total * 100))
}

// bookingArgs is the canonical booking payload for an invoice, so
// repeated deliveries of the same invoice share one journal fingerprint.
func bookingArgs(inv Invoice) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"invoice_id":%q,"amount_cents":%d}`, inv.ID, invoiceCents(inv.Total)))
}

// erpBooking is what the mock ERP records for one booked invoice: the
// booking reference and the booked total in cents.
type erpBooking struct {
	Ref   string
	Cents int64
}

// fakeERP is the mock ERP the booking writes to and the read-back reads
// from: one map of invoice id to the recorded booking, plus the write
// count the exactly-once assertion reads.
type fakeERP struct {
	mu       sync.Mutex
	bookings map[string]erpBooking
	writes   int
}

func newFakeERP() *fakeERP {
	return &fakeERP{bookings: make(map[string]erpBooking)}
}

func (e *fakeERP) book(invoiceID string, cents int64) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.writes++
	ref := fmt.Sprintf("ERP-2026-%04d", e.writes)
	e.bookings[invoiceID] = erpBooking{Ref: ref, Cents: cents}
	return ref
}

func (e *fakeERP) lookup(invoiceID string) (erpBooking, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, ok := e.bookings[invoiceID]
	return b, ok
}

// readBackText is the canonical ERP read-back for a booked invoice: the
// reference and the booked total the ERP holds.
func readBackText(invoiceID string, b erpBooking) string {
	return fmt.Sprintf("booking %s is recorded for %s with total %.2f", b.Ref, invoiceID, float64(b.Cents)/100)
}

func (e *fakeERP) writeCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.writes
}

// bookingTool is the booking path: it reserves the invoice's call key in
// the journal, writes the ERP once, and completes the entry so a replay of
// the same key returns the recorded result instead of a second write. A
// reserved key with no recorded outcome reports Unknown and names the
// read-back tool, so a retried call verifies instead of re-writing.
type bookingTool struct {
	erp     *fakeERP
	journal *stores.MemoryJournal
	session string
}

func (t bookingTool) Spec() types.ToolSpec {
	return types.ToolSpec{
		Name:        "book_invoice",
		Description: "Book a validated invoice in the ERP.",
		Effect:      types.SideEffect,
		Risk:        types.RiskMedium,
		ReadBack:    "erp_invoice",
	}
}

func (t bookingTool) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	var in struct {
		InvoiceID   string `json:"invoice_id"`
		AmountCents int64  `json:"amount_cents"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return types.ToolResult{}, err
	}
	key := types.CallKey{SessionID: t.session, CallID: in.InvoiceID}
	entry, created, err := t.journal.Reserve(ctx, key, "book_invoice", std.CanonicalFingerprint("book_invoice", args), args)
	if err != nil {
		return types.ToolResult{}, err
	}
	if !created && entry.State == stores.Completed {
		return entry.Result, nil
	}
	if !created {
		return types.ToolResult{
			Outcome: types.Unknown,
			Content: []types.Block{types.Text{Text: "booking outcome unknown for " + in.InvoiceID + "; verify with erp_invoice"}},
		}, nil
	}
	ref := t.erp.book(in.InvoiceID, in.AmountCents)
	res := types.ToolResult{
		Outcome: types.Succeeded,
		Content: []types.Block{types.Text{Text: "booked invoice " + in.InvoiceID + " as " + ref}},
	}
	if err := t.journal.Complete(ctx, key, res); err != nil {
		return types.ToolResult{}, err
	}
	return res, nil
}

// policyDecider is the fixture policy: the booking and the read-back pass,
// so the batch never suspends on a pending approval.
type policyDecider map[string]permission.Verdict

func (p policyDecider) Decide(_ context.Context, inv *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	v, ok := p[inv.Spec.Name]
	if !ok {
		return types.Decision[permission.Verdict]{Value: permission.Ask}, nil
	}
	return types.Decision[permission.Verdict]{Value: v, Confidence: 1}, nil
}
