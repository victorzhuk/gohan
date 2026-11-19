package main

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"iter"
	"regexp"
	"strings"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	stdflags "github.com/victorzhuk/gohan/std/flags"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

const (
	flowName   = "catalog_enrichment"
	submitName = "submit_enrichment_batch"
	enrichName = "enrich_product"

	submitCallID = "call_submit_batch"

	fixtureTenant = "marketplace"
	demoSession   = "catalog-demo"

	releaseID        = "enrich-2026.46"
	controlVariant   = "control"
	treatmentVariant = "treatment"

	closingText   = "batch enrichment closed: the quality judge approved the enriched copy"
	batchDelivery = `{"batch_id":"batch-1001","state":"accepted","products":[{"sku":"SKU-1001","copy":"Wetterfeste LED-Laterne fur den Aussenbereich."},{"sku":"SKU-1002","copy":"Handgefertigte Keramikschale aus Steinzeug."}]}`
	batchID       = "batch-1001"

	qualityRubric = "Score the enriched catalog copy for clarity and claim support."
	judgeScore    = 0.93

	respondToolName = "gohan_respond"
	recipeJudgeID   = "call_recipe_judge"
	recipeExtractID = "call_recipe_extract"
)

// fixturePrincipal is the marketplace enrichment worker: session read and
// write, so the resume ownership check passes for the originator.
func fixturePrincipal() types.Principal {
	return fixturePrincipalFor(fixtureTenant)
}

// fixturePrincipalFor is one tenant's enrichment worker: session read and
// write, so the resume ownership check passes for the originator.
func fixturePrincipalFor(tenant string) types.Principal {
	return types.Principal{
		Tenant:  tenant,
		Subject: "enrichment-worker",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
	}
}

func userMsg(text string) types.Message {
	return types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}
}

func jsontextValue(s string) jsontext.Value { return jsontext.Value(s) }

// catalogScript replays the fixed turns the request decides: the opening
// batch while no tool result exists, the closing text once the submit
// settled. The std/flow recipes reach it through the gohan_respond
// fallback tool: a request carrying the rubric scores the digest, every
// other recipe request extracts the claims of the product it names.
// Stateless per request, so one model serves every session, the resumed
// run and the recipe calls.
type catalogScript struct {
	open []types.ToolUse
}

func newCatalogScript() *catalogScript {
	return &catalogScript{open: []types.ToolUse{submitCall()}}
}

// newCatalogScriptBatch opens with a wider batch for the admission class
// comparison.
func newCatalogScriptBatch(n int) *catalogScript {
	return &catalogScript{open: oversizedBatch(n)}
}

func (m *catalogScript) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "scripted"}
}

func (m *catalogScript) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		for _, c := range m.turn(req) {
			if !yield(c, nil) {
				return
			}
		}
	}
}

func (m *catalogScript) turn(req types.ModelRequest) []types.ModelChunk {
	if recipe := recipeTurn(req); recipe != nil {
		return recipe
	}
	if !hasAnyToolResult(req.Messages) {
		chunks := make([]types.ModelChunk, 0, len(m.open)+1)
		for i := range m.open {
			chunks = append(chunks, types.ModelChunk{ToolUse: &m.open[i]})
		}
		chunks = append(chunks, types.ModelChunk{Finish: types.FinishToolUse})
		return chunks
	}
	return []types.ModelChunk{
		{Kind: types.DeltaText, Delta: closingText},
		{Finish: types.FinishStop},
	}
}

// recipeTurn answers the fallback tool call a std/flow recipe makes: the
// rubric request scores the digest on a [0, 1] scale, every other recipe
// request extracts one claim set for the product the input names.
func recipeTurn(req types.ModelRequest) []types.ModelChunk {
	if len(req.Tools) != 1 || req.Tools[0].Name != respondToolName {
		return nil
	}
	text := requestText(req.Messages)
	var call types.ToolUse
	if strings.Contains(text, qualityRubric) {
		call = types.ToolUse{
			ID:   recipeJudgeID,
			Name: respondToolName,
			Args: jsontextValue(fmt.Sprintf(`{"score":%v}`, judgeScore)),
		}
	} else {
		sku := productSKU(text)
		call = types.ToolUse{
			ID:   recipeExtractID,
			Name: respondToolName,
			Args: jsontextValue(fmt.Sprintf(`{"sku":%q,"claims":["claim %s"]}`, sku, sku)),
		}
	}
	return []types.ModelChunk{{ToolUse: &call, Finish: types.FinishToolUse}}
}

