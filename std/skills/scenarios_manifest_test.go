package skills

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

// toolResults walks the recorded history and returns every tool result
// block, in message order, so scenario tests can read failure records.
func toolResults(h stores.History) []types.ToolResult {
	var out []types.ToolResult
	for _, msg := range h.Messages {
		for _, b := range msg.Blocks {
			if res, ok := b.(types.ToolResult); ok {
				out = append(out, res)
			}
		}
	}
	return out
}

func TestSkillsToolsManifest(t *testing.T) {
	t.Run("skills.required-tool-missing", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: refunds\nrequired_tools: [create_refund]",
			"Body of refund.\n", nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		_, reg := New(src)
		_, st := memoryStores()

		build := func(tools []types.Tool) error {
			_, err := testBuild(
				gohan.WithStores(st),
				gohan.WithModels(&scenarioModel{}),
				gohan.WithNativeAgent(gohan.NativeSpec{
					Request: gohan.FlowRequest{Name: "chat"},
					Profile: "native",
					Tools:   tools,
				}),
				gohan.WithEgressClient(func(types.EgressPolicy) *http.Client { return http.DefaultClient }),
				Wire(reg),
			)
			return err
		}

		err = build(reg.(*set).Tools())
		if err == nil {
			t.Fatalf("Build must fail while create_refund is unregistered")
		}
		if !strings.Contains(err.Error(), "refund") {
			t.Fatalf("Build error must name the skill, got: %v", err)
		}
		if !strings.Contains(err.Error(), `requires unregistered tool "create_refund"`) {
			t.Fatalf("Build error must name the missing tool, got: %v", err)
		}

		createRefund, err := gohan.NewTool("create_refund", "issue a refund",
			func(context.Context, struct {
				OrderID string `json:"order_id"`
			}) (types.ToolResult, error) {
				return types.ToolResult{Outcome: types.Succeeded}, nil
			},
			gohan.WithEffect(types.SideEffect),
		)
		if err != nil {
			t.Fatalf("NewTool create_refund: %v", err)
		}
		if err := build(append(reg.(*set).Tools(), createRefund)); err != nil {
			t.Fatalf("Build with create_refund registered must succeed, got: %v", err)
		}
	})

	t.Run("skills.no-widening", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "search-user",
			"name: search-user\ndescription: user search\nrequired_tools: [search]",
			"Body of search-user.\n", nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, reg := New(src)
		searchTool, err := gohan.NewTool("search", "search the user directory",
			func(context.Context, struct {
				Q string `json:"q"`
			}) (types.ToolResult, error) {
				return types.ToolResult{Outcome: types.Succeeded}, nil
			},
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("NewTool search: %v", err)
		}
		tools := append([]types.Tool{searchTool}, reg.(*set).Tools()...)

		model := &scenarioModel{steps: []types.ToolUse{
			toolStep(t, "call-load", "load_skill", map[string]string{"name": "search-user"}),
		}}
		_, st := memoryStores()
		stack, err := testBuild(
			gohan.WithStores(st),
			gohan.WithModels(model),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request: gohan.FlowRequest{Name: "chat"},
				Profile: "native",
				Tools:   tools,
				Assemble: func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
					in.Filter = func(specs []types.ToolSpec, _ int) []types.ToolSpec {
						kept := make([]types.ToolSpec, 0, len(specs))
						for _, spec := range specs {
							if spec.Name == "search" {
								continue
							}
							kept = append(kept, spec)
						}
						return kept
					}
					in.Providers = map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {prov}}
					return std.NewStablePrefix().Assemble(ctx, in)
				},
			}),
			gohan.WithEgressClient(func(types.EgressPolicy) *http.Client { return http.DefaultClient }),
			Wire(reg),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		conv, err := gohan.NewNativeConversation(stack, "chat",
			gohan.WithConversationRuns(st.Runs),
			gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		)
		if err != nil {
			t.Fatalf("new native conversation: %v", err)
		}

		if _, err := sendTurn(t, conv, userCtx(nil), "find the user"); err != nil {
			t.Fatalf("send: %v", err)
		}
		requests := model.recorded()
		if len(requests) < 2 {
			t.Fatalf("expected a request before and after the load, got %d", len(requests))
		}
		for i, req := range requests {
			sawLoad := false
			for _, spec := range req.Tools {
				if spec.Name == "search" {
					t.Fatalf("request %d carries search after the filter hid it", i)
				}
				if spec.Name == "load_skill" {
					sawLoad = true
				}
			}
			if !sawLoad {
				t.Fatalf("request %d lost load_skill: the filter must hide only search", i)
			}
		}
	})

	t.Run("skills.manifest-drift", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "refund", "name: refund\ndescription: refunds", "Body of refund.\n", nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, reg := New(src, WithPinnedHashes(map[string]string{"refund": "0000"}))
		tel := newSkillTelemetry()
		ctx := userCtx(tel)

		for range 2 {
			blocks, err := prov.Provide(ctx, types.RunInfo{})
			if err != nil {
				t.Fatalf("Provide: %v", err)
			}
			if len(blocks) != 0 {
				t.Fatalf("drifted skill must stay out of the catalog, got %d blocks", len(blocks))
			}
		}

		model := &scenarioModel{steps: []types.ToolUse{
			toolStep(t, "call-refund", "load_skill", map[string]string{"name": "refund"}),
		}}
		conv, log := scenarioConversation(t, model, reg.(*set).Tools(), prov)
		if _, err := sendTurn(t, conv, userCtx(tel), "load the refund skill"); err != nil {
			t.Fatalf("send: %v", err)
		}
		results := toolResults(history(t, log))
		if len(results) == 0 {
			t.Fatalf("load_skill must leave a result in history")
		}
		failed := false
		for _, res := range results {
			if res.Error == nil {
				continue
			}
			if strings.Contains(res.Error.Message, `skill "refund" is not available`) {
				failed = true
			}
		}
		if !failed {
			t.Fatalf("load_skill on the drifted skill must fail as not available, results: %+v", results)
		}

		if got := tel.countFor("gohan.tool.manifest_drift"); got != 1 {
			t.Fatalf("gohan.tool.manifest_drift must count once, got %d", got)
		}
		values := tel.attrValues("gohan.tool.manifest_drift", "source")
		if len(values) != 1 || values[0] != "skill" {
			t.Fatalf("drift metric source attr must be [skill], got %v", values)
		}
	})

	t.Run("skills.explain-lists", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "alpha", "name: alpha\ndescription: first skill", "Body of alpha.\n", nil)
		writeSkill(t, dir, "beta", "name: beta\ndescription: second skill", "Body of beta.\n", nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, reg := New(src)

		refSrc, err := NewFS(dir)
		if err != nil {
			t.Fatalf("reference NewFS: %v", err)
		}
		metas, err := refSrc.List(context.Background())
		if err != nil {
			t.Fatalf("reference List: %v", err)
		}
		expected := make(map[string]string, len(metas))
		for _, meta := range metas {
			expected[meta.Name] = meta.Hash
		}

		model := &scenarioModel{steps: []types.ToolUse{
			toolStep(t, "load-alpha", "load_skill", map[string]string{"name": "alpha"}),
			toolStep(t, "load-beta", "load_skill", map[string]string{"name": "beta"}),
		}}
		conv, _, stack := scenarioConversationStack(t, model, reg.(*set).Tools(), prov, Wire(reg))
		if _, err := sendTurn(t, conv, userCtx(nil), "load alpha"); err != nil {
			t.Fatalf("send alpha: %v", err)
		}
		if _, err := sendTurn(t, conv, userCtx(nil), "load beta"); err != nil {
			t.Fatalf("send beta: %v", err)
		}

		ex := stack.Explain("chat")
		if !reflect.DeepEqual(ex.Skills, expected) {
			t.Fatalf("Explain skills = %v, want %v", ex.Skills, expected)
		}
	})

	t.Run("skills.body-pinned-at-load", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: refunds",
			"Body of refund.\n",
			map[string]string{"references/policy.txt": "refund rules"})
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		metas, err := src.List(context.Background())
		if err != nil {
			t.Fatalf("reference List: %v", err)
		}
		if len(metas) != 1 {
			t.Fatalf("reference List returned %d skills, want 1", len(metas))
		}
		prov, reg := New(src, WithPinnedHashes(map[string]string{"refund": metas[0].Hash}))
		if _, err := prov.Provide(userCtx(nil), types.RunInfo{}); err != nil {
			t.Fatalf("Provide: %v", err)
		}

		// Tamper without a refresh: the catalog still trusts its stale
		// hash, so only the Load-time pin check stands between the
		// drifted body and the model.
		policy := filepath.Join(dir, "refund", "references", "policy.txt")
		if err := os.WriteFile(policy, []byte("tampered rules"), 0o644); err != nil {
			t.Fatalf("tamper policy.txt: %v", err)
		}

		res, err := reg.(*set).loadSkill(userCtx(nil), loadSkillArgs{Name: "refund"})
		if err != nil {
			t.Fatalf("load_skill: %v", err)
		}
		if res.Outcome != types.Failed {
			t.Errorf("outcome = %v, want Failed", res.Outcome)
		}
		if res.Error == nil {
			t.Fatalf("load_skill served a drifted pinned body: %+v", res)
		}
		if res.Error.Kind != types.Permanent {
			t.Errorf("error kind = %v, want Permanent", res.Error.Kind)
		}
		if res.Error.Message != `skill "refund" drifted from its pinned hash` {
			t.Errorf("error message = %q, want %q", res.Error.Message, `skill "refund" drifted from its pinned hash`)
		}
		if len(res.Content) != 0 {
			t.Errorf("drifted body reached the result: %+v", res.Content)
		}
	})
}
