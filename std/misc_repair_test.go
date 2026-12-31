package std_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	std "github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

type repairProblemBody struct {
	Type   string `json:"type"`
	Code   string `json:"code"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

func TestExplainHandlerRepair(t *testing.T) {
	t.Run("method not allowed sets allow and code", func(t *testing.T) {
		stack, _ := explainHandlerStack(t)
		rec := httptest.NewRecorder()
		std.ExplainHandler(stack).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/explain?flow=interactive", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("Allow = %q, want GET, HEAD", allow)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
			t.Fatalf("Content-Type = %q, want application/problem+json", ct)
		}
		var body repairProblemBody
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Code != "method_not_allowed" || body.Status != http.StatusMethodNotAllowed {
			t.Fatalf("problem = %+v, want method_not_allowed at 405", body)
		}
	})

	t.Run("head writes headers only", func(t *testing.T) {
		stack, _ := explainHandlerStack(t)
		rec := httptest.NewRecorder()
		std.ExplainHandler(stack).ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/explain?flow=interactive", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", ct)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD body = %q, want empty", rec.Body.String())
		}

		rec = httptest.NewRecorder()
		std.ExplainHandler(stack).ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/explain", nil))
		if rec.Code != types.ProblemOf(types.ErrInputInvalid).Status {
			t.Fatalf("HEAD problem status = %d, want %d", rec.Code, types.ProblemOf(types.ErrInputInvalid).Status)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD problem body = %q, want empty", rec.Body.String())
		}
	})

	t.Run("nil stack returns sanitized internal problem", func(t *testing.T) {
		logs := captureSlog(t)
		rec := httptest.NewRecorder()
		std.ExplainHandler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/explain?flow=interactive", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		var body repairProblemBody
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		want := types.ProblemOf(nil)
		if body.Code != string(want.Code) || body.Detail != want.Detail {
			t.Fatalf("problem = %+v, want sanitized %+v", body, want)
		}
		if logs.Len() == 0 {
			t.Fatal("nil stack cause was not logged")
		}
	})

	t.Run("marshal failure returns sanitized internal problem", func(t *testing.T) {
		logs := captureSlog(t)
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "interactive", Caps: types.Caps{Tools: true}})
		preset := std.Interactive()
		opts := append(preset.Options(),
			gohan.WithModels(model),
			gohan.WithLimits("interactive", types.InteractiveLimits),
			gohan.WithEgressClient(func(types.EgressPolicy) *http.Client { return &http.Client{} }),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request:   gohan.FlowRequest{Name: "interactive"},
				Profile:   "interactive",
				ToolChain: preset.ToolChain,
				Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
					return types.ModelRequest{System: in.System, Messages: in.Input}, nil
				},
				Preview: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
					return types.ModelRequest{
						System:  in.System,
						Options: types.ModelOptions{Extra: map[string]any{"bad": make(chan int)}},
					}, nil
				},
			}),
		)
		stack, err := testBuild(opts...)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		rec := httptest.NewRecorder()
		std.ExplainHandler(stack).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/explain?flow=interactive", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: body=%s", rec.Code, rec.Body.String())
		}
		var body repairProblemBody
		if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		want := types.ProblemOf(nil)
		if body.Code != string(want.Code) || body.Detail != want.Detail {
			t.Fatalf("problem = %+v, want sanitized %+v", body, want)
		}
		if strings.Contains(body.Detail, "unsupported") || strings.Contains(body.Detail, "chan") {
			t.Fatalf("detail leaked the marshal error: %q", body.Detail)
		}
		if logs.Len() == 0 || !strings.Contains(logs.String(), "err=") {
			t.Fatalf("marshal cause was not logged: %q", logs.String())
		}
	})
}

func TestPresetRepair(t *testing.T) {
	named := types.RunLimits{
		MaxTurns:            1 << 20,
		MaxToolCalls:        1 << 20,
		MaxCost:             1e9,
		MaxWallClock:        time.Hour,
		SoftRatio:           0.8,
		MaxTotalTokens:      1000,
		MaxDepth:            16,
		MaxParallelChildren: 64,
		MaxParallelTools:    16,
	}
	boundary := gohan.FlowFunc[repairBoundaryIn, repairBoundaryOut]("repair_boundary", func(context.Context, repairBoundaryIn) (repairBoundaryOut, error) {
		return repairBoundaryOut{}, nil
	}, gohan.AllowAnonymousFlow())

	checkBoundary := func(t *testing.T, p std.Preset, wantBlocked bool) {
		t.Helper()
		opts := append([]gohan.Option{
			gohan.WithStores(stores.Stores{
				SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			}),
			gohan.WithLimits("chat", named),
		}, p.Options()...)
		stack, err := testBuild(opts...)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		tool, err := stack.FlowAsTool("repair_boundary", boundary, gohan.WithDescription("boundary"), gohan.WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("FlowAsTool: %v", err)
		}
		ledger := chains.NewLimitsState()
		ledger.Charge(types.Usage{InputTokens: 1200}, types.Pricing{})
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{
			RunID:     "run-chat",
			RootRunID: "run-chat",
			SessionID: "s1",
			Flow:      "chat",
		}), ledger)
		_, err = tool.Call(ctx, nil)
		var over *types.LimitExceededError
		blocked := errors.As(err, &over) && over.Limit == "MaxTotalTokens"
		if wantBlocked && !blocked {
			t.Fatalf("control err = %v, want MaxTotalTokens limit", err)
		}
		if !wantBlocked && blocked {
			t.Fatalf("subflow blocked without a limit step: %v", err)
		}
		if !wantBlocked && err != nil {
			t.Fatalf("subflow call: %v", err)
		}
	}

	t.Run("control keeps token boundary", func(t *testing.T) {
		checkBoundary(t, std.Interactive(), true)
	})

	t.Run("manual limit removal drops token boundary", func(t *testing.T) {
		p := std.Interactive()
		kept := make(chains.ToolChain, 0, len(p.ToolChain))
		for _, s := range p.ToolChain {
			if s.Kind != chains.KindLimit {
				kept = append(kept, s)
			}
		}
		p.ToolChain = kept
		checkBoundary(t, p, false)
	})
}

type repairBoundaryIn struct{}

type repairBoundaryOut struct{}

func TestManifestRepair(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"duplicate tool", `{"version":1,"tools":[{"name":"search","hash":"h1"},{"name":"search","hash":"h2"}]}`},
		{"empty name", `{"version":1,"tools":[{"name":"","hash":"h1"}]}`},
		{"empty hash", `{"version":1,"tools":[{"name":"search","hash":""}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := std.ParseManifest([]byte(tc.raw)); err == nil {
				t.Fatalf("ParseManifest accepted %s", tc.raw)
			}
		})
	}

	t.Run("valid manifest parses", func(t *testing.T) {
		m, err := std.ParseManifest([]byte(`{"version":1,"tools":[{"name":"search","hash":"h1"}]}`))
		if err != nil {
			t.Fatalf("ParseManifest: %v", err)
		}
		if m["search"] != "h1" {
			t.Fatalf("manifest = %v, want search h1", m)
		}
	})
}

