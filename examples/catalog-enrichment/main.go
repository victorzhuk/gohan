// Command catalog-enrichment runs an offline catalog-enrichment demo: a
// scripted model submits one enrichment batch through a suspending tool,
// the run parks with AwaitingBatch under a single-use token, the delivered
// batch result completes the run through a quality judge and a closing
// turn. A raised live kill flag denies the submit effect in-place, and a
// 120-call turn is refused under the batch admission class while the
// agentic class admits it. No network, no API keys.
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
	"slices"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	stdflags "github.com/victorzhuk/gohan/std/flags"
	"github.com/victorzhuk/gohan/std/flow"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

// RunReport is what one demo run produced: the suspension that parked the
// batch submit, the closing text the resumed run streamed, and the quality
// pass over the delivered products.
type RunReport struct {
	Suspension types.Suspended
	Final      string
	Digest     catalogDigest
	Decision   types.Decision[float64]
}

// productCopy is one enriched row the delivered batch carries.
type productCopy struct {
	SKU  string `json:"sku"`
	Copy string `json:"copy"`
}

type batchResult struct {
	BatchID  string        `json:"batch_id"`
	State    string        `json:"state"`
	Products []productCopy `json:"products"`
}

// productClaims is the flow.Extract answer for one product: the claims its
// enriched copy makes.
type productClaims struct {
	SKU    string   `json:"sku"`
	Claims []string `json:"claims"`
}

// catalogDigest reduces the per-product claims: the SKUs in input order
// and the claim count across the batch.
type catalogDigest struct {
	SKUs   []string `json:"skus"`
	Claims int      `json:"claims"`
}

// stackHandles carries the writable doubles buildStack assembled, so the
// demo and the tests can steer flags and read the audit trail.
type stackHandles struct {
	Flags       *stdflags.Provider
	Kill        *stdflags.Control
	Audit       *stores.MemoryAuditLog
	Checkpoints *stores.MemoryCheckpoints
	Enrich      *gohantest.FakeTool
}

// buildStack assembles the demo stack: the scripted catalog flow over the
// fixture tools, the static/env flags provider, the frozen rollout class
// and the release identity. limits picks the run's admission class. The
// frozen variant defaults to the control arm.
func buildStack(model types.Model, limits types.RunLimits) (*gohan.Stack, *stackHandles, error) {
	return buildStackVariant(model, limits, controlVariant)
}

// buildStackVariant pins one rollout arm: the provider's static value and
// the frozen snapshot both carry variant, so a run under this stack
// records that arm for its tenant.
func buildStackVariant(model types.Model, limits types.RunLimits, variant string) (*gohan.Stack, *stackHandles, error) {
	provider := stdflags.NewProvider(map[string]any{
		"enrichment.publish":         false,
		"catalog.enrichment.variant": variant,
	})
	kill := &stdflags.Control{
		Flags: provider,
		FC:    types.FlagContext{Tenant: fixtureTenant, Flow: flowName},
		Keys:  []string{"enrichment.publish"},
	}
	audit := stores.NewMemoryAuditLog()
	sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	enrich, tools := fixtureTools()
	stack, err := gohan.Build(append(std.Defaults(),
		gohan.WithStores(stores.Stores{SessionLog: sessions, Audit: audit}),
		gohan.WithModels(model),
		gohan.WithLimits(flowName, limits),
		gohan.WithFlags(provider),
		gohan.WithFrozenFlags(map[string]any{"catalog.enrichment.variant": variant}),
		gohan.WithReleaseIdentity(releaseID, "", "catalog.enrichment.variant"),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: flowName},
			Profile: "scripted",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
			},
			Tools: tools,
			// The conversation installs both through permission.Gate,
			// with the live-control slot taking stdflags.GateCheck's
			// option shape: deny wins over the decider's allow.
			Decider:     auditedDecider{audit: audit},
			LiveControl: auditedKill{audit: audit, kill: kill}.check,
		}),
	)...)
	if err != nil {
		return nil, nil, err
	}
	return stack, &stackHandles{
		Flags:       provider,
		Kill:        kill,
		Audit:       audit,
		Checkpoints: stores.NewMemoryCheckpoints(),
		Enrich:      enrich,
	}, nil
}

func newConversation(stack *gohan.Stack, checkpoints *stores.MemoryCheckpoints) (gohan.Conversation, error) {
	return gohan.NewNativeConversation(stack, flowName,
		gohan.WithConversationRuns(stores.NewMemoryRuns()),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
		gohan.WithConversationCheckpoints(checkpoints),
	)
}

