package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	stdcontext "github.com/victorzhuk/gohan/std/context"
)

// registeredToolSet is the concrete shape New returns: the ToolSet
// lookup plus the tools slice the harness feeds into NativeSpec.
type registeredToolSet interface {
	gohan.ToolSet
	Tools() []types.Tool
}

// textEstimator charges a fixed cost per message plus one token per byte
// of Text content, walking into tool-result blocks so skill bodies carry
// measurable cost and clearing shows up as a saving. A pure block count
// cannot move the estimate: the placeholder is one Text block like the
// body it replaces.
type textEstimator struct{}

func (textEstimator) Estimate(req types.ModelRequest, _ types.Caps) int {
	n := 10 * len(req.Messages)
	var walk func(blocks []types.Block)
	walk = func(blocks []types.Block) {
		for _, b := range blocks {
			switch v := b.(type) {
			case types.Text:
				n += len(v.Text)
			case types.ToolResult:
				walk(v.Content)
			}
		}
	}
	for _, m := range req.Messages {
		walk(m.Blocks)
	}
	return n
}

// textsContaining collects every Text block carrying needle, descending
// into tool-result content, across system blocks and request messages.
func textsContaining(reqs []types.ModelRequest, needle string) []types.Text {
	var texts []types.Text
	var walk func(blocks []types.Block)
	walk = func(blocks []types.Block) {
		for _, b := range blocks {
			switch v := b.(type) {
			case types.Text:
				if strings.Contains(v.Text, needle) {
					texts = append(texts, v)
				}
			case types.ToolResult:
				walk(v.Content)
			}
		}
	}
	for _, req := range reqs {
		walk(req.System)
		for _, m := range req.Messages {
			walk(m.Blocks)
		}
	}
	return texts
}

// historyTexts collects every Text block in a history, descending into
// tool-result content, in message order.
func historyTexts(h stores.History) []types.Text {
	var texts []types.Text
	var walk func(blocks []types.Block)
	walk = func(blocks []types.Block) {
		for _, b := range blocks {
			switch v := b.(type) {
			case types.Text:
				texts = append(texts, v)
			case types.ToolResult:
				walk(v.Content)
			}
		}
	}
	for _, m := range h.Messages {
		walk(m.Blocks)
	}
	return texts
}

// historyToolResults collects the tool results of a history in message
// order.
func historyToolResults(h stores.History) []types.ToolResult {
	var results []types.ToolResult
	for _, m := range h.Messages {
		for _, b := range m.Blocks {
			if r, ok := b.(types.ToolResult); ok {
				results = append(results, r)
			}
		}
	}
	return results
}

