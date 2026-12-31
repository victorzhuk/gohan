package evals

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestJudgeScore(t *testing.T) {
	t.Run("release.judge-score-ignores-list-numbering", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			input string
			score float64
			ok    bool
		}{
			{"numbered lines then labelled score", "1. Coverage is complete\n2. Tone matches\nScore: 0.8", 0.8, true},
			{"parenthesised list markers", "1) a 2) b 0.6", 0.6, true},
			{"labelled beats later bare value", "Score: 0.4 overall 0.9", 0.4, true},
			{"bare zero", "0", 0, true},
			{"bare one", "1", 1, true},
			{"labelled dot decimal", "Score: 0.", 0, true},
			{"JSON object score", `{"score": 0.75}`, 0.75, true},
			{"JSON object score in prose", `Verdict {"score": 1, "note": "ok"}`, 1, true},
			{"JSON object ambiguous score keys", `{"score": 0.4, "rating": 0.9}`, 0, false},
			{"markdown bold label and value", "**Score: 0.9**", 0.9, true},
			{"markdown bold value after label", "Score: **0.7**", 0.7, true},
			{"markdown code score", "`Score: 0.6`", 0.6, true},
			{"markdown code value after label", "Score: `0.5`", 0.5, true},
			{"key value score", "score=0.85", 0.85, true},
			{"spaced key value score", "Score = 0.65", 0.65, true},
			{"terminal zero dot", "Nothing matched. 0.", 0, true},
			{"terminal one dot", "The answer is complete. 1.", 1, true},
			{"scale range zero to one", "Rate the answer on a scale from 0 to 1.", 0, false},
			{"scale range zero dotdot one", "Score on a 0..1 scale.", 0, false},
			{"scale range between zero and one", "Use a value between 0 and 1 for each item.", 0, false},
			{"list numbering only", "1. Accurate\n2. Clear", 0, false},
			{"parenthesised list numbering with trailing punctuation", "1), Accurate\n2), Clear", 0, false},
			{"JSON score out of range", `{"score": 1.5}`, 0, false},
			{"key value out of range", "score=2", 0, false},
			{"labelled out of range", "Score: 1.2", 0, false},
			{"bare decimal out of range", "2.5", 0, false},
			{"terminal sentence number not score", "Checked 3 items.", 0, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				score, ok := parseScore(tc.input)
				if ok != tc.ok {
					t.Fatalf("parseScore(%q) ok = %v; want %v", tc.input, ok, tc.ok)
				}
				if score != tc.score {
					t.Fatalf("parseScore(%q) = %v; want %v", tc.input, score, tc.score)
				}
			})
		}

		reply := "1. Accurate\n2. Clear\n{\"score\": 0.8}"
		rec := &sinkRecorder{}
		m := &fixedModel{version: "judge-v1", delta: reply}
		judge := NewJudge(types.EvalQuality, m, "judge-v1",
			Rubric{Version: "rub-v1", Instruction: "score"}, WithRepeat(1))
		eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(rec, "dest-eval"),
			WithRedactor(passRedactor{}, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("NewOnline: %v", err)
		}
		if err := eng.Evaluate(context.Background(), evalCompletion("js1")); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		if err := eng.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		records := rec.snapshot()
		if len(records) != 1 {
			t.Fatalf("%d eval records settled; want one", len(records))
		}
		if records[0].Eval == nil {
			t.Fatal("settled record carries no eval payload")
		}
		results := records[0].Eval.Results
		if len(results) != 1 {
			t.Fatalf("%d results settled; want one", len(results))
		}
		res := results[0]
		if res.Status != types.EvalScored {
			t.Fatalf("quality result status = %q with reason %q; want scored", res.Status, res.Reason)
		}
		if res.Score != 0.8 {
			t.Errorf("quality result score = %v; want the labelled 0.8, not the list marker 1", res.Score)
		}

		got, err := reviewScore(context.Background(), judge, Evidence{History: stores.History{
			Messages: []types.Message{evalMessage(types.RoleUser, types.OriginUser, "Rate this run.")},
		}})
		if err != nil {
			t.Fatalf("reviewScore: %v", err)
		}
		if got != 0.8 {
			t.Errorf("reviewScore = %v; want the labelled 0.8, not the list marker 1", got)
		}
	})

	t.Run("release.judge-score-zero-is-valid", func(t *testing.T) {
		rec := &sinkRecorder{}
		m := &fixedModel{version: "judge-v1", delta: "Score: 0"}
		judge := NewJudge(types.EvalQuality, m, "judge-v1",
			Rubric{Version: "rub-v1", Instruction: "score"}, WithRepeat(1))
		eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(rec, "dest-eval"),
			WithRedactor(passRedactor{}, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("NewOnline: %v", err)
		}
		if err := eng.Evaluate(context.Background(), evalCompletion("js2")); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		if err := eng.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		records := rec.snapshot()
		if len(records) != 1 {
			t.Fatalf("%d eval records settled; want one", len(records))
		}
		if records[0].Eval == nil {
			t.Fatal("settled record carries no eval payload")
		}
		res := records[0].Eval.Results[0]
		if res.Status != types.EvalScored {
			t.Fatalf("quality result status = %q with reason %q; want a scored zero", res.Status, res.Reason)
		}
		if res.Score != 0 {
			t.Errorf("quality result score = %v; want the labelled 0", res.Score)
		}
		if res.ErrorCategory != "" {
			t.Errorf("quality result error_category = %q; want none for a scored zero", res.ErrorCategory)
		}
	})

	t.Run("release.judge-score-missing-is-unscored", func(t *testing.T) {
		rec := &sinkRecorder{}
		m := &fixedModel{version: "judge-v1", delta: "The answer is mostly right."}
		judge := NewJudge(types.EvalQuality, m, "judge-v1",
			Rubric{Version: "rub-v1", Instruction: "score"}, WithRepeat(1))
		eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(rec, "dest-eval"),
			WithRedactor(passRedactor{}, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("NewOnline: %v", err)
		}
		if err := eng.Evaluate(context.Background(), evalCompletion("js3")); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		if err := eng.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		records := rec.snapshot()
		if len(records) != 1 {
			t.Fatalf("%d eval records settled; want one", len(records))
		}
		if records[0].Eval == nil {
			t.Fatal("settled record carries no eval payload")
		}
		res := records[0].Eval.Results[0]
		if res.Status != types.EvalUnscored {
			t.Fatalf("quality result status = %q; want unscored when the output states no score", res.Status)
		}
		if res.ErrorCategory != types.EvalErrJudgeFailed {
			t.Errorf("quality result error_category = %q; want judge_failed", res.ErrorCategory)
		}
		if res.Reason == "" {
			t.Error("quality result reason is empty; want the missing-score cause recorded")
		}
		if res.PassRequired(0) {
			t.Error("quality result passed PassRequired(0); an unscored result never passes a required gate")
		}

		_, err = reviewScore(context.Background(), judge, Evidence{History: stores.History{
			Messages: []types.Message{evalMessage(types.RoleUser, types.OriginUser, "Rate this run.")},
		}})
		if !errors.Is(err, ErrCalibrationCriteria) {
			t.Errorf("reviewScore err = %v; want errors.Is ErrCalibrationCriteria", err)
		}
		if !strings.Contains(err.Error(), types.EvalQuality) {
			t.Errorf("reviewScore err %q does not name the judge %s", err, types.EvalQuality)
		}
	})
}
