package outputs

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestReadOutput(t *testing.T) {
	t.Run("working-state.output-paging", func(t *testing.T) {
		ctx := context.Background()
		store := stores.NewMemoryOutputs()
		tool, err := NewReadOutput(store)
		if err != nil {
			t.Fatalf("build read_output: %v", err)
		}

		head := "head-excerpt"
		tail := strings.Repeat("x", 4096)
		ref, err := store.Put(ctx, types.RunInfo{SessionID: "s1"}, []types.Block{
			types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginTool}}, Text: head + tail},
		})
		if err != nil {
			t.Fatalf("put: %v", err)
		}

		res, err := tool.Call(ctx, json.RawMessage(`{"ref":"`+ref+`"}`))
		if err != nil {
			t.Fatalf("call without range: %v", err)
		}
		if res.Outcome != types.Succeeded {
			t.Fatalf("outcome = %v, want Succeeded", res.Outcome)
		}
		if got := textOf(t, res); got != head+tail {
			t.Fatalf("full read returned %d bytes, want the whole content", len(got))
		}

		res, err = tool.Call(ctx, json.RawMessage(fmt.Sprintf(
			`{"ref":%q,"range":{"offset":%d,"limit":16}}`, ref, len(head))))
		if err != nil {
			t.Fatalf("call with range: %v", err)
		}
		if got := textOf(t, res); got != tail[:16] {
			t.Fatalf("ranged read returned %q, want the requested slice", got)
		}

		res, err = tool.Call(ctx, json.RawMessage(`{"ref":"unknown-ref"}`))
		if err == nil {
			t.Fatal("unknown ref: want an error the call path renders as a failure")
		}
		if !strings.Contains(err.Error(), "read_output: ") {
			t.Fatalf("unknown ref error = %v, want read_output wrapping", err)
		}

		spec := tool.Spec()
		if spec.Name != "read_output" {
			t.Fatalf("spec name = %q, want read_output", spec.Name)
		}
		if spec.Effect != types.ReadOnly || spec.Risk != types.RiskLow {
			t.Fatalf("spec effect/risk = %v/%v, want ReadOnly/RiskLow", spec.Effect, spec.Risk)
		}
		if spec.MaxOutput != DefaultMaxOutput {
			t.Fatalf("spec MaxOutput = %d, want %d", spec.MaxOutput, DefaultMaxOutput)
		}
		if spec.Timeout != 10*time.Second {
			t.Fatalf("spec Timeout = %v, want 10s", spec.Timeout)
		}
		if len(spec.Schema) == 0 {
			t.Fatal("spec schema is empty, want derived JSON schema")
		}

		if _, err := tool.Call(ctx, json.RawMessage(`{"ref":123}`)); err == nil {
			t.Fatal("malformed argument: want gohan: tool arguments error")
		} else if !strings.Contains(err.Error(), "gohan: tool arguments: ") {
			t.Fatalf("malformed argument error = %v, want gohan: tool arguments wrapping", err)
		}

		// Negative offset clamps to zero.
		res, err = tool.Call(ctx, json.RawMessage(fmt.Sprintf(
			`{"ref":%q,"range":{"offset":-8,"limit":4}}`, ref)))
		if err != nil {
			t.Fatalf("call with negative offset: %v", err)
		}
		if got := textOf(t, res); got != (head + tail)[:4] {
			t.Fatalf("negative-offset read returned %q, want the first 4 bytes", got)
		}

		// Offset past the end clamps to the end; zero limit reads to the end.
		res, err = tool.Call(ctx, json.RawMessage(fmt.Sprintf(
			`{"ref":%q,"range":{"offset":999999,"limit":0}}`, ref)))
		if err != nil {
			t.Fatalf("call with overflow offset: %v", err)
		}
		if got := textOf(t, res); got != "" {
			t.Fatalf("overflow-offset read returned %d bytes, want empty", len(got))
		}
	})
}

func TestReadOutputRangeOverflow(t *testing.T) {
	ctx := context.Background()
	store := stores.NewMemoryOutputs()
	tool, err := NewReadOutput(store)
	if err != nil {
		t.Fatalf("build read_output: %v", err)
	}
	head := "head-"
	tail := "tail"
	ref := putOutputText(t, store, head+tail)

	res, err := tool.Call(ctx, json.RawMessage(fmt.Sprintf(
		`{"ref":%q,"range":{"offset":%d,"limit":%d}}`, ref, len(head), int64(1<<63-1))))
	if err != nil {
		t.Fatalf("call with max limit: %v", err)
	}
	if got := textOf(t, res); got != tail {
		t.Fatalf("overflow-limit read returned %q, want %q", got, tail)
	}
}

