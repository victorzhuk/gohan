package toolsearch_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/toolsearch"
)

func deferredCatalog() []types.ToolSpec {
	specs := make([]types.ToolSpec, 0, 46)
	for i := range 40 {
		specs = append(specs, types.ToolSpec{
			Name:        fmt.Sprintf("deferred_tool_%02d", i),
			Description: "A deferred tool",
			Effect:      types.ReadOnly,
			Deferred:    true,
		})
	}
	for i := range 4 {
		specs = append(specs, types.ToolSpec{
			Name:        fmt.Sprintf("loaded_tool_%d", i),
			Description: "Always loaded",
			Effect:      types.ReadOnly,
		})
	}
	specs = append(specs,
		types.ToolSpec{Name: "render_voucher", Description: "Render a voucher PDF", Effect: types.ReadOnly, Deferred: true},
		types.ToolSpec{Name: toolsearch.SearchToolsName, Description: "Search deferred tools", Effect: types.ReadOnly},
	)
	return specs
}

func assembledNames(t *testing.T, catalog []types.ToolSpec, active []string, turn int) []string {
	t.Helper()
	set, err := std.NarrowTools(catalog, toolsearch.DeferredFilter(active), turn)
	if err != nil {
		t.Fatalf("filter turn %d: %v", turn, err)
	}
	return names(set)
}

func contains(set []string, want string) bool {
	for _, n := range set {
		if n == want {
			return true
		}
	}
	return false
}

func names(specs []types.ToolSpec) []string {
	out := make([]string, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.Name)
	}
	return out
}

func TestDeferredTools(t *testing.T) {
	t.Run("tools.not-assembled-until-discovered", func(t *testing.T) {
		catalog := deferredCatalog()
		got := assembledNames(t, catalog, nil, 1)
		if len(got) != 5 {
			t.Fatalf("assembled = %d tools, want 5 (4 loaded + search_tools)", len(got))
		}
		for _, name := range got {
			if name != toolsearch.SearchToolsName && !strings.HasPrefix(name, "loaded_tool_") {
				t.Fatalf("deferred tool %q leaked into the assembled set", name)
			}
		}
		if !contains(got, toolsearch.SearchToolsName) {
			t.Fatal("search_tools missing from the assembled set")
		}

		registry := func() []types.ToolSpec { return catalog }
		search, err := toolsearch.NewSearchTools(registry)
		if err != nil {
			t.Fatalf("build search_tools: %v", err)
		}
		res, err := search.Call(context.Background(), json.RawMessage(`{"query":"voucher"}`))
		if err != nil {
			t.Fatalf("search_tools call: %v", err)
		}
		text, ok := res.Content[0].(types.Text)
		if !ok {
			t.Fatalf("content block %T, want Text", res.Content[0])
		}
		if !strings.Contains(text.Text, "render_voucher") {
			t.Fatalf("search result %q, want it to name render_voucher", text.Text)
		}

		active := toolsearch.Activate(nil, "render_voucher")
		after := assembledNames(t, catalog, active, 2)
		if !contains(after, "render_voucher") {
			t.Fatal("discovered tool absent from the assembled set after activation")
		}
	})

	t.Run("activation-save-load-roundtrip", func(t *testing.T) {
		catalog := deferredCatalog()
		active := toolsearch.Activate(nil, "render_voucher")

		var cp stores.Checkpoint
		if err := toolsearch.Save(&cp, active); err != nil {
			t.Fatalf("save activation: %v", err)
		}
		loaded, ok, err := toolsearch.Load(cp)
		if err != nil || !ok {
			t.Fatalf("load activation: ok=%v err=%v, want loaded", ok, err)
		}
		if !contains(loaded.Active, "render_voucher") {
			t.Fatalf("active set after resume = %v, want render_voucher", loaded.Active)
		}

		recomputed := assembledNames(t, catalog, loaded.Active, 1)
		if !contains(recomputed, "render_voucher") {
			t.Fatalf("recomputed set after resume = %v, want render_voucher", recomputed)
		}

		var drift types.ErrToolSetDrift
		err = std.ToolSetDrift(loaded.Active, recomputedWithout(recomputed, "render_voucher"))
		if !errors.As(err, &drift) {
			t.Fatalf("error = %v, want ErrToolSetDrift", err)
		}
		if len(drift.Missing) != 1 || drift.Missing[0] != "render_voucher" {
			t.Fatalf("drift = %+v, want Missing [render_voucher]", drift)
		}
	})
}

