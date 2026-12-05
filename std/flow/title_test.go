package flow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func assertTitleFlow(_ gohan.Flow[[]types.Block, string]) {}

func TestTitleRecipe(t *testing.T) {
	m := newConstrainedTextModel("cheap", `"Refund Policy Questions"`)
	s := recipeStack(t, chains.PromptSet{}, m)
	f := Title(s, "cheap")
	assertTitleFlow(f)
	got, err := f.Invoke(gohanctx(), []types.Block{types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}},
		Text:      "how do refunds work?",
	}})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if got != "Refund Policy Questions" {
		t.Fatalf("title = %q, want the decoded string", got)
	}
	if len(m.requests) != 1 {
		t.Fatalf("model calls = %d, want 1", len(m.requests))
	}
	req := m.requests[0]
	if len(req.Tools) != 0 {
		t.Errorf("tools = %v, want none offered", req.Tools)
	}
	if !json.Valid(req.Options.ResponseSchema) {
		t.Errorf("request schema = %q, want a valid response schema", req.Options.ResponseSchema)
	}
	var instruction string
	var systemBlocks int
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			txt, ok := b.(types.Text)
			if !ok || txt.BlockOrigin().Kind != types.OriginSystem {
				continue
			}
			systemBlocks++
			instruction += " " + txt.Text
		}
	}
	if systemBlocks == 0 {
		t.Fatalf("assembled request carries no system instruction, want the title instruction")
	}
	if !strings.Contains(instruction, "six words") {
		t.Fatalf("title instruction %q, want it to ask for at most six words", instruction)
	}

	m2 := newConstrainedTextModel("cheap", `"one two three four five six seven eight"`)
	got, err = Title(recipeStack(t, chains.PromptSet{}, m2), "cheap").Invoke(gohanctx(), []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "long"},
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if got != "one two three four five six" {
		t.Fatalf("title = %q, want the first six words", got)
	}
}

func TestTitleUnconstrainedMode(t *testing.T) {
	m := newTextModel("cheap", `"Refund Questions"`)
	f := Title(recipeStack(t, chains.PromptSet{}, m), "cheap")
	got, err := f.Invoke(gohanctx(), []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"},
	})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if got != "Refund Questions" {
		t.Fatalf("title = %q, want the decoded string", got)
	}
	if len(m.requests) != 1 {
		t.Fatalf("model calls = %d, want 1", len(m.requests))
	}
	req := m.requests[0]
	if len(req.Tools) != 0 {
		t.Errorf("tools = %v, want an unconstrained title to never offer a tool", req.Tools)
	}
	if len(req.Options.ResponseSchema) != 0 {
		t.Errorf("request schema = %q, want no schema for the plain text request", req.Options.ResponseSchema)
	}
}

func TestTitleRefusalAsJSON(t *testing.T) {
	m := newConstrainedTextModel("cheap", `"  I can't assist with that.  "`)
	rec := newMetricRecorder()
	f := Title(recipeStack(t, chains.PromptSet{}, m), "cheap")
	_, err := f.Invoke(types.WithTelemetry(gohanctx(), rec), []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"},
	})
	var me *types.ModelError
	if !errors.As(err, &me) || me.Class != types.ClassContentPolicy {
		t.Fatalf("err = %v, want a ContentPolicy model error for the classified refusal", err)
	}
	if m.calls != 1 {
		t.Errorf("model calls = %d, want the classified refusal to end the call without a repair", m.calls)
	}
	if got := rec.counts[metricRefusalAsJSON]; got != 1 {
		t.Errorf("%s = %d, want exactly one increment per invocation", metricRefusalAsJSON, got)
	}
	attrs := rec.attrs[metricRefusalAsJSON]
	if len(attrs) != 1 || attrs[0].Key != types.KeyModelProfile || attrs[0].Value != "cheap" {
		t.Errorf("metric attrs = %v, want the profile named once", attrs)
	}
}

func TestTitleFinishRefusal(t *testing.T) {
	m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
	m.profile.Caps.Constrained = true
	m.streams = [][]streamItem{{
		{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: `"Refund Policy Questions"`}},
		{chunk: types.ModelChunk{Finish: types.FinishRefusal}},
	}}
	f := Title(recipeStack(t, chains.PromptSet{}, m), "cheap")
	_, err := f.Invoke(gohanctx(), []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"},
	})
	var me *types.ModelError
	if !errors.As(err, &me) || me.Class != types.ClassContentPolicy {
		t.Fatalf("err = %v, want a ContentPolicy model error for the refusal finish", err)
	}
	if m.calls != 1 {
		t.Fatalf("model calls = %d, want the refusal to end the attempt without a repair", m.calls)
	}
}

