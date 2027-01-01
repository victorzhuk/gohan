package notes

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/redact"
)

type notesRedactor struct{}

func (notesRedactor) Redact(_ context.Context, blocks []types.Block, _ types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	out := append([]types.Block(nil), blocks...)
	entries := make(map[string]types.Entity)
	for i, block := range out {
		text, ok := block.(types.Text)
		if !ok {
			continue
		}
		if strings.Contains(text.Text, "anna@example.com") {
			text.Text = strings.ReplaceAll(text.Text, "anna@example.com", "[email:1]")
			out[i] = text
			entries["[email:1]"] = types.Entity{Kind: types.EntityEmail, Value: "anna@example.com"}
		}
	}
	return out, types.RedactionMap{Entries: entries}, nil
}

func (notesRedactor) Rehydrate(_ context.Context, blocks []types.Block, _ types.RedactionMap) ([]types.Block, error) {
	return blocks, nil
}

func TestNotesWriteRedactsBeforeStore(t *testing.T) {
	store := &stores.MemoryNotes{}
	maps := stores.NewMemoryRedactionMaps()
	n, err := New(store, WithRedaction(notesRedactor{}, types.RedactionPolicy{Detectors: []types.Detector{notesDetector{}}}, maps))
	if err != nil {
		t.Fatal(err)
	}
	info := runInfo("redacted-session")
	ctx := types.WithRunInfo(context.Background(), info)
	args, err := json.Marshal(writeArgs{Notes: "Contact anna@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Call(ctx, args); err != nil {
		t.Fatal(err)
	}
	got, _, err := store.Read(ctx, sessionKey(info))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "anna@example.com") {
		t.Fatalf("stored notes contain raw entity: %q", got)
	}
	if !strings.Contains(got, "[email:1]") {
		t.Fatalf("stored notes = %q, want pseudonym", got)
	}
	if _, err := maps.Get(ctx, "acme", "redacted-session"); err != nil {
		t.Fatalf("redaction map: %v", err)
	}
}

type notesDetector struct{}

func (notesDetector) Detect(context.Context, []types.Block) ([]types.Span, error) { return nil, nil }

func TestNotesWriteRedactsWithEmptyDetectors(t *testing.T) {
	store := &stores.MemoryNotes{}
	maps := stores.NewMemoryRedactionMaps()
	n, err := New(store, WithRedaction(notesRedactor{}, types.RedactionPolicy{}, maps))
	if err != nil {
		t.Fatal(err)
	}
	info := runInfo("empty-detectors")
	ctx := types.WithRunInfo(context.Background(), info)
	args, err := json.Marshal(writeArgs{Notes: "Contact anna@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := n.Call(ctx, args); err != nil {
		t.Fatal(err)
	}
	got, _, err := store.Read(ctx, sessionKey(info))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "anna@example.com") {
		t.Fatalf("stored notes contain raw entity: %q", got)
	}
	if !strings.Contains(got, "[email:1]") {
		t.Fatalf("stored notes = %q, want pseudonym", got)
	}
}

func TestMemoryWriteRedaction(t *testing.T) {
	store := stores.NewMemoryNotes()
	maps := stores.NewMemoryRedactionMaps()
	write, read, err := Memory(store, stores.MemoryPolicy{}, WithRedaction(notesRedactor{}, types.RedactionPolicy{}, maps))
	if err != nil {
		t.Fatal(err)
	}
	info := runInfo("memory-redacted")
	ctx := types.WithRunInfo(context.Background(), info)
	res, err := write.Call(ctx, json.RawMessage(`{"id":"contact","value":{"email":"anna@example.com"}}`))
	if err != nil {
		t.Fatalf("memory_write: %v", err)
	}
	if res.Outcome != types.Succeeded {
		t.Fatalf("memory_write outcome = %d, want succeeded", res.Outcome)
	}
	res, err = read.Call(ctx, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("memory_read: %v", err)
	}
	text := memoryReadText(t, res)
	if strings.Contains(text, "anna@example.com") {
		t.Fatalf("recalled memory contains raw entity: %q", text)
	}
	if !strings.Contains(text, "[email:1]") {
		t.Fatalf("recalled memory = %q, want pseudonym", text)
	}
	if _, err := maps.Get(ctx, "acme", "memory-redacted"); err != nil {
		t.Fatalf("redaction map: %v", err)
	}
}