func TestReadOutputPageCap(t *testing.T) {
	ctx := context.Background()
	store := stores.NewMemoryOutputs()
	content := strings.Repeat("a", DefaultMaxOutput) + "tail"
	ref := putOutputText(t, store, content)
	tool, err := NewReadOutput(store)
	if err != nil {
		t.Fatalf("build read_output: %v", err)
	}

	res, err := tool.Call(ctx, json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
	if err != nil {
		t.Fatalf("call without range: %v", err)
	}
	if got := textOf(t, res); got != content[:DefaultMaxOutput] {
		t.Fatalf("unranged read returned %d bytes, want %d", len(got), DefaultMaxOutput)
	}

	res, err = tool.Call(ctx, json.RawMessage(fmt.Sprintf(
		`{"ref":%q,"range":{"offset":1,"limit":%d}}`, ref, DefaultMaxOutput+100)))
	if err != nil {
		t.Fatalf("call with oversized limit: %v", err)
	}
	if got := textOf(t, res); got != content[1:1+DefaultMaxOutput] {
		t.Fatalf("ranged read returned %d bytes, want %d", len(got), DefaultMaxOutput)
	}

	zeroCap := &readOutputTool{
		store: store,
		spec:  types.ToolSpec{Timeout: 10 * time.Second},
	}
	res, err = zeroCap.Call(ctx, json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
	if err != nil {
		t.Fatalf("call with zero MaxOutput: %v", err)
	}
	if got := textOf(t, res); got != content[:DefaultMaxOutput] {
		t.Fatalf("zero-cap read returned %d bytes, want %d", len(got), DefaultMaxOutput)
	}
}

func TestReadOutputPageUTF8Boundary(t *testing.T) {
	ctx := context.Background()
	store := stores.NewMemoryOutputs()
	prefix := strings.Repeat("a", DefaultMaxOutput-1)
	ref := putOutputText(t, store, prefix+"é")
	tool, err := NewReadOutput(store)
	if err != nil {
		t.Fatalf("build read_output: %v", err)
	}

	res, err := tool.Call(ctx, json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	first := textOf(t, res)
	if first != prefix {
		t.Fatalf("UTF-8 capped read returned %d bytes, want %d", len(first), len(prefix))
	}

	res, err = tool.Call(ctx, json.RawMessage(fmt.Sprintf(
		`{"ref":%q,"range":{"offset":%d,"limit":%d}}`, ref, len(first), DefaultMaxOutput)))
	if err != nil {
		t.Fatalf("next page call: %v", err)
	}
	if got, want := first+textOf(t, res), prefix+"é"; got != want {
		t.Fatalf("UTF-8 paged read reconstructed %q, want %q", got, want)
	}
}

func TestReadOutputPageSecretMarker(t *testing.T) {
	ctx := context.Background()
	store := stores.NewMemoryOutputs()
	const marker = "<gohan:secret:"
	token := marker + strings.Repeat("a", 24) + ">"
	prefix := strings.Repeat("x", DefaultMaxOutput-len(marker)-4)
	content := prefix + token + " tail"
	ref := putOutputText(t, store, content)
	tool, err := NewReadOutput(store)
	if err != nil {
		t.Fatalf("build read_output: %v", err)
	}

	res, err := tool.Call(ctx, json.RawMessage(fmt.Sprintf(`{"ref":%q}`, ref)))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	first := textOf(t, res)
	if first != prefix {
		t.Fatalf("marker capped read returned %d bytes, want %d", len(first), len(prefix))
	}

	res, err = tool.Call(ctx, json.RawMessage(fmt.Sprintf(
		`{"ref":%q,"range":{"offset":%d,"limit":%d}}`, ref, len(first), DefaultMaxOutput)))
	if err != nil {
		t.Fatalf("next page call: %v", err)
	}
	if got := first + textOf(t, res); got != content {
		t.Fatalf("marker paged read reconstructed %q, want %q", got, content)
	}
}

func TestReadOutputRangeStartRune(t *testing.T) {
	ctx := context.Background()
	store := stores.NewMemoryOutputs()
	ref := putOutputText(t, store, "abécd")
	tool, err := NewReadOutput(store)
	if err != nil {
		t.Fatalf("build read_output: %v", err)
	}

	cases := []struct {
		name          string
		offset, limit int64
		want          string
	}{
		{name: "aligns to next rune", offset: 3, limit: 3, want: "cd"},
		{name: "short interval inside rune", offset: 3, limit: 1, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tool.Call(ctx, json.RawMessage(fmt.Sprintf(
				`{"ref":%q,"range":{"offset":%d,"limit":%d}}`, ref, tc.offset, tc.limit)))
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if got := textOf(t, res); got != tc.want {
				t.Fatalf("rune-offset read returned %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadOutputRangeStartMarker(t *testing.T) {
	ctx := context.Background()
	store := stores.NewMemoryOutputs()
	const marker = "<gohan:secret:"
	token := marker + strings.Repeat("a", 24) + ">"
	prefix := "head-"
	tail := " tail"
	content := prefix + token + tail
	ref := putOutputText(t, store, content)
	tool, err := NewReadOutput(store)
	if err != nil {
		t.Fatalf("build read_output: %v", err)
	}
	inside := int64(len(prefix) + len(marker) + 4)

	cases := []struct {
		name          string
		offset, limit int64
		want          string
	}{
		{name: "skips to token end", offset: inside, limit: int64(len(content)) - inside, want: tail},
		{name: "interval ends inside token", offset: inside, limit: 2, want: ""},
		{name: "closing bracket ends interval", offset: inside, limit: int64(len(prefix+token)) - inside, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := tool.Call(ctx, json.RawMessage(fmt.Sprintf(
				`{"ref":%q,"range":{"offset":%d,"limit":%d}}`, ref, tc.offset, tc.limit)))
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if got := textOf(t, res); got != tc.want {
				t.Fatalf("marker-offset read returned %q, want %q", got, tc.want)
			}
		})
	}
}

func putOutputText(t *testing.T, store stores.OutputStore, text string) string {
	t.Helper()
	ref, err := store.Put(context.Background(), types.RunInfo{SessionID: "s1"}, []types.Block{
		types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginTool}}, Text: text},
	})
	if err != nil {
		t.Fatalf("put output: %v", err)
	}
	return ref
}

func textOf(t *testing.T, res types.ToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("content has %d blocks, want one Text block", len(res.Content))
	}
	txt, ok := res.Content[0].(types.Text)
	if !ok {
		t.Fatalf("block is %T, want types.Text", res.Content[0])
	}
	return txt.Text
}
