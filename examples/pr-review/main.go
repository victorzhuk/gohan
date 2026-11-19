// Command pr-review reviews a fixture diff offline: flow.MapReduce fans
// the hunks out to a flow.Judge-scored child under a review rubric, the
// reduce phase folds the judgments into a brief, and one governed call
// renders the summary. Every registered tool is ReadOnly, the judged suite
// replays from a committed cassette in strict mode, and the release
// surfaces — delta gate, pass@k, version drift and the shadow challenger —
// compose over the same fixture. No network, no API keys.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/evals"
	"github.com/victorzhuk/gohan/std/flow"
)

// hunkReview is one MapReduce mid-result: the hunk's position, the judge's
// score and the reviewer-facing finding the score selects.
type hunkReview struct {
	Hunk    int
	Score   float64
	Finding string
}

// Review is what one pr-review run produced: one mid-result per hunk and
// the summary the governed call rendered from the reduce brief.
type Review struct {
	Findings []hunkReview
	Summary  string
}

// finding words the reviewer-facing verdict a judged score carries; the
// score= prefix is the seam the shadow scorer reads back.
func finding(score float64) string {
	if score < passThreshold {
		return fmt.Sprintf("score=%.2f needs a reviewer before merge", score)
	}
	return fmt.Sprintf("score=%.2f safe to merge", score)
}

// judgeChild scores one hunk through flow.Judge under the fixture rubric.
func judgeChild(stack *gohan.Stack) gohan.Flow[string, hunkReview] {
	judge := flow.Judge[string](stack, fixtureProfileName, reviewRubric)
	return gohan.FlowFunc[string, hunkReview]("judge_hunk", func(ctx context.Context, hunk string) (hunkReview, error) {
		d, err := judge.Decide(ctx, hunk)
		if err != nil {
			return hunkReview{}, err
		}
		return hunkReview{Hunk: hunkIndex(hunk) + 1, Score: d.Value, Finding: finding(d.Value)}, nil
	})
}

// reviewDiff reviews the hunks: flow.MapReduce fans them out to the
// judge-scored child and restores input order; the reduce phase folds the
// mid-results into the brief one governed call renders the summary from.
func reviewDiff(ctx context.Context, stack *gohan.Stack, hunks []string) (Review, error) {
	mr := flow.MapReduce(judgeChild(stack),
		func(mids []hunkReview) ([]hunkReview, error) { return mids, nil },
		flow.WithParallelism(len(hunks)),
	)
	findings, err := mr.Invoke(ctx, hunks)
	if err != nil {
		return Review{}, err
	}
	summarizer := flow.Extract[reviewSummary](stack, fixtureProfileName)
	out, err := summarizer.Invoke(ctx, []types.Block{types.Text{Text: reduceBrief(findings)}})
	if err != nil {
		return Review{}, err
	}
	return Review{Findings: findings, Summary: out.Summary}, nil
}

// reduceBrief folds the mid-results into the text the summary call reads.
func reduceBrief(findings []hunkReview) string {
	var b strings.Builder
	b.WriteString(summaryBriefMarker + ":")
	for _, f := range findings {
		fmt.Fprintf(&b, "\n- hunk %d %s", f.Hunk, f.Finding)
	}
	return b.String()
}

type reviewSummary struct {
	Summary string `json:"summary"`
}

