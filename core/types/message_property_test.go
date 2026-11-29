package types

import (
	"reflect"
	"testing"

	"encoding/json/jsontext"
	"encoding/json/v2"

	"pgregory.net/rapid"
)

// The wire form is the persisted shape, so the generators never produce
// request-only Blob provider fields, empty non-nil byte or block slices or
// non-JSON any values: none of them survive a round trip by contract.
// Numbers survive as float64, and Go integer types are not drawn because
// the wire decodes every number as float64. Block slices, byte slices and
// Meta maps are never nil either: the codec normalizes nil to empty in
// both directions.

var safeRunes = safeRuneSet()

func safeRuneSet() []rune {
	runes := make([]rune, 0, 107)
	for c := rune(0x20); c <= 0x7E; c++ {
		runes = append(runes, c)
	}
	runes = append(runes, '\n', '\t', '\r')
	return append(runes, []rune("éüñ日本語🙂Ωж")...)
}

func safeStringGen() *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom(safeRunes), 0, 16, 64)
}

func bytesGen() *rapid.Generator[[]byte] {
	return rapid.SliceOfN(rapid.Uint8(), 1, 24)
}

// numberGen draws finite doubles the wire keeps as float64; a drawn -0
// collapses to +0 so zero has one identity across a round trip.
func numberGen() *rapid.Generator[float64] {
	return rapid.Custom(func(t *rapid.T) float64 {
		f := rapid.Float64Range(-1e15, 1e15).Draw(t, "number")
		if f == 0 {
			return 0
		}
		return f
	})
}

var anyJSONGen *rapid.Generator[any]

func init() {
	anyJSONGen = rapid.Deferred(func() *rapid.Generator[any] {
		return rapid.OneOf(
			rapid.Just[any](nil),
			rapid.Bool().AsAny(),
			numberGen().AsAny(),
			safeStringGen().AsAny(),
			rapid.SliceOfN(anyJSONGen, 1, 3).AsAny(),
			rapid.MapOfN(safeStringGen(), anyJSONGen, 1, 4).AsAny(),
		)
	})
}

func mustJSON(v any) jsontext.Value {
	raw, err := json.Marshal(v)
	if err != nil {
		panic("anyJSONGen produced a non-JSON value: " + err.Error())
	}
	return jsontext.Value(raw)
}

func blockBaseGen() *rapid.Generator[BlockBase] {
	return rapid.Custom(func(t *rapid.T) BlockBase {
		return BlockBase{
			Origin: Origin{
				// OriginOperator is the last declared kind.
				Kind: OriginKind(rapid.IntRange(0, 5).Draw(t, "origin kind")),
				Name: safeStringGen().Draw(t, "origin name"),
			},
			Seq: rapid.Int64Range(0, 1<<40).Draw(t, "seq"),
		}
	})
}

func blobGen() *rapid.Generator[Blob] {
	return rapid.Custom(func(t *rapid.T) Blob {
		return Blob{
			Ref:    safeStringGen().Draw(t, "blob ref"),
			SHA256: safeStringGen().Draw(t, "blob sha256"),
			Bytes:  rapid.Int64Range(0, 1<<40).Draw(t, "blob bytes"),
		}
	})
}

func textGen() *rapid.Generator[Text] {
	return rapid.Custom(func(t *rapid.T) Text {
		return Text{BlockBase: blockBaseGen().Draw(t, "base"), Text: safeStringGen().Draw(t, "text")}
	})
}

func reasoningGen() *rapid.Generator[Reasoning] {
	return rapid.Custom(func(t *rapid.T) Reasoning {
		return Reasoning{
			BlockBase: blockBaseGen().Draw(t, "base"),
			Text:      safeStringGen().Draw(t, "text"),
			Signature: bytesGen().Draw(t, "signature"),
			Provider:  safeStringGen().Draw(t, "provider"),
		}
	})
}

func imageGen() *rapid.Generator[Image] {
	return rapid.Custom(func(t *rapid.T) Image {
		return Image{
			BlockBase: blockBaseGen().Draw(t, "base"),
			MIME:      safeStringGen().Draw(t, "mime"),
			Data:      bytesGen().Draw(t, "data"),
			URL:       safeStringGen().Draw(t, "url"),
			Blob:      blobGen().Draw(t, "blob"),
		}
	})
}

func audioGen() *rapid.Generator[Audio] {
	return rapid.Custom(func(t *rapid.T) Audio {
		return Audio{
			BlockBase: blockBaseGen().Draw(t, "base"),
			MIME:      safeStringGen().Draw(t, "mime"),
			Data:      bytesGen().Draw(t, "data"),
			URL:       safeStringGen().Draw(t, "url"),
			Blob:      blobGen().Draw(t, "blob"),
		}
	})
}

func fileGen() *rapid.Generator[File] {
	return rapid.Custom(func(t *rapid.T) File {
		return File{
			BlockBase: blockBaseGen().Draw(t, "base"),
			MIME:      safeStringGen().Draw(t, "mime"),
			Name:      safeStringGen().Draw(t, "name"),
			Data:      bytesGen().Draw(t, "data"),
			URL:       safeStringGen().Draw(t, "url"),
			Blob:      blobGen().Draw(t, "blob"),
		}
	})
}