func TestSearchToolsBounds(t *testing.T) {
	t.Run("nil-registry-is-an-error", func(t *testing.T) {
		if _, err := toolsearch.NewSearchTools(nil); err == nil {
			t.Fatal("NewSearchTools(nil) = nil error, want a registry error")
		}
	})

	t.Run("output-capped-at-max-output", func(t *testing.T) {
		const marker = "\n[search_tools truncated]"
		hugeDesc := strings.Repeat("😀", 20<<10)
		catalog := []types.ToolSpec{
			{Name: "whole_tool", Description: "keeps unicode — αβγ", Effect: types.ReadOnly, Deferred: true},
			{Name: "huge_tool", Description: hugeDesc, Effect: types.ReadOnly, Deferred: true},
			{Name: "after_tool", Description: "never reached", Effect: types.ReadOnly, Deferred: true},
		}
		search, err := toolsearch.NewSearchTools(func() []types.ToolSpec { return catalog })
		if err != nil {
			t.Fatalf("build search_tools: %v", err)
		}

		ordinary, err := search.Call(context.Background(), json.RawMessage(`{"query":"whole_tool"}`))
		if err != nil {
			t.Fatalf("ordinary search_tools call: %v", err)
		}
		ordinaryText, ok := ordinary.Content[0].(types.Text)
		if !ok {
			t.Fatalf("ordinary content block %T, want Text", ordinary.Content[0])
		}
		const wantOrdinary = `[{"name":"whole_tool","description":"keeps unicode — αβγ"}]`
		if ordinaryText.Text != wantOrdinary {
			t.Fatalf("ordinary output = %q, want %q", ordinaryText.Text, wantOrdinary)
		}

		res, err := search.Call(context.Background(), json.RawMessage(`{"query":"tool"}`))
		if err != nil {
			t.Fatalf("search_tools call: %v", err)
		}
		text, ok := res.Content[0].(types.Text)
		if !ok {
			t.Fatalf("content block %T, want Text", res.Content[0])
		}
		if len(text.Text) > search.Spec().MaxOutput {
			t.Fatalf("output length = %d, want <= MaxOutput %d", len(text.Text), search.Spec().MaxOutput)
		}
		if !utf8.ValidString(text.Text) {
			t.Fatal("capped output is not valid UTF-8")
		}
		var got []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal([]byte(text.Text), &got); err != nil {
			t.Fatalf("decode capped output: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("decoded matches = %d, want 2 (whole then truncated)", len(got))
		}
		if got[0].Name != "whole_tool" || got[0].Description != "keeps unicode — αβγ" {
			t.Fatalf("first match = %+v, want whole_tool with intact description", got[0])
		}
		if got[1].Name != "huge_tool" {
			t.Fatalf("second match name = %q, want huge_tool", got[1].Name)
		}
		if !strings.Contains(got[1].Description, marker) {
			t.Fatalf("truncated description lacks marker: %q", got[1].Description[max(0, len(got[1].Description)-80):])
		}
		if !utf8.ValidString(got[1].Description) {
			t.Fatal("truncated description is not valid UTF-8")
		}
		kept, ok := strings.CutSuffix(got[1].Description, marker)
		if !ok || !strings.HasPrefix(hugeDesc, kept) || len(kept) >= len(hugeDesc) {
			t.Fatalf("truncated description = %d bytes (ok=%v), want a proper UTF-8 prefix of %d bytes", len(got[1].Description), ok, len(hugeDesc))
		}
	})

	t.Run("near-cap-first-match-marks-omission", func(t *testing.T) {
		const marker = "\n[search_tools truncated]"
		var catalog []types.ToolSpec
		search, err := toolsearch.NewSearchTools(func() []types.ToolSpec { return catalog })
		if err != nil {
			t.Fatalf("build search_tools: %v", err)
		}
		maxOut := search.Spec().MaxOutput
		overhead, err := json.Marshal(struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}{})
		if err != nil {
			t.Fatalf("measure match overhead: %v", err)
		}
		const slack = 20
		firstDesc := strings.Repeat("a", maxOut-len(overhead)-len("[]")-slack)
		catalog = []types.ToolSpec{
			{Name: "near_cap_tool", Description: firstDesc, Effect: types.ReadOnly, Deferred: true},
			{Name: "unfit_tool", Description: "omitted", Effect: types.ReadOnly, Deferred: true},
		}

		res, err := search.Call(context.Background(), json.RawMessage(`{"query":"tool"}`))
		if err != nil {
			t.Fatalf("search_tools call: %v", err)
		}
		text, ok := res.Content[0].(types.Text)
		if !ok {
			t.Fatalf("content block %T, want Text", res.Content[0])
		}
		if len(text.Text) > maxOut {
			t.Fatalf("output length = %d, want <= %d", len(text.Text), maxOut)
		}
		if !utf8.ValidString(text.Text) {
			t.Fatal("capped output is not valid UTF-8")
		}
		var got []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if err := json.Unmarshal([]byte(text.Text), &got); err != nil {
			t.Fatalf("decode capped output: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("decoded matches = %d, want 1 (second match omitted)", len(got))
		}
		if got[0].Name != "near_cap_tool" {
			t.Fatalf("first match name = %q, want near_cap_tool", got[0].Name)
		}
		kept, ok := strings.CutSuffix(got[0].Description, marker)
		if !ok {
			t.Fatalf("shortened first description lacks marker: %q", got[0].Description[max(0, len(got[0].Description)-80):])
		}
		if !utf8.ValidString(got[0].Description) {
			t.Fatal("shortened description is not valid UTF-8")
		}
		if !strings.HasPrefix(firstDesc, kept) || len(kept) >= len(firstDesc) {
			t.Fatalf("shortened description = %d bytes, want a proper prefix of %d bytes", len(kept), len(firstDesc))
		}
	})

	t.Run("unmarkable-matches-return-size-limit-error", func(t *testing.T) {
		const marker = "\n[search_tools truncated]"
		var catalog []types.ToolSpec
		search, err := toolsearch.NewSearchTools(func() []types.ToolSpec { return catalog })
		if err != nil {
			t.Fatalf("build search_tools: %v", err)
		}
		maxOut := search.Spec().MaxOutput
		overhead, err := json.Marshal(struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}{})
		if err != nil {
			t.Fatalf("measure match overhead: %v", err)
		}
		const firstName = "head_tool"
		lastName := strings.Repeat("b", 1000)
		nextName := strings.Repeat("c", 2000)
		const lastDesc = "match"
		lastChunk := len(overhead) + len(lastName) + len(lastDesc)
		lastAvailable := lastChunk + 10
		if lastAvailable >= len(overhead)+len(lastName)+len(marker) {
			t.Fatalf("fixture leaves room for the last marker: available=%d encoded=%d",
				lastAvailable, len(overhead)+len(lastName)+len(marker))
		}
		firstDesc := strings.Repeat("a", maxOut-len(overhead)-len(firstName)-len("[]")-1-lastAvailable)
		catalog = []types.ToolSpec{
			{Name: firstName, Description: firstDesc, Effect: types.ReadOnly, Deferred: true},
			{Name: lastName, Description: lastDesc, Effect: types.ReadOnly, Deferred: true},
			{Name: nextName, Description: "match omitted", Effect: types.ReadOnly, Deferred: true},
		}

		_, err = search.Call(context.Background(), json.RawMessage(`{"query":"a"}`))
		if err == nil {
			t.Fatal("unmarkable matches returned no error, want a size-limit error")
		}
		if !strings.Contains(err.Error(), "size limit") {
			t.Fatalf("error = %v, want a size-limit error", err)
		}
	})
}

func recomputedWithout(set []string, drop string) []string {
	out := make([]string, 0, len(set))
	for _, n := range set {
		if n != drop {
			out = append(out, n)
		}
	}
	return out
}
