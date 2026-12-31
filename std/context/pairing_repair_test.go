package context

import (
	"context"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestTruncatePairRepair(t *testing.T) {
	t.Run("completed tool turn drops as unit", func(t *testing.T) {
		anchor := textTurn(10)
		last := textTurn(10)
		tool := []types.Message{
			{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go"}}},
			{Role: types.RoleAssistant, Blocks: []types.Block{types.ToolUse{ID: "t1", Name: "search"}}},
			{Role: types.RoleUser, Blocks: []types.Block{types.ToolResult{ID: "t1", Outcome: types.Succeeded}}},
		}
		h := history(anchor, tool, last)
		out, err := NewTruncate(WithTruncateEstimator(textEstimator{})).Project(context.Background(), h, profile(90))
		if err != nil {
			t.Fatal(err)
		}
		want := history(anchor, last)
		if len(out.Messages) != len(want.Messages) {
			t.Fatalf("kept %d messages; want the anchor and newest turn (%d)", len(out.Messages), len(want.Messages))
		}
		for _, m := range out.Messages {
			for _, b := range m.Blocks {
				switch b.(type) {
				case types.ToolUse, types.ToolResult:
					t.Fatalf("dropped turn left a %T block behind", b)
				}
			}
		}
	})

	t.Run("mismatched pair ids stay", func(t *testing.T) {
		anchor := textTurn(10)
		last := textTurn(10)
		mismatch := []types.Message{
			{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go"}}},
			{Role: types.RoleAssistant, Blocks: []types.Block{
				types.ToolUse{ID: "t1", Name: "search"},
				types.ToolUse{ID: "t2", Name: "search"},
			}},
			{Role: types.RoleUser, Blocks: []types.Block{
				types.ToolResult{ID: "t1", Outcome: types.Succeeded},
				types.ToolResult{ID: "t3", Outcome: types.Succeeded},
			}},
		}
		h := history(anchor, mismatch, last)
		out, err := NewTruncate(WithTruncateEstimator(textEstimator{})).Project(context.Background(), h, profile(90))
		if err != nil {
			t.Fatal(err)
		}
		uses := map[string]bool{}
		results := map[string]bool{}
		for _, m := range out.Messages {
			for _, b := range m.Blocks {
				switch v := b.(type) {
				case types.ToolUse:
					uses[v.ID] = true
				case types.ToolResult:
					results[v.ID] = true
				}
			}
		}
		for _, id := range []string{"t1", "t2"} {
			if !uses[id] {
				t.Fatalf("ToolUse %s dropped from mismatched pair turn", id)
			}
		}
		for _, id := range []string{"t1", "t3"} {
			if !results[id] {
				t.Fatalf("ToolResult %s dropped from mismatched pair turn", id)
			}
		}
	})
}

func TestSummarizePairRepair(t *testing.T) {
	t.Run("opaque compaction does not cover raw history", func(t *testing.T) {
		h := compactHistory(textTurn(10), textTurn(10))
		h.Messages = append(h.Messages, types.Message{
			Role: types.RoleSystem,
			Blocks: []types.Block{types.Compaction{
				Kind:       types.CompactionOpaque,
				CoversUpTo: 4,
				Summary:    []types.Block{types.Text{Text: "opaque summary"}},
				Opaque:     types.Raw{Provider: "m", Value: "opaque"},
				Model:      "m",
			}},
		})
		h.Messages = append(h.Messages, textTurn(10)...)
		h.Version = int64(len(h.Messages))

		src := &summarizingSource{}
		c, err := NewSummarize(WithSummarizeSource(src.summarize)).Compact(context.Background(), h, profile(200))
		if err != nil {
			t.Fatal(err)
		}
		if src.calls != 1 {
			t.Fatalf("source called %d times, want once", src.calls)
		}
		if len(src.got.Messages) != 6 {
			t.Fatalf("source received %d messages, want all 6 raw messages", len(src.got.Messages))
		}
		if c.CoversUpTo != h.Version {
			t.Fatalf("CoversUpTo = %d, want %d", c.CoversUpTo, h.Version)
		}
		if len(c.Summary) != 6 {
			t.Fatalf("summary holds %d blocks, want the 6 source blocks", len(c.Summary))
		}
		for _, b := range c.Summary {
			if txt, ok := b.(types.Text); ok && txt.Text == "opaque summary" {
				t.Fatal("opaque compaction summary entered the text summary")
			}
		}
	})

	t.Run("equal boundary prefers latest summary", func(t *testing.T) {
		h := compactHistory(textTurn(10), textTurn(10))
		h.Messages = append(h.Messages,
			types.Message{Role: types.RoleSystem, Blocks: []types.Block{types.Compaction{
				Kind:       types.CompactionText,
				CoversUpTo: 2,
				Summary:    []types.Block{types.Text{Text: "first"}},
			}}},
			types.Message{Role: types.RoleSystem, Blocks: []types.Block{types.Compaction{
				Kind:       types.CompactionText,
				CoversUpTo: 2,
				Summary:    []types.Block{types.Text{Text: "second"}},
			}}},
		)
		h.Messages = append(h.Messages, textTurn(10)...)
		h.Version = int64(len(h.Messages))

		src := &summarizingSource{}
		c, err := NewSummarize(WithSummarizeSource(src.summarize)).Compact(context.Background(), h, profile(200))
		if err != nil {
			t.Fatal(err)
		}
		if len(src.got.Messages) != 4 {
			t.Fatalf("source received %d messages, want the 4 newly covered ones", len(src.got.Messages))
		}
		if len(c.Summary) != 5 {
			t.Fatalf("summary holds %d blocks, want prior plus 4 source blocks", len(c.Summary))
		}
		first, ok := c.Summary[0].(types.Text)
		if !ok || first.Text != "second" {
			t.Fatalf("carried prior summary = %v, want the latest block at the same boundary", c.Summary[0])
		}
	})

	t.Run("keep recent cut moves to pair boundary", func(t *testing.T) {
		h := compactHistory(
			[]types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "u"}}}},
			[]types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: "a"}}}},
			[]types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{types.ToolUse{ID: "t1", Name: "search"}}}},
			[]types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.ToolResult{ID: "t1", Outcome: types.Succeeded}}}},
		)
		src := &summarizingSource{}
		s := NewSummarize(WithSummarizeSource(src.summarize),
			WithSummarizePolicySource(m4Policy{p: SummarizePolicy{KeepRecent: 1}}))
		c, err := s.Compact(context.Background(), h, profile(200))
		if err != nil {
			t.Fatal(err)
		}
		if len(src.got.Messages) != 2 {
			t.Fatalf("source received %d messages, want the 2-message prefix before the pair", len(src.got.Messages))
		}
		for _, m := range src.got.Messages {
			for _, b := range m.Blocks {
				switch b.(type) {
				case types.ToolUse, types.ToolResult:
					t.Fatalf("source received a split %T block", b)
				}
			}
		}
		if len(c.Summary) != 4 {
			t.Fatalf("summary holds %d blocks, want 2 source blocks plus the retained pair", len(c.Summary))
		}
		if _, ok := c.Summary[2].(types.ToolUse); !ok {
			t.Fatalf("summary block 2 = %T, want the retained ToolUse", c.Summary[2])
		}
		if _, ok := c.Summary[3].(types.ToolResult); !ok {
			t.Fatalf("summary block 3 = %T, want the retained ToolResult", c.Summary[3])
		}
	})
}