func toolUseGen() *rapid.Generator[ToolUse] {
	return rapid.Custom(func(t *rapid.T) ToolUse {
		return ToolUse{
			BlockBase: blockBaseGen().Draw(t, "base"),
			ID:        safeStringGen().Draw(t, "id"),
			Name:      safeStringGen().Draw(t, "name"),
			Args:      mustJSON(anyJSONGen.Draw(t, "args")),
		}
	})
}

func cacheBreakGen() *rapid.Generator[CacheBreak] {
	return rapid.Custom(func(t *rapid.T) CacheBreak {
		return CacheBreak{BlockBase: blockBaseGen().Draw(t, "base")}
	})
}

func toolErrorGen() *rapid.Generator[*ToolError] {
	return rapid.Custom(func(t *rapid.T) *ToolError {
		if !rapid.Bool().Draw(t, "has error") {
			return nil
		}
		return &ToolError{
			Kind:    ErrorKind(rapid.IntRange(0, 2).Draw(t, "error kind")),
			Message: safeStringGen().Draw(t, "error message"),
		}
	})
}

func documentGen(depth int) *rapid.Generator[Document] {
	return rapid.Custom(func(t *rapid.T) Document {
		return Document{
			BlockBase: blockBaseGen().Draw(t, "base"),
			Content:   blocksGen(depth).Draw(t, "content"),
			Source:    safeStringGen().Draw(t, "source"),
			Meta:      rapid.MapOfN(safeStringGen(), safeStringGen(), 1, 4).Draw(t, "meta"),
		}
	})
}

func toolResultGen(depth int) *rapid.Generator[ToolResult] {
	return rapid.Custom(func(t *rapid.T) ToolResult {
		return ToolResult{
			BlockBase: blockBaseGen().Draw(t, "base"),
			ID:        safeStringGen().Draw(t, "id"),
			Content:   blocksGen(depth).Draw(t, "content"),
			Outcome:   Outcome(rapid.IntRange(0, 2).Draw(t, "outcome")),
			Error:     toolErrorGen().Draw(t, "error"),
			Ref:       safeStringGen().Draw(t, "ref"),
		}
	})
}

func rawGen() *rapid.Generator[Raw] {
	return rapid.Custom(func(t *rapid.T) Raw {
		return Raw{
			BlockBase: blockBaseGen().Draw(t, "base"),
			Provider:  safeStringGen().Draw(t, "provider"),
			Value:     anyJSONGen.Draw(t, "value"),
		}
	})
}

func compactionGen(depth int) *rapid.Generator[Compaction] {
	return rapid.Custom(func(t *rapid.T) Compaction {
		return Compaction{
			BlockBase:  blockBaseGen().Draw(t, "base"),
			CoversUpTo: rapid.Int64Range(0, 1<<40).Draw(t, "covers up to"),
			Kind:       CompactionKind(rapid.IntRange(1, 2).Draw(t, "compaction kind")),
			Summary:    blocksGen(depth).Draw(t, "summary"),
			Opaque:     rawGen().Draw(t, "opaque"),
			Model:      safeStringGen().Draw(t, "model"),
			Tokens:     rapid.IntRange(0, 1<<20).Draw(t, "tokens"),
		}
	})
}

func blocksGen(depth int) *rapid.Generator[[]Block] {
	return rapid.SliceOfN(blockGen(depth), 1, 3)
}

func blockGen(depth int) *rapid.Generator[Block] {
	leafs := []*rapid.Generator[Block]{
		rapid.Map(textGen(), func(b Text) Block { return b }),
		rapid.Map(reasoningGen(), func(b Reasoning) Block { return b }),
		rapid.Map(imageGen(), func(b Image) Block { return b }),
		rapid.Map(audioGen(), func(b Audio) Block { return b }),
		rapid.Map(fileGen(), func(b File) Block { return b }),
		rapid.Map(toolUseGen(), func(b ToolUse) Block { return b }),
		rapid.Map(cacheBreakGen(), func(b CacheBreak) Block { return b }),
	}
	if depth > 0 {
		leafs = append(leafs,
			rapid.Map(documentGen(depth-1), func(b Document) Block { return b }),
			rapid.Map(toolResultGen(depth-1), func(b ToolResult) Block { return b }),
			rapid.Map(rawGen(), func(b Raw) Block { return b }),
			rapid.Map(compactionGen(depth-1), func(b Compaction) Block { return b }),
		)
	}
	return rapid.OneOf(leafs...)
}

func messageGen() *rapid.Generator[Message] {
	return rapid.Custom(func(t *rapid.T) Message {
		return Message{
			ID:     safeStringGen().Draw(t, "id"),
			Role:   Role(safeStringGen().Draw(t, "role")),
			Blocks: blocksGen(3).Draw(t, "blocks"),
			Meta:   rapid.MapOfN(safeStringGen(), anyJSONGen, 1, 4).Draw(t, "meta"),
		}
	})
}

func TestMessageJSONRoundTripProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		orig := messageGen().Draw(t, "message")
		raw, err := json.Marshal(orig)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var got Message
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if !reflect.DeepEqual(got, orig) {
			t.Fatalf("round trip mismatch\nwant: %#v\ngot:  %#v", orig, got)
		}
	})
}
