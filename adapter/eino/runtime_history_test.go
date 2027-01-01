package eino

import (
	"context"
	"encoding/base64"
	"iter"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// requestSpy records every provider request that reaches the governed model
// port, so history fidelity is witnessed at the exact seam the eino ADK
// invokes: turnModel.Generate -> call -> assemble -> Model.Generate.
type requestSpy struct {
	profile types.ModelProfile
	mu      sync.Mutex
	reqs    []types.ModelRequest
}

func (m *requestSpy) Profile() types.ModelProfile { return m.profile }

func (m *requestSpy) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	m.mu.Unlock()
	return func(yield func(types.ModelChunk, error) bool) {
		if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil) {
			return
		}
		yield(types.ModelChunk{Finish: types.FinishStop}, nil)
	}
}

func (m *requestSpy) last() types.ModelRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.reqs) == 0 {
		return types.ModelRequest{}
	}
	return m.reqs[len(m.reqs)-1]
}

func fidelityOrigin(kind types.OriginKind, name string, seq int64) types.BlockBase {
	return types.BlockBase{Origin: types.Origin{Kind: kind, Name: name}, Seq: seq}
}

func mustSchemaMessages(t *testing.T, in []types.Message) []*schema.Message {
	t.Helper()
	got, err := toSchemaMessages(in)
	if err != nil {
		t.Fatalf("toSchemaMessages: %v", err)
	}
	return got
}

func ptrString(s string) *string { return &s }

// driveSpyRequest starts the runtime on the given run wiring with the spy as
// the governed model and drives the turn model port once, the call ADK makes
// per turn.
func driveSpyRequest(t *testing.T, run runtime.AgentRun) *requestSpy {
	t.Helper()
	ctx := context.Background()
	spy := &requestSpy{profile: conformanceProfile}
	run.Model = spy
	rt, err := New(ctx, &adk.ChatModelAgent{})
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}
	if _, err := rt.Start(ctx, run); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := (turnModel{rt: rt}).Generate(ctx, nil); err != nil {
		t.Fatalf("generate: %v", err)
	}
	return spy
}

// runHistoryLegs witnesses one working history through the three assembler
// legs: no assembler, a passthrough assembler and a transforming assembler.
func runHistoryLegs(t *testing.T, stored, input, want []types.Message) {
	t.Helper()
	t.Run("default", func(t *testing.T) {
		spy := driveSpyRequest(t, runtime.AgentRun{
			History: stores.History{Messages: stored},
			Input:   input,
		})
		if got := spy.last().Messages; !reflect.DeepEqual(got, want) {
			t.Fatalf("provider request = %+v, want the intact working history %+v", got, want)
		}
	})
	t.Run("passthrough", func(t *testing.T) {
		var captured []types.Message
		spy := driveSpyRequest(t, runtime.AgentRun{
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				captured = in.History
				return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
			},
			History: stores.History{Messages: stored},
			Input:   input,
		})
		if !reflect.DeepEqual(captured, want) {
			t.Fatalf("assembler history = %+v, want the intact working history %+v", captured, want)
		}
		if got := spy.last().Messages; !reflect.DeepEqual(got, want) {
			t.Fatalf("provider request = %+v, want the assembler output %+v", got, want)
		}
	})
	t.Run("transforming", func(t *testing.T) {
		var captured []types.Message
		spy := driveSpyRequest(t, runtime.AgentRun{
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				captured = in.History
				transformed := make([]types.Message, 0, len(in.History)+1)
				transformed = append(transformed, types.Message{
					Role:   types.RoleSystem,
					Blocks: []types.Block{types.Text{Text: "transformed"}},
				})
				if len(in.History) > 0 {
					transformed = append(transformed, in.History[len(in.History)-1:]...)
				}
				return types.ModelRequest{Messages: transformed}, nil
			},
			History: stores.History{Messages: stored},
			Input:   input,
		})
		if !reflect.DeepEqual(captured, want) {
			t.Fatalf("assembler history = %+v, want the intact working history %+v", captured, want)
		}
		transformed := append([]types.Message{{
			Role:   types.RoleSystem,
			Blocks: []types.Block{types.Text{Text: "transformed"}},
		}}, want[len(want)-1])
		if got := spy.last().Messages; !reflect.DeepEqual(got, transformed) {
			t.Fatalf("provider request = %+v, want the transformed request unchanged %+v", got, transformed)
		}
	})
}