func builtinNotesRedactor() *redact.Redactor {
	return redact.New(redact.KeyFunc(func(context.Context, string) ([]byte, error) {
		return []byte("fixed-key"), nil
	}))
}

func TestMemoryWriteRedactsIDAndKeepsJSONValid(t *testing.T) {
	t.Run("redacts persisted id", func(t *testing.T) {
		store := stores.NewMemoryNotes()
		maps := stores.NewMemoryRedactionMaps()
		write, _, err := Memory(store, stores.MemoryPolicy{}, WithRedaction(builtinNotesRedactor(), types.RedactionPolicy{}, maps))
		if err != nil {
			t.Fatal(err)
		}
		info := runInfo("memory-id-redacted")
		ctx := types.WithRunInfo(context.Background(), info)
		res, err := write.Call(ctx, json.RawMessage(`{"id":"contact anna@example.com","value":{"email":"anna@example.com"}}`))
		if err != nil || res.Outcome != types.Succeeded {
			t.Fatalf("memory_write = %#v, err %v", res, err)
		}
		entries, err := store.Entries(context.Background(), memoryKey(info))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		if strings.Contains(entries[0].ID, "anna@example.com") || !strings.Contains(entries[0].ID, "<gohan:email:") {
			t.Fatalf("stored id = %q, want redacted token", entries[0].ID)
		}
		if !json.Valid(entries[0].Value) || strings.Contains(string(entries[0].Value), "anna@example.com") {
			t.Fatalf("stored value = %s, want valid redacted JSON", entries[0].Value)
		}
	})

	t.Run("rejects redaction that breaks json", func(t *testing.T) {
		store := stores.NewMemoryNotes()
		maps := stores.NewMemoryRedactionMaps()
		write, read, err := Memory(store, stores.MemoryPolicy{}, WithRedaction(builtinNotesRedactor(), types.RedactionPolicy{}, maps))
		if err != nil {
			t.Fatal(err)
		}
		info := runInfo("memory-invalid-redaction")
		ctx := types.WithRunInfo(context.Background(), info)
		res, err := write.Call(ctx, json.RawMessage(`{"id":"card","value":{"balance":4532015112830366}}`))
		if err != nil {
			t.Fatalf("memory_write: %v", err)
		}
		if res.Outcome != types.Failed || res.Error == nil || res.Error.Kind != types.Permanent {
			t.Fatalf("result = %#v, want Failed(Permanent)", res)
		}
		if !strings.Contains(res.Error.Message, types.ErrMemoryWriteInvalid.Error()) {
			t.Fatalf("denial = %q, want ErrMemoryWriteInvalid", res.Error.Message)
		}
		entries, err := store.Entries(context.Background(), memoryKey(info))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("entries = %d, want 0", len(entries))
		}
		readRes, err := read.Call(ctx, json.RawMessage(`{}`))
		if err != nil || readRes.Outcome != types.Succeeded {
			t.Fatalf("memory_read = %#v, err %v", readRes, err)
		}
	})
}

type badResultRedactor struct{ blocks []types.Block }

func (r badResultRedactor) Redact(context.Context, []types.Block, types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	return r.blocks, types.RedactionMap{}, nil
}

func (r badResultRedactor) Rehydrate(_ context.Context, blocks []types.Block, _ types.RedactionMap) ([]types.Block, error) {
	return blocks, nil
}

func TestNotesWriteRedactionResultGuard(t *testing.T) {
	cases := map[string][]types.Block{
		"empty result":    nil,
		"non-text result": {types.ToolResult{}},
	}
	for name, blocks := range cases {
		t.Run(name, func(t *testing.T) {
			store := &stores.MemoryNotes{}
			maps := stores.NewMemoryRedactionMaps()
			n, err := New(store, WithRedaction(badResultRedactor{blocks: blocks}, types.RedactionPolicy{}, maps))
			if err != nil {
				t.Fatal(err)
			}
			info := runInfo("bad-redaction")
			ctx := types.WithRunInfo(context.Background(), info)
			args, err := json.Marshal(writeArgs{Notes: "hello"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := n.Call(ctx, args); err == nil {
				t.Fatal("notes_write accepted a malformed redaction result")
			}
		})
	}
}