func TestSkillsProgressiveDisclosure(t *testing.T) {
	t.Run("skills.catalog-prefix-stable", func(t *testing.T) {
		dir := t.TempDir()
		names := manySkills(t, dir, 30)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, set := New(src)
		model := &scenarioModel{}
		conv, _ := scenarioConversation(t, model, set.(registeredToolSet).Tools(), prov)
		for range 2 {
			if _, err := sendTurn(t, conv, userCtx(nil), "what skills are available?"); err != nil {
				t.Fatalf("send: %v", err)
			}
		}
		texts := textsContaining(model.recorded(), "skill-000: ")
		if len(texts) < 2 {
			t.Fatalf("catalog block seen in %d requests, want at least 2", len(texts))
		}
		if texts[0].Text != texts[1].Text {
			t.Fatalf("catalog changed between requests:\nfirst:\n%s\nsecond:\n%s", texts[0].Text, texts[1].Text)
		}
		var lines []string
		for _, ln := range strings.Split(texts[0].Text, "\n") {
			if strings.TrimSpace(ln) != "" {
				lines = append(lines, ln)
			}
		}
		if len(lines) != len(names) {
			t.Fatalf("catalog has %d lines, want %d:\n%s", len(lines), len(names), texts[0].Text)
		}
		for i, name := range names {
			if !strings.HasPrefix(lines[i], name+": ") {
				t.Fatalf("line %d = %q, want it to start with %q", i, lines[i], name+": ")
			}
			if strings.TrimSpace(strings.TrimPrefix(lines[i], name+": ")) == "" {
				t.Fatalf("line %d carries no description: %q", i, lines[i])
			}
		}
	})

	t.Run("skills.body-on-demand", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "refund-dispute", "name: refund-dispute\ndescription: handle refund disputes", "REFUND-BODY-MARKER", nil)
		writeSkill(t, dir, "orders", "name: orders\ndescription: look up past orders", "ORDERS-BODY-MARKER", nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, set := New(src)
		model := &scenarioModel{steps: []types.ToolUse{
			toolStep(t, "call1", "load_skill", map[string]string{"name": "refund-dispute"}),
		}}
		conv, log := scenarioConversation(t, model, set.(registeredToolSet).Tools(), prov)
		tel := newSkillTelemetry()
		if _, err := sendTurn(t, conv, userCtx(tel), "open a refund dispute"); err != nil {
			t.Fatalf("send: %v", err)
		}
		h := history(t, log)
		var bodyFound bool
		for _, txt := range resultTexts(h) {
			if txt.Text != "REFUND-BODY-MARKER" {
				continue
			}
			if want := (types.Origin{Kind: types.OriginTool, Name: "skill/refund-dispute"}); txt.Origin != want {
				t.Fatalf("body origin = %v, want %v", txt.Origin, want)
			}
			bodyFound = true
		}
		if !bodyFound {
			t.Fatalf("refund body missing from tool results: %#v", resultTexts(h))
		}
		for _, txt := range historyTexts(h) {
			if strings.Contains(txt.Text, "ORDERS-BODY-MARKER") {
				t.Fatalf("unloaded orders body leaked into history: %q origin %v", txt.Text, txt.Origin)
			}
		}
		if n := len(textsContaining(model.recorded(), "ORDERS-BODY-MARKER")); n != 0 {
			t.Fatalf("unloaded orders body present in %d model-visible request blocks, want none", n)
		}
		reqs := model.recorded()
		if len(reqs) == 0 {
			t.Fatal("no requests recorded")
		}
		if n := len(textsContaining(reqs[:1], "REFUND-BODY-MARKER")); n != 0 {
			t.Fatalf("refund body present in %d blocks of the pre-load request, want none", n)
		}
		if got := tel.countFor("gohan.skill.loaded"); got < 1 {
			t.Fatalf("gohan.skill.loaded = %d, want at least 1", got)
		}
		var named bool
		for _, v := range tel.attrValues("gohan.skill.loaded", "name") {
			if v == "refund-dispute" {
				named = true
			}
		}
		if !named {
			t.Fatalf("gohan.skill.loaded names = %v, want refund-dispute", tel.attrValues("gohan.skill.loaded", "name"))
		}
	})

	t.Run("skills.body-clearable", func(t *testing.T) {
		dir := t.TempDir()
		body := "REFUND-BODY-MARKER\n" + strings.Repeat("d", 256)
		writeSkill(t, dir, "refund-dispute", "name: refund-dispute\ndescription: handle refund disputes", body, nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, set := New(src)
		model := &scenarioModel{}
		for _, id := range []string{"c1", "c2", "c3", "c4"} {
			model.steps = append(model.steps, toolStep(t, id, "load_skill", map[string]string{"name": "refund-dispute"}))
		}
		conv, log := scenarioConversation(t, model, set.(registeredToolSet).Tools(), prov)
		for range 4 {
			if _, err := sendTurn(t, conv, userCtx(nil), "walk me through it again"); err != nil {
				t.Fatalf("send: %v", err)
			}
		}
		h := history(t, log)
		est := textEstimator{}
		proj := stdcontext.NewClearToolResults(stdcontext.WithClearEstimator(est))
		proj.Keep = 2
		proj.ClearAtLeast = 1
		out, err := proj.Project(context.Background(), h, types.ModelProfile{ContextWindow: 100000})
		if err != nil {
			t.Fatalf("project: %v", err)
		}
		results := historyToolResults(out)
		if len(results) != 4 {
			t.Fatalf("history holds %d tool results, want 4", len(results))
		}
		for i, r := range results[:2] {
			if len(r.Content) != 1 {
				t.Fatalf("cleared result %d carries %d blocks, want 1", i, len(r.Content))
			}
			txt, ok := r.Content[0].(types.Text)
			if !ok {
				t.Fatalf("cleared result %d block is %T, want Text", i, r.Content[0])
			}
			if txt.Text != "[tool result cleared]" {
				t.Fatalf("cleared result %d text = %q, want placeholder", i, txt.Text)
			}
			if r.Origin != (types.Origin{Kind: types.OriginTool, Name: "load_skill"}) {
				t.Fatalf("cleared result %d origin = %v, want the retained result origin", i, r.Origin)
			}
		}
		for i, r := range results[2:] {
			if len(r.Content) != 1 {
				t.Fatalf("retained result %d carries %d blocks, want 1", i+2, len(r.Content))
			}
			txt, ok := r.Content[0].(types.Text)
			if !ok {
				t.Fatalf("retained result %d block is %T, want Text", i+2, r.Content[0])
			}
			if !strings.Contains(txt.Text, "REFUND-BODY-MARKER") {
				t.Fatalf("retained result %d lost the body: %q", i+2, txt.Text)
			}
			if want := (types.Origin{Kind: types.OriginTool, Name: "skill/refund-dispute"}); txt.Origin != want {
				t.Fatalf("retained body origin = %v, want %v", txt.Origin, want)
			}
		}
	})

	t.Run("skills.resource-to-store", func(t *testing.T) {
		dir := t.TempDir()
		writeSkill(t, dir, "refund-dispute", "name: refund-dispute\ndescription: handle refund disputes", "Refund policy lives here.", map[string]string{
			"references/policy.txt": strings.Repeat("x", 512),
		})
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		store := stores.NewMemoryOutputs()
		prov, set := New(src, WithOutputStore(store), WithMaxOutput(64))
		model := &scenarioModel{steps: []types.ToolUse{
			toolStep(t, "r1", "read_skill_resource", map[string]string{"name": "refund-dispute", "path": "references/policy.txt"}),
		}}
		conv, log := scenarioConversation(t, model, set.(registeredToolSet).Tools(), prov)
		if _, err := sendTurn(t, conv, userCtx(nil), "read the refund policy"); err != nil {
			t.Fatalf("send: %v", err)
		}
		var res *types.ToolResult
		for _, r := range historyToolResults(history(t, log)) {
			if r.ID == "r1" {
				res = &r
			}
		}
		if res == nil {
			t.Fatal("read_skill_resource result missing from history")
		}
		if res.Ref == "" {
			t.Fatal("oversized resource read stored no ref")
		}
		if len(res.Content) != 1 {
			t.Fatalf("result carries %d blocks, want 1", len(res.Content))
		}
		txt, ok := res.Content[0].(types.Text)
		if !ok {
			t.Fatalf("result block is %T, want Text", res.Content[0])
		}
		if !strings.Contains(txt.Text, "truncated at 64 bytes") {
			t.Fatalf("excerpt names no 64-byte cap: %q", txt.Text)
		}
		if !strings.Contains(txt.Text, res.Ref) {
			t.Fatalf("excerpt names no ref: %q", txt.Text)
		}
		got, err := store.Get(userCtx(nil), res.Ref)
		if err != nil {
			t.Fatalf("store get: %v", err)
		}
		// Get returns the canonical block encoding, not the raw text.
		var msg types.Message
		if err := json.Unmarshal(got, &msg); err != nil {
			t.Fatalf("decode stored ref: %v", err)
		}
		if len(msg.Blocks) != 1 {
			t.Fatalf("stored ref holds %d blocks, want 1", len(msg.Blocks))
		}
		blob, ok := msg.Blocks[0].(types.Text)
		if !ok {
			t.Fatalf("stored ref block is %T, want Text", msg.Blocks[0])
		}
		if blob.Text != strings.Repeat("x", 512) {
			t.Fatalf("stored bytes = %d, want the full 512-byte payload", len(blob.Text))
		}
	})
}

