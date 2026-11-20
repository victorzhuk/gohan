package skills

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/types"
)

type fakeSkillSource struct{ skill Skill }

func (s fakeSkillSource) List(context.Context) ([]SkillMeta, error) {
	return []SkillMeta{s.skill.SkillMeta}, nil
}

func (s fakeSkillSource) Load(context.Context, string) (Skill, error) {
	return s.skill, nil
}

func (fakeSkillSource) Resource(context.Context, string, string) (io.ReadCloser, error) {
	return nil, errors.New("not used")
}

type fixedVerdictGuard struct {
	d types.Decision[guards.GuardVerdict]
}

func (g fixedVerdictGuard) Decide(context.Context, guards.GuardInput) (types.Decision[guards.GuardVerdict], error) {
	return g.d, nil
}

func withInjectionGuard(d types.Decision[guards.GuardVerdict]) func() {
	old := newInjectionGuard
	newInjectionGuard = fixedVerdictGuard{d}
	return func() { newInjectionGuard = old }
}

func demoSource() fakeSkillSource {
	meta := SkillMeta{Name: "demo", Description: "load the demo skill body"}
	return fakeSkillSource{skill: Skill{SkillMeta: meta, Body: "demo skill body"}}
}

func TestLoadSkillVerdictConfidence(t *testing.T) {
	t.Run("undecided verdict blocks the body", func(t *testing.T) {
		cases := map[string]types.Decision[guards.GuardVerdict]{
			"zero decision":           {},
			"pass without confidence": {Value: guards.GuardVerdict{Action: guards.Pass}},
		}
		for name, d := range cases {
			t.Run(name, func(t *testing.T) {
				restore := withInjectionGuard(d)
				defer restore()
				_, ts := New(demoSource())
				tool, ok := ts.Tool("load_skill")
				if !ok {
					t.Fatal("load_skill not registered")
				}
				_, err := tool.Call(context.Background(), json.RawMessage(`{"name":"demo"}`))
				var gbe *types.GuardBlockedError
				if !errors.As(err, &gbe) {
					t.Fatalf("err = %v, want *types.GuardBlockedError", err)
				}
				if gbe.Stage != types.StageToolResult {
					t.Fatalf("stage = %v, want StageToolResult", gbe.Stage)
				}
				if gbe.Reason != "undecided guard verdict" {
					t.Fatalf("reason = %q, want undecided guard verdict", gbe.Reason)
				}
			})
		}
	})

	t.Run("decided pass releases the body", func(t *testing.T) {
		restore := withInjectionGuard(types.Decision[guards.GuardVerdict]{
			Value:      guards.GuardVerdict{Action: guards.Pass},
			Confidence: 1,
		})
		defer restore()
		_, ts := New(demoSource())
		tool, ok := ts.Tool("load_skill")
		if !ok {
			t.Fatal("load_skill not registered")
		}
		res, err := tool.Call(context.Background(), json.RawMessage(`{"name":"demo"}`))
		if err != nil {
			t.Fatalf("loadSkill: %v", err)
		}
		if res.Outcome != types.Succeeded || len(res.Content) != 1 {
			t.Fatalf("result = %#v, want one content block", res)
		}
		if body := res.Content[0].(types.Text); body.Text != "demo skill body" {
			t.Fatalf("body = %q, want the skill body", body.Text)
		}
	})
}
