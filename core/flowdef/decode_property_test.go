package flowdef

import (
	"reflect"
	"testing"

	"pgregory.net/rapid"
)

func bytesGen() *rapid.Generator[[]byte] {
	return rapid.OneOf(rapid.Just[[]byte](nil), rapid.SliceOfN(rapid.Uint8(), 1, 4096))
}

func TestDecodeJSONArbitraryInputProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		src := bytesGen().Draw(t, "src")
		def, err := DecodeJSON(src)
		if err != nil && !reflect.DeepEqual(def, Definition{}) {
			t.Fatalf("DecodeJSON returned a non-zero definition with an error: %#v", def)
		}
	})
}