// TestRuntimeHistoryFidelity witnesses that provider requests carry the
// working history faithfully: the system role, attachment blocks and a
// tool result beside text all reach the model port unchanged.
func TestRuntimeHistoryFidelity(t *testing.T) {
	input := []types.Message{{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{BlockBase: fidelityOrigin(types.OriginUser, "u1", 9), Text: "go"}},
	}}

	t.Run("messages.eino-runtime-carries-system-role", func(t *testing.T) {
		stored := []types.Message{
			{Role: types.RoleSystem, Blocks: []types.Block{
				types.Text{BlockBase: fidelityOrigin(types.OriginSystem, "gohan", 1), Text: "sys"},
			}},
			{Role: types.RoleUser, Blocks: []types.Block{
				types.Text{BlockBase: fidelityOrigin(types.OriginUser, "u1", 2), Text: "hi"},
			}},
		}
		runHistoryLegs(t, stored, input, slices.Concat(stored, input))
	})

	t.Run("messages.eino-runtime-carries-attachments", func(t *testing.T) {
		stored := []types.Message{{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{BlockBase: fidelityOrigin(types.OriginUser, "u1", 3), MIME: "image/png", Data: []byte{1}},
			types.Audio{BlockBase: fidelityOrigin(types.OriginUser, "u1", 4), MIME: "audio/wav", Data: []byte{2}},
			types.File{BlockBase: fidelityOrigin(types.OriginUser, "u1", 5), Name: "n.txt", MIME: "text/plain", Data: []byte{3}},
		}}}
		runHistoryLegs(t, stored, input, slices.Concat(stored, input))
		schemaMsgs := mustSchemaMessages(t, stored)
		if len(schemaMsgs) != 1 || len(schemaMsgs[0].UserInputMultiContent) != 3 {
			t.Fatalf("schema messages = %+v, want one message carrying three media parts", schemaMsgs)
		}
	})

	t.Run("messages.eino-runtime-keeps-tool-result-with-text", func(t *testing.T) {
		stored := []types.Message{{Role: types.RoleUser, Blocks: []types.Block{
			types.Text{BlockBase: fidelityOrigin(types.OriginUser, "u1", 6), Text: "before"},
			types.ToolResult{
				BlockBase: fidelityOrigin(types.OriginTool, "lookup", 7),
				ID:        "call-1",
				Content:   []types.Block{types.Text{BlockBase: fidelityOrigin(types.OriginTool, "lookup", 8), Text: "res"}},
			},
		}}}
		runHistoryLegs(t, stored, input, slices.Concat(stored, input))
	})
}