func TestToolFilterRepair(t *testing.T) {
	base := []types.ToolSpec{
		{Name: "search_catalog", Effect: types.ReadOnly},
		{Name: "create_booking", Effect: types.SideEffect},
	}

	t.Run("nil filter copies base", func(t *testing.T) {
		out, err := std.NarrowTools(base, nil, 0)
		if err != nil {
			t.Fatalf("NarrowTools: %v", err)
		}
		if len(out) != len(base) {
			t.Fatalf("len = %d, want %d", len(out), len(base))
		}
		out[0].Name = "mutated"
		if base[0].Name != "search_catalog" {
			t.Fatal("NarrowTools result aliases base")
		}
	})

	t.Run("filter input is copied", func(t *testing.T) {
		filter := func(specs []types.ToolSpec, turn int) []types.ToolSpec {
			specs[0].Name = "mutated"
			return specs[1:]
		}
		out, err := std.NarrowTools(base, filter, 1)
		if err != nil {
			t.Fatalf("NarrowTools: %v", err)
		}
		if len(out) != 1 || out[0].Name != "create_booking" {
			t.Fatalf("out = %v, want only create_booking", names(out))
		}
		if base[0].Name != "search_catalog" {
			t.Fatal("filter mutated base through its input slice")
		}
	})

	t.Run("widened error names first in filter order", func(t *testing.T) {
		for range 20 {
			filter := func([]types.ToolSpec, int) []types.ToolSpec {
				return []types.ToolSpec{{Name: "zeta"}, {Name: "alpha"}}
			}
			_, err := std.NarrowTools(base, filter, 1)
			if !errors.Is(err, std.ErrToolFilterWidened) {
				t.Fatalf("err = %v, want ErrToolFilterWidened", err)
			}
			if !strings.Contains(err.Error(), `"zeta"`) {
				t.Fatalf("err = %v, want first widened tool zeta", err)
			}
		}
	})
}