// Run drives the demo composition: one governed send submits the batch and
// parks the run with AwaitingBatch, the delivered batch result resumes it
// into a closing turn, and a recipe quality pass over the delivered
// products extracts per-product claims with flow.Extract, reduces them
// with flow.MapReduce and scores the digest with flow.Judge. The suspend
// message the submit tool raised is what turns the run into a resumable
// checkpoint instead of a finished turn.
func Run(ctx context.Context) (RunReport, error) {
	stack, h, err := buildStack(newCatalogScript(), types.BatchLimits)
	if err != nil {
		return RunReport{}, err
	}
	conv, err := newConversation(stack, h.Checkpoints)
	if err != nil {
		return RunReport{}, err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	var rep RunReport
	for ev, err := range conv.Send(ctx, demoSession, userMsg("Enrich the home catalog descriptions for the spring release.")) {
		if err != nil {
			return rep, err
		}
		if s, ok := ev.(types.Suspended); ok {
			rep.Suspension = s
		}
	}
	if rep.Suspension.Reason != types.AwaitingBatch {
		return rep, fmt.Errorf("run parked with %q: want %q", rep.Suspension.Reason, types.AwaitingBatch)
	}
	for ev, err := range conv.Resume(ctx, rep.Suspension.Token, gohan.Deliver(json.RawMessage(batchDelivery))) {
		if err != nil {
			return rep, err
		}
		if d, ok := ev.(types.TextDelta); ok {
			rep.Final += d.Delta
		}
	}
	var delivered batchResult
	if err := json.Unmarshal([]byte(batchDelivery), &delivered); err != nil {
		return rep, fmt.Errorf("parsing the batch delivery: %w", err)
	}
	digest, decision, err := qualityPass(ctx, stack, delivered)
	if err != nil {
		return rep, err
	}
	rep.Digest = digest
	rep.Decision = decision
	return rep, nil
}

// qualityPass runs the recipe composition over the delivered products:
// flow.Extract pulls the claims per product, flow.MapReduce reduces them
// in input order and flow.Judge scores the digest against the rubric on a
// [0, 1] scale.
func qualityPass(ctx context.Context, stack *gohan.Stack, res batchResult) (catalogDigest, types.Decision[float64], error) {
	var zero types.Decision[float64]
	extract := flow.Extract[productClaims](stack, "scripted")
	digest, err := flow.MapReduce(extract, reduceClaims).Invoke(ctx, productInputs(res.Products))
	if err != nil {
		return catalogDigest{}, zero, fmt.Errorf("reducing product claims: %w", err)
	}
	judge := flow.Judge[string](stack, "scripted", qualityRubric)
	decision, err := judge.Decide(ctx, digestSummary(digest))
	if err != nil {
		return digest, zero, fmt.Errorf("judging the digest: %w", err)
	}
	return digest, decision, nil
}

func productInputs(products []productCopy) [][]types.Block {
	inputs := make([][]types.Block, 0, len(products))
	for _, p := range products {
		inputs = append(inputs, []types.Block{types.Text{Text: fmt.Sprintf("Product %s enriched copy: %s", p.SKU, p.Copy)}})
	}
	return inputs
}

func reduceClaims(claims []productClaims) (catalogDigest, error) {
	if len(claims) == 0 {
		return catalogDigest{}, errors.New("no enriched products to reduce")
	}
	digest := catalogDigest{SKUs: make([]string, 0, len(claims))}
	for _, c := range claims {
		digest.SKUs = append(digest.SKUs, c.SKU)
		digest.Claims += len(c.Claims)
	}
	return digest, nil
}

func digestSummary(d catalogDigest) string {
	return fmt.Sprintf("%d claims across %v", d.Claims, d.SKUs)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "explain" {
		if _, err := os.Stdout.Stat(); err == nil && !isTerminal(os.Stdout) {
			if err := runExplain(os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "catalog-enrichment:", err)
				os.Exit(1)
			}
			return
		}
		var buf bytes.Buffer
		if err := runExplain(&buf); err != nil {
			fmt.Fprintln(os.Stderr, "catalog-enrichment:", err)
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
		fmt.Fprintln(os.Stderr, "catalog-enrichment:", err)
		os.Exit(1)
	}
	fmt.Println(report.Final)
	fmt.Printf("batch %v parked the run with %s; resume token %s completed it\n",
		report.Suspension.Payload, report.Suspension.Reason, report.Suspension.Token)
	fmt.Printf("quality pass: %d claims across %v scored %v by the judge\n",
		report.Digest.Claims, report.Digest.SKUs, report.Decision.Value)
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

// runExplain prints the resolved configuration of the catalog_enrichment
// flow exactly as std.ExplainHandler serves it: no provider call runs and
// no run budget is spent. The output is JSON when stdout is not a terminal.
func runExplain(w io.Writer) error {
	stack, _, err := buildStack(newCatalogScript(), types.BatchLimits)
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explain?flow=catalog_enrichment", nil)
	std.ExplainHandler(stack).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("explain: status %d: %s", rec.Code, rec.Body.String())
	}
	_, err = w.Write(rec.Body.Bytes())
	return err
}