func TestToSchemaMessages(t *testing.T) {
	t.Run("multiToolResults", func(t *testing.T) {
		in := []types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{
			types.ToolResult{ID: "call-1", Content: []types.Block{types.Text{Text: "one"}}},
			types.ToolResult{ID: "call-2", Content: []types.Block{types.Text{Text: "two"}}},
		}}}
		got := mustSchemaMessages(t, in)
		want := []*schema.Message{
			{Role: schema.Assistant},
			{Role: schema.Tool, Content: "one", ToolCallID: "call-1"},
			{Role: schema.Tool, Content: "two", ToolCallID: "call-2"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("messages = %+v, want %+v", got, want)
		}
	})

	t.Run("textThenToolResult", func(t *testing.T) {
		in := []types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{
			types.Text{Text: "looking"},
			types.ToolResult{ID: "call-1", Content: []types.Block{types.Text{Text: "res"}}},
		}}}
		got := mustSchemaMessages(t, in)
		want := []*schema.Message{
			{Role: schema.Assistant, Content: "looking"},
			{Role: schema.Tool, Content: "res", ToolCallID: "call-1"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("messages = %+v, want %+v", got, want)
		}
	})

	t.Run("runtime.eino-seed-keeps-empty-turn", func(t *testing.T) {
		t.Run("emptyTextKeepsRoleMessage", func(t *testing.T) {
			in := []types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{
				types.Text{Text: ""},
			}}}
			got := mustSchemaMessages(t, in)
			want := []*schema.Message{{Role: schema.Assistant}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("messages = %+v, want the role message for an empty turn", got)
			}
		})

		t.Run("attachmentOnlyKeepsRoleMessage", func(t *testing.T) {
			in := []types.Message{{Role: types.RoleUser, Blocks: []types.Block{
				types.Image{MIME: "image/png", Data: []byte{1}},
			}}}
			got := mustSchemaMessages(t, in)
			want := []*schema.Message{{Role: schema.User, UserInputMultiContent: []schema.MessageInputPart{{
				Type: schema.ChatMessagePartTypeImageURL,
				Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
					Base64Data: ptrString(base64.StdEncoding.EncodeToString([]byte{1})),
					MIMEType:   "image/png",
				}},
			}}}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("messages = %+v, want the role message carrying the image part", got)
			}
		})
	})

	t.Run("textAfterResultPrecedesResults", func(t *testing.T) {
		in := []types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{
			types.ToolResult{ID: "call-1", Content: []types.Block{types.Text{Text: "one"}}},
			types.Text{Text: "after"},
			types.ToolResult{ID: "call-2", Content: []types.Block{types.Text{Text: "two"}}},
		}}}
		got := mustSchemaMessages(t, in)
		want := []*schema.Message{
			{Role: schema.Assistant, Content: "after"},
			{Role: schema.Tool, Content: "one", ToolCallID: "call-1"},
			{Role: schema.Tool, Content: "two", ToolCallID: "call-2"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("messages = %+v, want %+v", got, want)
		}
	})

	t.Run("toolUseKeepsRoleMessage", func(t *testing.T) {
		in := []types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{
			types.Text{Text: "calling"},
			types.ToolUse{ID: "call-1", Name: "lookup", Args: []byte(`{"q":"go"}`)},
		}}}
		got := mustSchemaMessages(t, in)
		want := []*schema.Message{{
			Role:    schema.Assistant,
			Content: "calling",
			ToolCalls: []schema.ToolCall{{
				ID:       "call-1",
				Function: schema.FunctionCall{Name: "lookup", Arguments: `{"q":"go"}`},
			}},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("messages = %+v, want %+v", got, want)
		}
	})

	t.Run("multimodalPartsMapInOrder", func(t *testing.T) {
		in := []types.Message{
			{Role: types.RoleUser, Blocks: []types.Block{
				types.Text{Text: "before"},
				types.Image{MIME: "image/png", URL: "https://example.invalid/i.png"},
				types.Audio{MIME: "audio/wav", Data: []byte{2}},
				types.File{MIME: "text/plain", Name: "n.txt", Data: []byte{3}},
				types.Text{Text: "after"},
			}},
			{Role: types.RoleAssistant, Blocks: []types.Block{
				types.Text{Text: "see"},
				types.Image{MIME: "image/png", Data: []byte{4}},
				types.Audio{MIME: "audio/wav", Data: []byte{5}},
			}},
		}
		got := mustSchemaMessages(t, in)
		want := []*schema.Message{
			{
				Role: schema.User,
				UserInputMultiContent: []schema.MessageInputPart{
					{Type: schema.ChatMessagePartTypeText, Text: "before"},
					{
						Type: schema.ChatMessagePartTypeImageURL,
						Image: &schema.MessageInputImage{MessagePartCommon: schema.MessagePartCommon{
							URL:      ptrString("https://example.invalid/i.png"),
							MIMEType: "image/png",
						}},
					},
					{
						Type: schema.ChatMessagePartTypeAudioURL,
						Audio: &schema.MessageInputAudio{MessagePartCommon: schema.MessagePartCommon{
							Base64Data: ptrString(base64.StdEncoding.EncodeToString([]byte{2})),
							MIMEType:   "audio/wav",
						}},
					},
					{
						Type: schema.ChatMessagePartTypeFileURL,
						File: &schema.MessageInputFile{
							MessagePartCommon: schema.MessagePartCommon{
								Base64Data: ptrString(base64.StdEncoding.EncodeToString([]byte{3})),
								MIMEType:   "text/plain",
							},
							Name: "n.txt",
						},
					},
					{Type: schema.ChatMessagePartTypeText, Text: "after"},
				},
			},
			{
				Role: schema.Assistant,
				AssistantGenMultiContent: []schema.MessageOutputPart{
					{Type: schema.ChatMessagePartTypeText, Text: "see"},
					{
						Type: schema.ChatMessagePartTypeImageURL,
						Image: &schema.MessageOutputImage{MessagePartCommon: schema.MessagePartCommon{
							Base64Data: ptrString(base64.StdEncoding.EncodeToString([]byte{4})),
							MIMEType:   "image/png",
						}},
					},
					{
						Type: schema.ChatMessagePartTypeAudioURL,
						Audio: &schema.MessageOutputAudio{MessagePartCommon: schema.MessagePartCommon{
							Base64Data: ptrString(base64.StdEncoding.EncodeToString([]byte{5})),
							MIMEType:   "audio/wav",
						}},
					},
				},
			},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("messages = %+v, want %+v", got, want)
		}
	})

	t.Run("toolResultMultimodal", func(t *testing.T) {
		in := []types.Message{{Role: types.RoleUser, Blocks: []types.Block{
			types.ToolResult{ID: "call-1", Content: []types.Block{
				types.Text{Text: "out"},
				types.Image{MIME: "image/png", Data: []byte{1}},
			}},
		}}}
		got := mustSchemaMessages(t, in)
		if len(got) != 2 || got[1].Role != schema.Tool || got[1].ToolCallID != "call-1" {
			t.Fatalf("messages = %+v, want a tool message carrying call-1", got)
		}
		if len(got[1].UserInputMultiContent) != 2 || got[1].Content != "" {
			t.Fatalf("tool message = %+v, want text and image parts in order", got[1])
		}
		if got[1].UserInputMultiContent[0].Type != schema.ChatMessagePartTypeText ||
			got[1].UserInputMultiContent[1].Type != schema.ChatMessagePartTypeImageURL {
			t.Fatalf("tool parts = %+v, want text then image", got[1].UserInputMultiContent)
		}
	})

	t.Run("unsupportedBlocksRefuseExplicitly", func(t *testing.T) {
		cases := []struct {
			name  string
			block types.Block
			want  string
		}{
			{name: "document", block: types.Document{Source: "x"}, want: "types.Document"},
			{name: "cache-break", block: types.CacheBreak{}, want: "types.CacheBreak"},
			{name: "raw", block: types.Raw{}, want: "types.Raw"},
			{name: "compaction", block: types.Compaction{}, want: "types.Compaction"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := toSchemaMessages([]types.Message{{Role: types.RoleUser, Blocks: []types.Block{tc.block}}})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("toSchemaMessages = %v, want explicit refusal naming %s", err, tc.want)
				}
			})
		}
		t.Run("nested tool result", func(t *testing.T) {
			_, err := toSchemaMessages([]types.Message{{Role: types.RoleUser, Blocks: []types.Block{
				types.ToolResult{ID: "call-1", Content: []types.Block{types.Document{Source: "x"}}},
			}}})
			if err == nil || !strings.Contains(err.Error(), "types.Document") {
				t.Fatalf("toSchemaMessages = %v, want explicit refusal naming the nested document", err)
			}
		})
		t.Run("assistant file", func(t *testing.T) {
			_, err := toSchemaMessages([]types.Message{{Role: types.RoleAssistant, Blocks: []types.Block{
				types.File{Name: "n.txt"},
			}}})
			if err == nil || !strings.Contains(err.Error(), "assistant file") {
				t.Fatalf("toSchemaMessages = %v, want refusal for an assistant file output", err)
			}
		})
	})
}

func TestFoldCall(t *testing.T) {
	t.Run("tool-use-block-identity", func(t *testing.T) {
		var calls []types.ToolUse
		calls = foldCall(calls, types.ToolUse{ID: "c1", Name: "swap", Args: []byte(`{"a":`)})
		calls = foldCall(calls, types.ToolUse{ID: "c1", Name: "swap", Args: []byte(`{"a":1}`)})
		calls = foldCall(calls, types.ToolUse{ID: "c2", Name: "swap"})
		if len(calls) != 2 {
			t.Fatalf("calls = %d, want one entry per call id", len(calls))
		}
		if calls[0].ID != "c1" || string(calls[0].Args) != `{"a":1}` {
			t.Errorf("calls[0] = %s(%s), want the complete c1 call", calls[0].ID, calls[0].Args)
		}
		if calls[1].ID != "c2" {
			t.Errorf("calls[1] = %s, want c2", calls[1].ID)
		}
	})
}