func TestSkillsCatalogConcurrency(t *testing.T) {
	t.Run("concurrent-catalog", func(t *testing.T) {
		dir := t.TempDir()
		names := manySkills(t, dir, 6)
		writeSkill(t, dir, "skill-001",
			"name: skill-001\ndescription: deterministic skill 001",
			"Body of skill-001.\n",
			map[string]string{"references/notes.txt": "skill-001 notes"})
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		prov, set := New(src)
		var loadTool, readTool types.Tool
		for _, tl := range set.(registeredToolSet).Tools() {
			switch tl.Spec().Name {
			case "load_skill":
				loadTool = tl
			case "read_skill_resource":
				readTool = tl
			}
		}
		if loadTool == nil || readTool == nil {
			t.Fatalf("skill tools missing: load_skill present=%t read_skill_resource present=%t",
				loadTool != nil, readTool != nil)
		}
		skillSet, ok := set.(gohan.SkillSet)
		if !ok {
			t.Fatalf("set implements %T, want gohan.SkillSet too", set)
		}
		ctx := userCtx(nil)
		var (
			mu   sync.Mutex
			errs []error
			wg   sync.WaitGroup
		)
		for g := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ops := []func() error{
					func() error { _, err := prov.Provide(ctx, types.RunInfo{}); return err },
					func() error {
						_, err := loadTool.Call(ctx, json.RawMessage(`{"name":"skill-001"}`))
						return err
					},
					func() error {
						_, err := readTool.Call(ctx, json.RawMessage(`{"name":"skill-001","path":"references/notes.txt"}`))
						return err
					},
					func() error { skillSet.SkillHashes(); return nil },
					func() error { skillSet.RequiredTools(); return nil },
				}
				for i := range 20 {
					for shift := range ops {
						err := ops[(i+g+shift)%len(ops)]()
						if err == nil {
							continue
						}
						mu.Lock()
						errs = append(errs, fmt.Errorf("goroutine %d iter %d: %w", g, i, err))
						mu.Unlock()
					}
				}
			}()
		}
		wg.Wait()
		for _, err := range errs {
			t.Errorf("concurrent access: %v", err)
		}
		blocks, err := prov.Provide(ctx, types.RunInfo{})
		if err != nil {
			t.Fatalf("final provide: %v", err)
		}
		if len(blocks) != 1 {
			t.Fatalf("final catalog carries %d blocks, want 1", len(blocks))
		}
		txt, ok := blocks[0].(types.Text)
		if !ok {
			t.Fatalf("final catalog block is %T, want Text", blocks[0])
		}
		var lines []string
		for _, ln := range strings.Split(txt.Text, "\n") {
			if strings.TrimSpace(ln) != "" {
				lines = append(lines, ln)
			}
		}
		if len(lines) != len(names) {
			t.Fatalf("final catalog has %d lines, want %d:\n%s", len(lines), len(names), txt.Text)
		}
		for i, name := range names {
			if !strings.HasPrefix(lines[i], name+": ") {
				t.Fatalf("line %d = %q, want it to start with %q", i, lines[i], name+": ")
			}
		}
	})
}