func TestClearToolResultsRepair(t *testing.T) {
	t.Run("unmatched result stays intact", func(t *testing.T) {
		in := toolHistory("t1", "t2", "t3", "t4")
		orphanContent := strings.Repeat("x", 100)
		in.Messages = append(in.Messages, types.Message{
			Role: types.RoleUser,
			Blocks: []types.Block{types.ToolResult{
				ID:      "orphan",
				Outcome: types.Succeeded,
				Content: []types.Block{types.Text{Text: orphanContent}},
			}},
		})
		out, err := clearProjection(2, 100).Project(context.Background(), in, profile(10_000))
		if err != nil {
			t.Fatal(err)
		}
		cleared := 0
		for _, r := range resultBlocks(out) {
			switch r.ID {
			case "orphan":
				if isPlaceholder(r) {
					t.Fatal("unmatched ToolResult was cleared")
				}
				txt, ok := r.Content[0].(types.Text)
				if !ok || txt.Text != orphanContent {
					t.Fatal("unmatched ToolResult content changed")
				}
			default:
				if isPlaceholder(r) {
					cleared++
				}
			}
		}
		if cleared != 2 {
			t.Fatalf("cleared %d matched results, want 2", cleared)
		}
	})

	t.Run("excluded result outside window stays", func(t *testing.T) {
		in := stores.History{Version: 7}
		in.Messages = append(in.Messages, namedToolTurn("n1", "notes_read", 100)...)
		in.Messages = append(in.Messages, toolHistory("t1", "t2", "t3").Messages...)
		out, err := clearProjection(2, 50).Project(context.Background(), in, profile(10_000))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resultBlocks(out) {
			if r.ID == "n1" && isPlaceholder(r) {
				t.Fatal("excluded result outside the retained window was cleared")
			}
		}
	})

	t.Run("explicitly excluded result outside window stays", func(t *testing.T) {
		in := stores.History{Version: 7}
		in.Messages = append(in.Messages, namedToolTurn("e1", "custom", 100)...)
		in.Messages = append(in.Messages, toolHistory("t1", "t2", "t3").Messages...)
		c := clearProjection(2, 50, func(c *ClearToolResults) { c.Exclude = []string{"custom"} })
		out, err := c.Project(context.Background(), in, profile(10_000))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range resultBlocks(out) {
			if r.ID == "e1" && isPlaceholder(r) {
				t.Fatal("explicitly excluded result outside the retained window was cleared")
			}
		}
	})
}