// Run reviews the fixture diff offline: MapReduce over hunks feeding the
// judge-scored child, then the summary. It runs the whole demo the main
// command prints.
func Run(ctx context.Context) (Review, error) {
	stack, _, err := buildStack()
	if err != nil {
		return Review{}, err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	return reviewDiff(ctx, stack, fixtureHunks())
}

// judgedSuite runs the judged suite once and returns the per-hunk scores
// the model named by scores serves.
func judgedSuite(ctx context.Context, scores []float64) ([]float64, error) {
	stack, _, err := buildStack(withModel(newReviewModel(scores)))
	if err != nil {
		return nil, err
	}
	judge := flow.Judge[string](stack, fixtureProfileName, reviewRubric)
	hunks := fixtureHunks()
	out := make([]float64, len(hunks))
	for i, h := range hunks {
		d, err := judge.Decide(ctx, h)
		if err != nil {
			return nil, err
		}
		out[i] = d.Value
	}
	return out, nil
}

// runJudgedSuite runs the same judged suite n times over the fixture and
// returns the recorded per-run scores.
func runJudgedSuite(ctx context.Context, n int) ([][]float64, error) {
	runs := make([][]float64, 0, n)
	for i := range n {
		scores, err := judgedSuite(ctx, suiteRunScores[i])
		if err != nil {
			return nil, err
		}
		runs = append(runs, scores)
	}
	return runs, nil
}

// passAtKRat is the standard unbiased pass@k estimator over n samples with
// c passes, 1 - C(n-c, k)/C(n, k), kept rational so the comparison stays
// exact.
func passAtKRat(n, c, k int) *big.Rat {
	miss := big.NewRat(1, 1)
	for i := 0; i < k; i++ {
		miss.Mul(miss, big.NewRat(int64(n-c-i), int64(n-i)))
	}
	return new(big.Rat).Sub(big.NewRat(1, 1), miss)
}

// passPowKRat is the unbiased pass^k estimator over n samples with c
// passes, C(c, k)/C(n, k): the share of k-sample draws where every sample
// passes.
func passPowKRat(n, c, k int) *big.Rat {
	all := big.NewRat(1, 1)
	for i := 0; i < k; i++ {
		all.Mul(all, big.NewRat(int64(c-i), int64(n-i)))
	}
	return all
}

func passAtK(n, c, k int) float64 {
	f, _ := passAtKRat(n, c, k).Float64()
	return f
}

func passPowK(n, c, k int) float64 {
	f, _ := passPowKRat(n, c, k).Float64()
	return f
}

// suitePassCount counts how many of the recorded runs passed one hunk at
// the fixture threshold.
func suitePassCount(runs [][]float64, hunk int) (n, c int) {
	n = len(runs)
	for _, r := range runs {
		if r[hunk] >= passThreshold {
			c++
		}
	}
	return n, c
}

// suiteMeanPass averages one estimator over every hunk of the recorded
// suite, still in exact rational arithmetic.
func suiteMeanPass(runs [][]float64, k int, est func(n, c, k int) *big.Rat) float64 {
	hunks := fixtureHunks()
	sum := new(big.Rat)
	for h := range hunks {
		n, c := suitePassCount(runs, h)
		sum.Add(sum, est(n, c, k))
	}
	sum.Quo(sum, big.NewRat(int64(len(hunks)), 1))
	f, _ := sum.Float64()
	return f
}

// shadowSide turns the judged review of one hunk into a shadow side: the
// flow reports the finding and the messages the scorer reads back.
func shadowSide(stack *gohan.Stack) evals.ShadowFlow {
	judge := flow.Judge[string](stack, fixtureProfileName, reviewRubric)
	return func(ctx context.Context, input string) (evals.ShadowOutcome, error) {
		d, err := judge.Decide(ctx, input)
		if err != nil {
			return evals.ShadowOutcome{}, err
		}
		f := finding(d.Value)
		return evals.ShadowOutcome{
			Output: f,
			History: stores.History{Messages: []types.Message{
				{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: input}}},
				{Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: "hunk review: " + f}}},
			}},
		}, nil
	}
}

// shadowChallenger runs the release comparison: champion and challenger
// flows review every fixture case and evals.Shadow pairs the rows.
func shadowChallenger(ctx context.Context) (evals.Report, error) {
	champion, _, err := buildStack(withModel(newReviewModel(championRunScores)))
	if err != nil {
		return evals.Report{}, err
	}
	challenger, _, err := buildStack(withModel(newReviewModel(challengerRunScores)))
	if err != nil {
		return evals.Report{}, err
	}
	var cases []evals.Case
	for _, h := range fixtureHunks() {
		cases = append(cases, evals.Case{Input: h, Tags: []string{"fixture"}})
	}
	return evals.Shadow(ctx, evals.ShadowRun{
		Champion:   evals.Side{Flow: shadowSide(champion), ReleaseID: championReleaseID},
		Challenger: evals.Side{Flow: shadowSide(challenger), ReleaseID: challengerReleaseID, Variant: "judge-rubric-v2"},
		Inputs:     cases,
		Source:     evals.SourceScripted,
		Scorer:     hunkScorer{},
	})
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "explain" {
		if _, err := os.Stdout.Stat(); err == nil && !isTerminal(os.Stdout) {
			if err := runExplain(os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "pr-review:", err)
				os.Exit(1)
			}
			return
		}
		var buf bytes.Buffer
		if err := runExplain(&buf); err != nil {
			fmt.Fprintln(os.Stderr, "pr-review:", err)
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
	review, err := Run(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "pr-review:", err)
		os.Exit(1)
	}
	fmt.Println(review.Summary)
	for _, f := range review.Findings {
		fmt.Printf("hunk %d: %s\n", f.Hunk, f.Finding)
	}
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

// runExplain prints the resolved configuration of the pr_review flow
// exactly as std.ExplainHandler serves it: no provider call runs and no run
// budget is spent. The output is JSON when stdout is not a terminal.
func runExplain(w io.Writer) error {
	stack, _, err := buildStack()
	if err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explain?flow=pr_review", nil)
	std.ExplainHandler(stack).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("explain: status %d: %s", rec.Code, rec.Body.String())
	}
	_, err = w.Write(rec.Body.Bytes())
	return err
}
