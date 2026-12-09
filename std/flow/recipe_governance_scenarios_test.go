package flow

import (
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRecipeGovernance(t *testing.T) {
	t.Run("flow.recipe-policy-selection", func(t *testing.T) {
		cheap := newConstrainedTextModel("cheap", `{"total": 12}`)
		dear := newConstrainedTextModel("dear", `{"total": 12}`)
		s := governanceStack(t, cheap.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{cheap, dear},
			otherFlow("other", "dear"))
		in := []types.Block{types.Text{Text: "invoice for June"}}

		if _, err := Extract[invoice](s, "cheap", WithFlow("missing")).Invoke(gohanctx(), in); err == nil ||
			!strings.Contains(err.Error(), "missing") ||
			!strings.Contains(err.Error(), "not configured") {
			t.Fatalf("err = %v, want the unknown flow named and not configured", err)
		}
		if _, err := Extract[invoice](s, "cheap", WithFlow("other")).Invoke(gohanctx(), in); err == nil ||
			!strings.Contains(err.Error(), "other") ||
			!strings.Contains(err.Error(), "dear") {
			t.Fatalf("err = %v, want the misbound flow to name other and dear", err)
		}
		if cheap.calls != 0 || dear.calls != 0 {
			t.Fatalf("provider calls cheap=%d dear=%d, want none before a valid selection", cheap.calls, dear.calls)
		}
		if _, err := s.RecipeModelFor("cheap", "other"); err == nil || !strings.Contains(err.Error(), "other") {
			t.Fatalf("direct err = %v, want the misbound flow named", err)
		}
		rc, err := s.RecipeModelFor("cheap", governanceFlow)
		if err != nil {
			t.Fatalf("RecipeModelFor: %v", err)
		}
		if rc.Provider != "cheap" {
			t.Fatalf("provider = %q, want cheap", rc.Provider)
		}
	})

	t.Run("flow.recipe-profile-only", func(t *testing.T) {
		cheap := &keyedModel{scriptedModel: newConstrainedTextModel("cheap", `{"total": 12}`), key: "key"}
		policy := &entryProbe{}
		stackProbe := &entryProbe{}
		admission := &admissionProbe{}
		s := governanceStack(t, cheap.profile, governanceBounds(1e9, 0, 0.8), policy.middleware, []types.Model{cheap},
			gohan.WithModelMiddleware(stackProbe.middleware),
			gohan.WithAttemptAdmission(admission.admit),
		)
		got, err := Extract[invoice](s, "cheap").Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 12 {
			t.Fatalf("total = %d, want 12", got.Total)
		}
		if len(cheap.requests) != 1 {
			t.Fatalf("requests = %d, want 1", len(cheap.requests))
		}
		req := cheap.requests[0]
		if len(req.System) != 0 {
			t.Fatalf("system blocks = %d, want none on a profile-only call", len(req.System))
		}
		if req.Options.MaxTokens != 0 {
			t.Fatalf("max tokens = %d, want the profile-only default 0", req.Options.MaxTokens)
		}
		if c := policy.count(); c != 0 {
			t.Fatalf("policy step entries = %d, want none outside a flow policy", c)
		}
		if c := stackProbe.count(); c != 1 {
			t.Fatalf("stack middleware entries = %d, want 1", c)
		}
		want := []admissionRecord{{profile: "cheap", key: "key"}}
		if got := admission.snapshot(); len(got) != 1 || got[0] != want[0] {
			t.Fatalf("admissions = %+v, want %+v", got, want)
		}
		rc, err := s.RecipeModel("cheap")
		if err != nil {
			t.Fatalf("RecipeModel: %v", err)
		}
		ctx := gohanctx()
		if rc.Invocation(ctx) != ctx {
			t.Fatal("profile-only Invocation must return the context unchanged")
		}
	})

	t.Run("flow.recipe-policy-path", func(t *testing.T) {
		old := deprecatedModel("old", "new", "key-old")
		newM := &keyedModel{scriptedModel: newArgsModel("new", `{"total": 12}`), key: "key-new"}
		newM.profile.Caps.Tools = true
		policy := &entryProbe{}
		stackProbe := &entryProbe{}
		admission := &admissionProbe{}
		s := governanceStack(t, old.profile, governanceBounds(1e9, 0, 0.8), policy.middleware, []types.Model{old, newM},
			gohan.WithModelMiddleware(stackProbe.middleware),
			gohan.WithAttemptAdmission(admission.admit),
		)
		got, err := Extract[invoice](s, "old", WithFlow(governanceFlow)).Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 12 {
			t.Fatalf("total = %d, want 12 from the successor", got.Total)
		}
		if c := stackProbe.count(); c != 1 {
			t.Fatalf("stack middleware entries = %d, want 1", c)
		}
		if c := policy.count(); c != 1 {
			t.Fatalf("policy step entries = %d, want 1 inside the flow chain", c)
		}
		want := []admissionRecord{{profile: "old", key: "key-old"}, {profile: "new", key: "key-new"}}
		if got := admission.snapshot(); len(got) != len(want) {
			t.Fatalf("admissions = %+v, want %+v", got, want)
		}
		for i, r := range admission.snapshot() {
			if i < len(want) && r != want[i] {
				t.Fatalf("admission %d = %+v, want %+v", i, r, want[i])
			}
		}
		for name, reqs := range map[string][]types.ModelRequest{"old": old.requests, "new": newM.requests} {
			if len(reqs) != 1 {
				t.Fatalf("%s requests = %d, want 1", name, len(reqs))
			}
			if sys := systemText(reqs[0]); sys != governanceInstruction {
				t.Fatalf("%s system = %q, want the flow instruction", name, sys)
			}
			if reqs[0].Options.MaxTokens != governanceMaxTokens {
				t.Fatalf("%s max tokens = %d, want the flow ceiling %d", name, reqs[0].Options.MaxTokens, governanceMaxTokens)
			}
		}
	})

	t.Run("flow.recipe-request-settings", func(t *testing.T) {
		t.Run("constrained", func(t *testing.T) {
			m := newConstrainedTextModel("cheap", `{"total": 0}`, `{"total": 12}`, `{"label": "hot"}`)
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m})
			in := []types.Block{types.Text{Text: "invoice for June"}}
			got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(gohanctx(), in)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("total = %d, want the repaired 12", got.Total)
			}
			label, err := Classify[string](s, "cheap", []string{"hot", "cold"}, WithFlow(governanceFlow)).Invoke(gohanctx(), in)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if label != "hot" {
				t.Fatalf("label = %q, want hot", label)
			}
			if len(m.requests) != 3 {
				t.Fatalf("requests = %d, want extract's two and classify's one", len(m.requests))
			}
			for i, req := range m.requests {
				if sys := systemText(req); sys != governanceInstruction {
					t.Fatalf("request %d system = %q, want the flow instruction", i, sys)
				}
				if req.Options.MaxTokens != governanceMaxTokens {
					t.Fatalf("request %d max tokens = %d, want the flow ceiling %d", i, req.Options.MaxTokens, governanceMaxTokens)
				}
				if len(req.Options.ResponseSchema) == 0 {
					t.Fatalf("request %d carried no response schema", i)
				}
				if len(req.Tools) != 0 {
					t.Fatalf("request %d tools = %v, want none offered", i, req.Tools)
				}
				if req.Options.ToolChoice != "" {
					t.Fatalf("request %d tool choice = %q, want empty", i, req.Options.ToolChoice)
				}
			}
		})

		t.Run("unconstrained", func(t *testing.T) {
			m := newArgsModel("cheap", `{"total": 0}`, `{"total": 12}`)
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m})
			got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("total = %d, want the repaired 12", got.Total)
			}
			if len(m.requests) != 2 {
				t.Fatalf("requests = %d, want the attempt and its repair", len(m.requests))
			}
			for i, req := range m.requests {
				if sys := systemText(req); sys != governanceInstruction {
					t.Fatalf("request %d system = %q, want the flow instruction", i, sys)
				}
				if req.Options.MaxTokens != governanceMaxTokens {
					t.Fatalf("request %d max tokens = %d, want the flow ceiling %d", i, req.Options.MaxTokens, governanceMaxTokens)
				}
				if len(req.Tools) != 1 || req.Tools[0].Name != "gohan_respond" {
					t.Fatalf("request %d tools = %v, want gohan_respond", i, req.Tools)
				}
				if req.Options.ToolChoice != types.ToolChoiceAny {
					t.Fatalf("request %d tool choice = %q, want any", i, req.Options.ToolChoice)
				}
				if len(req.Options.ResponseSchema) != 0 {
					t.Fatalf("request %d carried a response schema, want none on the fallback path", i)
				}
			}
		})
	})

	t.Run("flow.recipe-redirect-sequence", func(t *testing.T) {
		t.Run("double", func(t *testing.T) {
			old := deprecatedModel("old", "new", "key-old")
			newM := &keyedModel{scriptedModel: newArgsModel("new", `{"total": 0}`, `{"total": 12}`), key: "key-new"}
			newM.profile.Caps.Tools = true
			admission := &admissionProbe{}
			rec := &spanRecorder{}
			s := governanceStack(t, old.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{old, newM},
				gohan.WithAttemptAdmission(admission.admit),
				gohan.WithTelemetry(rec),
			)
			got, err := Extract[invoice](s, "old", WithFlow(governanceFlow)).Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
			if err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("total = %d, want the repaired 12", got.Total)
			}
			if old.calls != 2 || newM.calls != 2 {
				t.Fatalf("calls old=%d new=%d, want two attempts each", old.calls, newM.calls)
			}
			if got := rec.countsNamed("gohan.model.deprecated_calls"); len(got) != 2 {
				t.Fatalf("deprecated_calls emissions = %d, want 2", len(got))
			}
			if got := rec.countsNamed("gohan.model.deprecated_routed"); len(got) != 2 {
				t.Fatalf("deprecated_routed emissions = %d, want 2", len(got))
			}
			want := []admissionRecord{
				{profile: "old", key: "key-old"}, {profile: "new", key: "key-new"},
				{profile: "old", key: "key-old"}, {profile: "new", key: "key-new"},
			}
			gotAdm := admission.snapshot()
			if len(gotAdm) != len(want) {
				t.Fatalf("admissions = %+v, want %+v", gotAdm, want)
			}
			for i := range want {
				if gotAdm[i] != want[i] {
					t.Fatalf("admission %d = %+v, want %+v", i, gotAdm[i], want[i])
				}
			}
		})

		t.Run("successor-deprecated", func(t *testing.T) {
			old := deprecatedModel("old", "new", "key-old")
			newM := deprecatedModel("new", "", "key-new")
			newM.profile.Caps.Tools = true
			s := governanceStack(t, old.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{old, newM},
				gohan.WithTelemetry(&spanRecorder{}),
			)
			_, err := Extract[invoice](s, "old", WithFlow(governanceFlow)).Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
			wantModelError(t, err, types.ClassDeprecated, "new")
			if old.calls != 1 || newM.calls != 1 {
				t.Fatalf("calls old=%d new=%d, want one attempt each and no retry", old.calls, newM.calls)
			}
		})
	})

	t.Run("flow.recipe-successor-compat", func(t *testing.T) {
		t.Run("response-format", func(t *testing.T) {
			old := deprecatedModel("old", "new", "key-old")
			old.profile.Caps.Constrained = true
			newM := newTextModel("new", `{"total": 12}`)
			rec := &spanRecorder{}
			s := governanceStack(t, old.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{old, newM},
				gohan.WithTelemetry(rec),
			)
			_, err := Extract[invoice](s, "old", WithFlow(governanceFlow)).Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
			wantModelError(t, err, types.ClassPermanent, "new")
			if !strings.Contains(err.Error(), `lacks option "response_format"`) {
				t.Fatalf("err = %v, want the missing response_format option named", err)
			}
			if newM.calls != 0 {
				t.Fatalf("successor calls = %d, want the refusal before provider entry", newM.calls)
			}
			if got := rec.countsNamed("gohan.model.deprecated_routed"); len(got) != 0 {
				t.Fatalf("deprecated_routed emissions = %d, want none", len(got))
			}
		})

		t.Run("tool-choice", func(t *testing.T) {
			old := deprecatedModel("old", "new", "key-old")
			newM := newArgsModel("new", `{"total": 12}`)
			rec := &spanRecorder{}
			s := governanceStack(t, old.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{old, newM},
				gohan.WithTelemetry(rec),
			)
			_, err := Extract[invoice](s, "old", WithFlow(governanceFlow)).Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice for June"}})
			wantModelError(t, err, types.ClassPermanent, "new")
			if !strings.Contains(err.Error(), `lacks option "tool_choice"`) {
				t.Fatalf("err = %v, want the missing tool_choice option named", err)
			}
			if newM.calls != 0 {
				t.Fatalf("successor calls = %d, want the refusal before provider entry", newM.calls)
			}
			if got := rec.countsNamed("gohan.model.deprecated_routed"); len(got) != 0 {
				t.Fatalf("deprecated_routed emissions = %d, want none", len(got))
			}
		})
	})

	t.Run("flow.recipe-scope", func(t *testing.T) {
		in := []types.Block{
			types.Text{Text: "invoice for June"},
			types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser, Name: "zhuk"}}, Text: "attach"},
		}
		wantOrigins := []types.Origin{{Kind: types.OriginSystem, Name: ""}, {Kind: types.OriginUser, Name: "zhuk"}}

		t.Run("governed", func(t *testing.T) {
			m := newConstrainedTextModel("cheap", `{"total": 12}`, `{"label": "hot"}`, `{"total": 12}`)
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m})
			got, err := Extract[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(gohanctx(), in)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("extract total = %d, want 12", got.Total)
			}
			label, err := Classify[string](s, "cheap", []string{"hot", "cold"}, WithFlow(governanceFlow)).Invoke(gohanctx(), in)
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if label != "hot" {
				t.Fatalf("label = %q, want hot", label)
			}
			q, err := Quarantine[invoice](s, "cheap", WithFlow(governanceFlow)).Invoke(gohanctx(), in)
			if err != nil {
				t.Fatalf("Quarantine: %v", err)
			}
			if q.Value.Total != 12 {
				t.Fatalf("quarantine total = %d, want 12", q.Value.Total)
			}
			if len(q.Origins) != len(wantOrigins) {
				t.Fatalf("origins = %+v, want %+v", q.Origins, wantOrigins)
			}
			for i, o := range wantOrigins {
				if q.Origins[i] != o {
					t.Fatalf("origin %d = %+v, want %+v", i, q.Origins[i], o)
				}
			}
			if len(m.requests) != 3 {
				t.Fatalf("requests = %d, want one per recipe", len(m.requests))
			}
			for i, req := range m.requests {
				if sys := systemText(req); sys != governanceInstruction {
					t.Fatalf("request %d system = %q, want the flow instruction", i, sys)
				}
				if req.Options.MaxTokens != governanceMaxTokens {
					t.Fatalf("request %d max tokens = %d, want the flow ceiling %d", i, req.Options.MaxTokens, governanceMaxTokens)
				}
			}
			if len(m.requests[2].Tools) != 0 {
				t.Fatalf("quarantine tools = %v, want none offered", m.requests[2].Tools)
			}
		})

		t.Run("profile-only", func(t *testing.T) {
			m := newConstrainedTextModel("cheap", `{"total": 12}`, `{"label": "hot"}`, `{"total": 12}`)
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m})
			got, err := Extract[invoice](s, "cheap").Invoke(gohanctx(), in)
			if err != nil {
				t.Fatalf("Extract: %v", err)
			}
			if got.Total != 12 {
				t.Fatalf("extract total = %d, want 12", got.Total)
			}
			if _, err := Classify[string](s, "cheap", []string{"hot", "cold"}).Invoke(gohanctx(), in); err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if _, err := Quarantine[invoice](s, "cheap").Invoke(gohanctx(), in); err != nil {
				t.Fatalf("Quarantine: %v", err)
			}
			if len(m.requests) != 3 {
				t.Fatalf("requests = %d, want one per recipe", len(m.requests))
			}
			for i, req := range m.requests {
				if len(req.System) != 0 {
					t.Fatalf("request %d system blocks = %d, want none", i, len(req.System))
				}
				if req.Options.MaxTokens != 0 {
					t.Fatalf("request %d max tokens = %d, want the profile-only default 0", i, req.Options.MaxTokens)
				}
			}
		})

		t.Run("judge-title", func(t *testing.T) {
			m := newConstrainedTextModel("cheap", `{"score": 0.5}`, `"a good title"`)
			s := governanceStack(t, m.profile, governanceBounds(1e9, 0, 0.8), nil, []types.Model{m})
			dec, err := Judge[string](s, "cheap", "").Decide(gohanctx(), "hello")
			if err != nil {
				t.Fatalf("Judge: %v", err)
			}
			if dec.Value != 0.5 {
				t.Fatalf("score = %v, want 0.5", dec.Value)
			}
			title, err := Title(s, "cheap").Invoke(gohanctx(), []types.Block{types.Text{Text: "hello"}})
			if err != nil {
				t.Fatalf("Title: %v", err)
			}
			if title != "a good title" {
				t.Fatalf("title = %q, want the decoded answer", title)
			}
			if len(m.requests) != 2 {
				t.Fatalf("requests = %d, want judge's and title's", len(m.requests))
			}
			judgeReq, titleReq := m.requests[0], m.requests[1]
			if len(judgeReq.System) != 0 {
				t.Fatalf("judge system blocks = %d, want none", len(judgeReq.System))
			}
			if strings.Contains(requestText(judgeReq), governanceInstruction) {
				t.Fatalf("judge request carries the flow instruction: %q", requestText(judgeReq))
			}
			if len(titleReq.System) != 0 {
				t.Fatalf("title system blocks = %d, want none", len(titleReq.System))
			}
			if strings.Contains(requestText(titleReq), governanceInstruction) {
				t.Fatalf("title request carries the flow instruction: %q", requestText(titleReq))
			}
			if judgeReq.Options.MaxTokens != 0 || titleReq.Options.MaxTokens != 0 {
				t.Fatalf("max tokens judge=%d title=%d, want the profile-only default 0",
					judgeReq.Options.MaxTokens, titleReq.Options.MaxTokens)
			}
		})
	})
}
