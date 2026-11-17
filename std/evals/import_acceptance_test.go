package evals

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// entityDetector is a types.Detector fake that finds the configured
// entity in every text block.
type entityDetector struct {
	entity string
}

func (d entityDetector) Detect(ctx context.Context, blocks []types.Block) ([]types.Span, error) {
	var spans []types.Span
	for i, b := range blocks {
		tb, ok := b.(types.Text)
		if !ok {
			continue
		}
		for off := 0; ; {
			at := strings.Index(tb.Text[off:], d.entity)
			if at < 0 {
				break
			}
			at += off
			spans = append(spans, types.Span{Block: i, Start: at, End: at + len(d.entity), Kind: types.EntityPhone})
			off = at + len(d.entity)
		}
	}
	return spans, nil
}

func textMessage(role types.Role, origin types.OriginKind, text string) types.Message {
	return types.Message{
		Role: role,
		Blocks: []types.Block{types.Text{
			BlockBase: types.BlockBase{Origin: types.Origin{Kind: origin}},
			Text:      text,
		}},
	}
}

func TestReleaseImport(t *testing.T) {
	t.Run("release.import-redacted", func(t *testing.T) {
		const phone = "+1 555 010 9999"
		const pseudonym = "subject-3f91"
		red := &pseudonymRedactor{entity: phone, pseudonym: pseudonym, secret: "\x00absent"}

		session := stores.History{
			Messages: []types.Message{
				textMessage(types.RoleUser, types.OriginUser,
					"My number is "+phone+", where is my order?"),
				{
					Role: types.RoleAssistant,
					Blocks: []types.Block{
						types.ToolUse{ID: "c1", Name: "lookup_order", Args: []byte(`{"email_subject":"x"}`)},
					},
				},
				{
					Role: types.RoleAssistant,
					Blocks: []types.Block{
						types.ToolUse{ID: "c2", Name: "refund", Args: []byte(`{"order":"7"}`)},
						types.Text{Text: "Refunded order 7; confirmation sent to " + phone + "."},
					},
				},
			},
		}

		cases, err := Import(context.Background(), session,
			WithImportRedactor(red, types.RedactionPolicy{Detectors: []types.Detector{entityDetector{entity: phone}}}))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if len(cases) != 1 {
			t.Fatalf("Import yielded %d cases; want one per recorded session", len(cases))
		}
		c := cases[0]

		if strings.Contains(c.Input, phone) {
			t.Errorf("case input holds the raw phone number; the imported case must carry the pseudonymised value")
		}
		if !strings.Contains(c.Input, pseudonym) {
			t.Errorf("case input %q lacks the pseudonym %q", c.Input, pseudonym)
		}
		if !strings.Contains(c.Expected, pseudonym) {
			t.Errorf("case expected output %q lacks the pseudonym %q", c.Expected, pseudonym)
		}
		if strings.Contains(c.Expected, phone) {
			t.Errorf("case expected output holds the raw phone number")
		}
		wantTools := []string{"lookup_order", "refund"}
		if !slices.Equal(c.Tags, wantTools) {
			t.Errorf("case tags = %v; want the original tool sequence in call order %v", c.Tags, wantTools)
		}

		if _, err := Import(context.Background(), session); err != ErrImportRedactorRequired {
			t.Errorf("Import without a redactor = %v; want ErrImportRedactorRequired", err)
		}
	})

	t.Run("release.import-from-feedback", func(t *testing.T) {
		const phone = "+1 555 010 9999"
		const pseudonym = "subject-3f91"
		const correction = "Escalate to the duty lead at " + phone + "."
		wantExpected := "Escalate to the duty lead at " + pseudonym + "."
		red := &pseudonymRedactor{entity: phone, pseudonym: pseudonym, secret: "\x00absent"}
		store := staticFeedback{entries: []stores.Feedback{{
			Name:       "thumbs",
			Target:     types.FeedbackTarget{SessionID: "s-1", RunID: "m3"},
			Value:      false,
			Correction: []types.Block{types.Text{Text: correction}},
		}}}

		session := stores.History{
			Messages: []types.Message{
				textMessage(types.RoleUser, types.OriginUser,
					"My callback number is "+phone+", what is the status of order 7?"),
				{
					Role: types.RoleAssistant,
					Blocks: []types.Block{
						types.ToolUse{ID: "c1", Name: "lookup_ticket", Args: []byte(`{"order":"7"}`)},
						types.ToolUse{ID: "c2", Name: "escalate", Args: []byte(`{"queue":"duty"}`)},
						types.Text{Text: "Checking your order now."},
					},
				},
			},
		}

		cases, err := Import(context.Background(), session,
			WithImportRedactor(red, types.RedactionPolicy{Detectors: []types.Detector{entityDetector{entity: phone}}}),
			FromFeedback(store, "s-1", "thumbs"))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if len(cases) != 1 {
			t.Fatalf("Import yielded %d cases; want one feedback-derived case", len(cases))
		}
		c := cases[0]

		if c.Expected != wantExpected {
			t.Errorf("case expected output = %q; want the redacted feedback correction %q", c.Expected, wantExpected)
		}
		if strings.Contains(c.Expected, phone) {
			t.Errorf("case expected output holds the raw phone number; corrections must be redacted before they become expected output")
		}
		if !strings.Contains(c.Input, "what is the status of order 7") {
			t.Errorf("case input %q lacks the recorded user turn text", c.Input)
		}
		if strings.Contains(c.Input, "duty lead") {
			t.Errorf("case input carries the feedback correction; input must come from the history user turn")
		}
		if !slices.Contains(c.Tags, "feedback:thumbs") {
			t.Errorf("case tags %v lack the feedback:thumbs provenance tag", c.Tags)
		}
		wantTools := []string{"lookup_ticket", "escalate"}
		seen := 0
		for _, tag := range c.Tags {
			if seen < len(wantTools) && tag == wantTools[seen] {
				seen++
			}
		}
		if seen != len(wantTools) {
			t.Errorf("case tags %v lack the history tool sequence %v in call order", c.Tags, wantTools)
		}

		_, err = Import(context.Background(), session,
			WithImportRedactor(&failingRedactor{}, types.RedactionPolicy{Detectors: []types.Detector{entityDetector{entity: phone}}}),
			FromFeedback(store, "s-1", "thumbs"))
		if err == nil {
			t.Fatalf("Import with a failing redactor = nil error; want an error")
		}
		if msg := err.Error(); strings.Contains(msg, phone) || strings.Contains(msg, correction) {
			t.Errorf("import error %q leaks the raw correction or the phone number", msg)
		}
	})

	t.Run("release.import-skips-operator-turns", func(t *testing.T) {
		const (
			modelText    = "Order 7 shipped this morning."
			operatorText = "I resent the parcel manually."
			handbackText = "Your replacement parcel is on its way."
		)
		modelOrigin := types.BlockBase{Origin: types.Origin{Kind: types.OriginModel}}
		operatorOrigin := types.BlockBase{Origin: types.Origin{Kind: types.OriginOperator}}
		session := stores.History{
			Messages: []types.Message{
				textMessage(types.RoleUser, types.OriginUser, "Where is my order?"),
				{
					Role: types.RoleAssistant,
					Blocks: []types.Block{
						types.ToolUse{BlockBase: modelOrigin, ID: "t1", Name: "lookup_order"},
						types.Text{BlockBase: modelOrigin, Text: modelText},
					},
				},
				{
					Role: types.RoleAssistant,
					Blocks: []types.Block{
						types.Text{BlockBase: operatorOrigin, Text: operatorText},
						types.ToolUse{BlockBase: operatorOrigin, ID: "t2", Name: "manual_refund"},
					},
				},
				{
					Role: types.RoleAssistant,
					Blocks: []types.Block{
						types.Text{BlockBase: modelOrigin, Text: handbackText},
					},
				},
			},
		}
		red := passthroughRedactor{}

		cases, err := Import(context.Background(), session, WithImportRedactor(red, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if len(cases) != 1 {
			t.Fatalf("Import yielded %d cases; want one case per recorded session", len(cases))
		}
		c := cases[0]

		if c.Expected != modelText {
			t.Errorf("case expected output = %q; want the model text before the operator handoff %q", c.Expected, modelText)
		}
		if strings.Contains(c.Expected, operatorText) {
			t.Errorf("case expected output carries operator text; the default import excludes operator turns")
		}
		if !slices.Equal(c.Tags, []string{"lookup_order"}) {
			t.Errorf("case tags = %v; want the model tool sequence up to the handoff boundary [lookup_order]", c.Tags)
		}

		cases, err = Import(context.Background(), session,
			WithImportRedactor(red, types.RedactionPolicy{}), IncludeOperator())
		if err != nil {
			t.Fatalf("Import with IncludeOperator: %v", err)
		}
		if len(cases) != 1 {
			t.Fatalf("Import with IncludeOperator yielded %d cases; want one case per recorded session", len(cases))
		}
		c = cases[0]

		if !slices.Contains(c.Tags, "operator") {
			t.Errorf("case tags %v lack the operator provenance tag", c.Tags)
		}
		if !slices.Contains(c.Tags, "manual_refund") {
			t.Errorf("case tags %v lack the operator turn's tool use", c.Tags)
		}
		if !strings.Contains(c.Expected, operatorText) && c.Expected != handbackText {
			t.Errorf("case expected output = %q; want the operator text included or the last assistant text %q", c.Expected, handbackText)
		}
	})
}

func TestEvalMetricLabels(t *testing.T) {
	const wantName = "gohan.eval.score"
	want := []string{"flow", "variant", "judge"}
	for _, m := range Metrics() {
		if m.Name != wantName {
			continue
		}
		if len(m.Labels) != len(want) {
			t.Fatalf("%s labels = %v; want exactly %v", wantName, m.Labels, want)
		}
		for _, l := range want {
			if !slices.Contains(m.Labels, l) {
				t.Errorf("%s labels %v lack %q", wantName, m.Labels, l)
			}
		}
		return
	}
	t.Fatalf("Metrics() carries no %s registration", wantName)
}

// staticFeedback is a stores.FeedbackStore fake returning a fixed entry set.
type staticFeedback struct {
	entries []stores.Feedback
}

func (s staticFeedback) PutFeedback(ctx context.Context, f stores.Feedback) (int64, error) {
	return 0, errors.New("staticFeedback records no writes")
}

func (s staticFeedback) Feedback(ctx context.Context, sessionID string) ([]stores.Feedback, error) {
	return s.entries, nil
}

// failingRedactor is a types.Redactor fake whose Redact always fails.
type failingRedactor struct{}

func (failingRedactor) Redact(ctx context.Context, blocks []types.Block, p types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	return nil, types.RedactionMap{}, errors.New("injected redaction failure")
}

func (failingRedactor) Rehydrate(ctx context.Context, blocks []types.Block, m types.RedactionMap) ([]types.Block, error) {
	return nil, errors.New("injected redaction failure")
}