func TestTitleInstructionFromPromptSet(t *testing.T) {
	m := newConstrainedTextModel("cheap", `"T"`)
	s := recipeStack(t, chains.PromptSet{TitleInstruction: "custom title ask"}, m)
	if _, err := Title(s, "cheap").Invoke(gohanctx(), []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"},
	}); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if len(m.requests) != 1 {
		t.Fatalf("model calls = %d, want 1", len(m.requests))
	}
	var instruction string
	for _, msg := range m.requests[0].Messages {
		for _, b := range msg.Blocks {
			if txt, ok := b.(types.Text); ok && txt.BlockOrigin().Kind == types.OriginSystem {
				instruction += txt.Text
			}
		}
	}
	if instruction != "custom title ask" {
		t.Fatalf("instruction = %q, want the PromptSet's TitleInstruction", instruction)
	}
}

func TestTitleHookAutomaticCall(t *testing.T) {
	m := newTextModel("cheap", `not json at all`)
	s := recipeStack(t, chains.PromptSet{TitleInstruction: "ask for a title"}, m)
	_, generate := TitleHook(s, "cheap", map[string]types.ModelProfile{"cheap": {Name: "cheap"}})
	if generate == nil {
		t.Fatal("hook bound no generator for a configured profile")
	}
	_, err := generate(gohanctx(), []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Text: "hello"},
	})
	if err == nil {
		t.Fatal("malformed JSON decoded without error, want the single decode to fail")
	}
	if len(m.requests) != 1 {
		t.Fatalf("model calls = %d, want exactly one with no repair", len(m.requests))
	}
	req := m.requests[0]
	if len(req.Tools) != 0 {
		t.Errorf("tools = %v, want none on the automatic call", req.Tools)
	}
	if len(req.Options.ResponseSchema) != 0 {
		t.Errorf("request schema = %q, want none on the automatic call", req.Options.ResponseSchema)
	}
	if req.Metadata.CostTags.Feature != "title" {
		t.Errorf("cost tag = %q, want title on the request", req.Metadata.CostTags.Feature)
	}
	var instruction string
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			if txt, ok := b.(types.Text); ok && txt.BlockOrigin().Kind == types.OriginSystem {
				instruction += txt.Text
			}
		}
	}
	if instruction != "ask for a title" {
		t.Fatalf("instruction = %q, want the PromptSet value the manifest hashes", instruction)
	}
}

func TestTitleHookAutomaticTitle(t *testing.T) {
	m := newTextModel("cheap", `"  Quarterly Refund Questions  "`)
	s := recipeStack(t, chains.PromptSet{}, m)
	_, generate := TitleHook(s, "cheap", map[string]types.ModelProfile{"cheap": {Name: "cheap"}})
	got, err := generate(gohanctx(), nil)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if got != "Quarterly Refund Questions" {
		t.Fatalf("title = %q, want the decoded, clipped string", got)
	}
}

func TestTitleProfileRule(t *testing.T) {
	profiles := map[string]types.ModelProfile{
		"beta":  {Name: "beta", Pricing: types.Pricing{Input: 1, Output: 2}},
		"alpha": {Name: "alpha", Pricing: types.Pricing{Input: 2, Output: 1}},
		"gold":  {Name: "gold", Pricing: types.Pricing{Input: 3, Output: 3}},
	}
	if got := TitleProfile(profiles, ""); got != "alpha" {
		t.Fatalf("price tie resolved to %q, want the lexicographically smaller alpha", got)
	}
	if got := TitleProfile(profiles, "gold"); got != "gold" {
		t.Fatalf("explicit request resolved to %q, want gold to win", got)
	}
	if got := TitleProfile(profiles, "absent"); got != "absent" {
		t.Fatalf("unknown explicit request resolved to %q, want absent to win without failing", got)
	}
	if got := TitleProfile(nil, ""); got != "" {
		t.Fatalf("no candidates resolved to %q, want empty", got)
	}
}

func TestTitleHookResolution(t *testing.T) {
	s := recipeStack(t, chains.PromptSet{}, newTextModel("small", `"a"`), newTextModel("big", `"b"`))
	profiles := map[string]types.ModelProfile{
		"big":   {Name: "big", Pricing: types.Pricing{Input: 2}},
		"small": {Name: "small", Pricing: types.Pricing{Input: 1}},
	}
	profile, generate := TitleHook(s, "", profiles)
	if profile != "small" || generate == nil {
		t.Fatalf("hook = (%q, %v), want the cheapest profile with a bound generator", profile, generate)
	}
	profile, generate = TitleHook(s, "", nil)
	if profile != "" || generate != nil {
		t.Fatalf("hook without candidates = (%q, %v), want nil", profile, generate)
	}
	profile, _ = TitleHook(s, "big", profiles)
	if profile != "big" {
		t.Fatalf("hook with explicit request = %q, want big to win", profile)
	}
}