var skuPattern = regexp.MustCompile(`SKU-[0-9]+`)

func productSKU(text string) string {
	if sku := skuPattern.FindString(text); sku != "" {
		return sku
	}
	return "SKU-UNKNOWN"
}

// requestText renders the text blocks of one model request, so the script
// can tell the recipe turns apart by their content.
func requestText(msgs []types.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		for _, bl := range m.Blocks {
			if t, ok := bl.(types.Text); ok {
				b.WriteString(t.Text)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func hasAnyToolResult(msgs []types.Message) bool {
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if _, ok := b.(types.ToolResult); ok {
				return true
			}
		}
	}
	return false
}

func hasToolResult(msgs []types.Message, id string) bool {
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if r, ok := b.(types.ToolResult); ok && r.ID == id {
				return true
			}
		}
	}
	return false
}

// submitCall is the opening turn's sole call: the provider batch path.
func submitCall() types.ToolUse {
	return types.ToolUse{
		ID:   submitCallID,
		Name: submitName,
		Args: jsontextValue(`{"catalog":"home","rows":42,"locale":"de-DE"}`),
	}
}

// oversizedBatch is the enrichment fan-out the admission classes judge.
func oversizedBatch(n int) []types.ToolUse {
	calls := make([]types.ToolUse, 0, n)
	for i := range n {
		calls = append(calls, types.ToolUse{
			ID:   fmt.Sprintf("call_enrich_%03d", i),
			Name: enrichName,
			Args: jsontextValue(`{"sku":"SKU-1001","locale":"de-DE"}`),
		})
	}
	return calls
}

// submitBatchTool raises the suspension itself: AwaitingBatch with the
// batch id as the payload the resume delivers against.
type submitBatchTool struct{}

func (submitBatchTool) Spec() types.ToolSpec {
	return types.ToolSpec{
		Name:        submitName,
		Description: "Submit one catalog enrichment batch to the provider batch path.",
		Effect:      types.SideEffect,
		Risk:        types.RiskMedium,
	}
}

func (submitBatchTool) Call(_ context.Context, _ json.RawMessage) (types.ToolResult, error) {
	return types.ToolResult{}, gohan.SuspendTool(types.AwaitingBatch, batchID)
}

// fixtureTools assembles the tool doubles one stack owns: the suspending
// submit and that stack's own enrich double, so no call history leaks
// between stacks built in one process.
func fixtureTools() (*gohantest.FakeTool, []types.Tool) {
	enrich := gohantest.NewFakeTool(enrichName,
		gohantest.WithToolSpec(func(s *types.ToolSpec) {
			s.Description = "Rewrite one product description from the provider batch output."
			s.Effect = types.ReadOnly
		}),
		gohantest.WithToolResult(types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: `{"sku":"SKU-1001","copy":"Wetterfeste LED-Laterne fur den Aussenbereich."}`}},
		}),
	)
	return enrich, []types.Tool{submitBatchTool{}, enrich}
}

// auditedDecider is the flow's tool policy: every call the gate reaches is
// allowed on the record. The live kill check denies ahead of it.
type auditedDecider struct {
	audit *stores.MemoryAuditLog
}

func (d auditedDecider) Decide(ctx context.Context, inv *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	appendToolDecision(ctx, d.audit, inv, "allow", "")
	return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
}

// auditedKill wraps the stdflags live control and records the denials it
// hands the gate, so the audit trail names the kill decision.
type auditedKill struct {
	audit *stores.MemoryAuditLog
	kill  *stdflags.Control
}

func (k auditedKill) check(ctx context.Context, inv *permission.ToolInvocation) (types.TaintAction, string) {
	action, reason := k.kill.Check(ctx, inv)
	if action == types.TaintDeny {
		appendToolDecision(ctx, k.audit, inv, "deny", reason)
	}
	return action, reason
}

// appendToolDecision records one tool.decision entry keyed to the run the
// gate resolved from the context.
func appendToolDecision(ctx context.Context, audit *stores.MemoryAuditLog, inv *permission.ToolInvocation, decision, reason string) {
	_ = audit.Append(ctx, stores.AuditRecord{
		Kind:      stores.AuditToolDecision,
		SessionID: inv.Run.SessionID,
		RunID:     inv.Run.RunID,
		Flow:      flowName,
		Tool:      inv.Spec.Name,
		Decision:  decision,
		Reason:    reason,
	})
}
