package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/evals"
	"github.com/victorzhuk/gohan/std/flow"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

func TestPRReviewOffline(t *testing.T) {
	ctx := types.WithPrincipal(context.Background(), fixturePrincipal())

	t.Run("mapreduce-hunks-judge", func(t *testing.T) {
		stack, _, err := buildStack()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		review, err := reviewDiff(ctx, stack, fixtureHunks())
		if err != nil {
			t.Fatalf("review: %v", err)
		}
		hunks := fixtureHunks()
		if len(review.Findings) != len(hunks) {
			t.Fatalf("mid-results %d, want one per hunk (%d)", len(review.Findings), len(hunks))
		}
		for i, f := range review.Findings {
			if f.Hunk != i+1 {
				t.Fatalf("finding %d names hunk %d, want input order", i, f.Hunk)
			}
			if f.Score != championRunScores[i] {
				t.Fatalf("hunk %d score %v, want %v", f.Hunk, f.Score, championRunScores[i])
			}
		}
		if review.Summary != reviewSummaryText {
			t.Fatalf("summary %q, want %q", review.Summary, reviewSummaryText)
		}
	})

	t.Run("read-only-pays-nothing", func(t *testing.T) {
		journal := stores.NewMemoryJournal()
		sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		audit := stores.NewMemoryAuditLog()
		stack, _, err := buildStack(
			withModel(&toolScript{
				profile:  fixtureProfile(),
				toolName: "read_diff",
				toolArgs: `{"path":"internal/review/diff.go"}`,
				reply:    "read-only review done",
			}),
			withStores(stores.Stores{SessionLog: sessions, Journal: journal, Audit: audit}),
			withToolChain(journalChain(journal)),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if _, err := sendNative(ctx, stack, roSession, "review the fixture diff"); err != nil {
			t.Fatalf("read-only run: %v", err)
		}
		fp := std.CanonicalFingerprint("read_diff", json.RawMessage(`{"path":"internal/review/diff.go"}`))
		entries, err := journal.ByFingerprint(context.Background(), roSession, fp)
		if err != nil {
			t.Fatalf("journal read: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("read-only call journaled %d entries, want none", len(entries))
		}
		unknown, err := journal.Unknown(context.Background(), roSession)
		if err != nil {
			t.Fatalf("journal unknown: %v", err)
		}
		if len(unknown) != 0 {
			t.Fatalf("read-only run left %d journal entries, want none", len(unknown))
		}
		for rec, err := range audit.Read(context.Background(), roSession) {
			if err != nil {
				t.Fatalf("audit read: %v", err)
			}
			if rec.Effect == types.SideEffect {
				t.Fatalf("read-only run audited a side-effect decision on %q", rec.Tool)
			}
		}

		seJournal := stores.NewMemoryJournal()
		seSessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		seAudit := stores.NewMemoryAuditLog()
		stack2, _, err := buildStack(
			withModel(&toolScript{
				profile:  fixtureProfile(),
				toolName: "apply_review_label",
				toolArgs: `{"label":"needs-review"}`,
				reply:    "side-effect review done",
			}),
			withTools(sideEffectTool()),
			withStores(stores.Stores{SessionLog: seSessions, Journal: seJournal, Audit: seAudit}),
			withToolChain(journalChain(seJournal)),
		)
		if err != nil {
			t.Fatalf("build side-effect run: %v", err)
		}
		if _, err := sendNative(ctx, stack2, seSession, "apply the review label"); err != nil {
			t.Fatalf("side-effect run: %v", err)
		}
		seFp := std.CanonicalFingerprint("apply_review_label", json.RawMessage(`{"label":"needs-review"}`))
		entries, err = seJournal.ByFingerprint(context.Background(), seSession, seFp)
		if err != nil {
			t.Fatalf("side-effect journal read: %v", err)
		}
		if len(entries) != 1 || entries[0].State != stores.Completed {
			t.Fatalf("side-effect call journaled %v, want one completed entry", entries)
		}
		found := false
		for rec, err := range seAudit.Read(context.Background(), seSession) {
			if err != nil {
				t.Fatalf("side-effect audit read: %v", err)
			}
			if rec.Effect == types.SideEffect {
				found = true
			}
		}
		if !found {
			t.Fatal("side-effect run audited no side-effect record")
		}
	})

	t.Run("strict-replay-pinned-version", func(t *testing.T) {
		t.Setenv("GOHAN_CASSETTES", string(gohantest.ModeStrict))
		pinned := fixtureProfile()
		replay, err := gohantest.Replay(t, pinned, filepath.Join("testdata", "pr-review-cassette.json"))
		if err != nil {
			t.Fatalf("replay pinned cassette: %v", err)
		}
		want, err := reviewDiff(ctx, mustBuild(t), fixtureHunks())
		if err != nil {
			t.Fatalf("scripted run: %v", err)
		}
		stack, _, err := buildStack(withModel(replay))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		got, err := reviewDiff(ctx, stack, fixtureHunks())
		if err != nil {
			t.Fatalf("replayed run: %v", err)
		}
		if got.Summary != want.Summary {
			t.Fatalf("replayed summary %q, want the scripted %q", got.Summary, want.Summary)
		}
		for i, f := range got.Findings {
			if f.Score != want.Findings[i].Score {
				t.Fatalf("replayed hunk %d score %v, want %v", f.Hunk, f.Score, want.Findings[i].Score)
			}
		}
		wantCalls := len(fixtureHunks()) + 1
		if timings := replay.Timings(); len(timings) != wantCalls {
			t.Fatalf("replayed %d calls, want %d", len(timings), wantCalls)
		}
		summarizer := flow.Extract[reviewSummary](stack, fixtureProfileName)
		if _, err := summarizer.Invoke(ctx, []types.Block{types.Text{Text: "unrecorded brief"}}); err == nil {
			t.Fatal("strict replay served an unrecorded request")
		} else if !strings.Contains(err.Error(), "strict replay") {
			t.Fatalf("refusal %v, want the strict replay error", err)
		}
		if _, err := gohantest.Replay(t, pinned, filepath.Join("testdata", "pr-review-stale.json")); err == nil {
			t.Fatal("stale cassette accepted under strict replay")
		} else if !strings.Contains(err.Error(), pinnedVersion) || !strings.Contains(err.Error(), staleVersion) {
			t.Fatalf("refusal %v, want both cassette versions named", err)
		}
	})

	t.Run("tolerance-band-evals", func(t *testing.T) {
		gate := evals.DefaultGate(baselineScore)
		for _, tc := range []struct {
			candidate float64
			want      evals.GateResult
		}{
			{0.84, evals.GateFail},
			{0.87, evals.GateNeedsReview},
			{0.89, evals.GatePass},
		} {
			if got := gate.Decide(tc.candidate); got != tc.want {
				t.Fatalf("candidate %v band %q, want %q", tc.candidate, got, tc.want)
			}
		}
	})

	t.Run("pass-at-k", func(t *testing.T) {
		runs, err := runJudgedSuite(ctx, len(suiteRunScores))
		if err != nil {
			t.Fatalf("judged suite: %v", err)
		}
		const n, k = 4, 2
		wantAtK := []float64{1, 5.0 / 6.0, 1}
		wantPowK := []float64{1, 1.0 / 6.0, 1}
		for h := range fixtureHunks() {
			gotN, c := suitePassCount(runs, h)
			if gotN != n {
				t.Fatalf("hunk %d recorded %d runs, want %d", h+1, gotN, n)
			}
			if got := passAtK(gotN, c, k); got != wantAtK[h] {
				t.Fatalf("hunk %d pass@%d %v, want %v", h+1, k, got, wantAtK[h])
			}
			if got := passPowK(gotN, c, k); got != wantPowK[h] {
				t.Fatalf("hunk %d pass^%d %v, want %v", h+1, k, got, wantPowK[h])
			}
		}
		if got := suiteMeanPass(runs, k, passAtKRat); got != 17.0/18.0 {
			t.Fatalf("suite pass@%d %v, want %v", k, got, 17.0/18.0)
		}
		if got := suiteMeanPass(runs, k, passPowKRat); got != 13.0/18.0 {
			t.Fatalf("suite pass^%d %v, want %v", k, got, 13.0/18.0)
		}
	})

	t.Run("version-drift-detection", func(t *testing.T) {
		stack, st, err := buildStack(withModel(newDriftModel(true)))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		tel := newDriftTelemetry()
		_, sendErr := sendNative(types.WithTelemetry(ctx, tel), stack, driftStrictSession, "review the fixture diff")
		if sendErr == nil {
			t.Fatal("strict profile accepted a drifted served version")
		}
		me, ok := errors.AsType[*types.ModelError](sendErr)
		if !ok || me.Class != types.ClassVersionDrift {
			t.Fatalf("drift error %v, want a ModelError with class ClassVersionDrift", sendErr)
		}
		if !strings.Contains(me.Error(), driftedServedVersion) || !strings.Contains(me.Error(), pinnedVersion) {
			t.Fatalf("drift error %q, want served %q and pinned %q named", me.Error(), driftedServedVersion, pinnedVersion)
		}
		hist, err := st.SessionLog.Load(ctx, driftStrictSession)
		if err != nil {
			t.Fatalf("history: %v", err)
		}
		for _, m := range hist.Messages {
			if m.Role == types.RoleAssistant {
				t.Fatal("drifted output committed to the session log")
			}
		}
		assertDriftCounted(t, tel)

		stack2, st2, err := buildStack(withModel(newDriftModel(false)))
		if err != nil {
			t.Fatalf("build non-strict run: %v", err)
		}
		tel2 := newDriftTelemetry()
		if _, err := sendNative(types.WithTelemetry(ctx, tel2), stack2, driftLooseSession, "review the fixture diff"); err != nil {
			t.Fatalf("non-strict run: %v", err)
		}
		assertDriftCounted(t, tel2)
		hist2, err := st2.SessionLog.Load(ctx, driftLooseSession)
		if err != nil {
			t.Fatalf("non-strict history: %v", err)
		}
		committed := false
		for _, m := range hist2.Messages {
			if m.Role == types.RoleAssistant {
				committed = true
			}
		}
		if !committed {
			t.Fatal("non-strict drift run committed no output")
		}
	})

	t.Run("shadow-challenger", func(t *testing.T) {
		report, err := shadowChallenger(ctx)
		if err != nil {
			t.Fatalf("shadow: %v", err)
		}
		hunks := fixtureHunks()
		if len(report.Rows) != len(hunks) {
			t.Fatalf("shadow rows %d, want one per input (%d)", len(report.Rows), len(hunks))
		}
		if report.Source != evals.SourceScripted {
			t.Fatalf("shadow source %q, want %q", report.Source, evals.SourceScripted)
		}
		if report.ChampionReleaseID != championReleaseID || report.ChallengerReleaseID != challengerReleaseID {
			t.Fatalf("shadow releases %q/%q, want %q/%q",
				report.ChampionReleaseID, report.ChallengerReleaseID, championReleaseID, challengerReleaseID)
		}
		if len(report.JudgeFingerprints) != 1 {
			t.Fatalf("judge fingerprints %d, want the scorer's", len(report.JudgeFingerprints))
		}
		wantDelta := []float64{0, -0.05, 0}
		for i, row := range report.Rows {
			if row.ScoreStatus != types.EvalScored {
				t.Fatalf("row %d status %q, want scored", i, row.ScoreStatus)
			}
			if math.Abs(row.ScoreDelta-wantDelta[i]) > 1e-9 {
				t.Fatalf("row %d delta %v, want %v", i, row.ScoreDelta, wantDelta[i])
			}
			if row.ChampionReleaseID != championReleaseID || row.ChallengerReleaseID != challengerReleaseID {
				t.Fatalf("row %d releases %q/%q, want %q/%q",
					i, row.ChampionReleaseID, row.ChallengerReleaseID, championReleaseID, challengerReleaseID)
			}
			if len(row.ToolSequenceDiff) != 0 {
				t.Fatalf("row %d tool diff %v, want none", i, row.ToolSequenceDiff)
			}
		}
	})
}

func mustBuild(t *testing.T) *gohan.Stack {
	t.Helper()
	stack, _, err := buildStack()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return stack
}

func assertDriftCounted(t *testing.T, tel *driftTelemetry) {
	t.Helper()
	if n := tel.total("gohan.model.version_drift"); n != 1 {
		t.Fatalf("gohan.model.version_drift counted %d, want 1", n)
	}
	if v, ok := tel.attr("gohan.model.version_drift", types.KeyModelVersion); !ok || v != driftedServedVersion {
		t.Fatalf("drift attribute %q present=%v, want served version %q", v, ok, driftedServedVersion)
	}
}
