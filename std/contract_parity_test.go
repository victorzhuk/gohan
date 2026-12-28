package std

import (
	"reflect"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/std/retry"
)

func TestMediaChainOwnershipAndRetryOption(t *testing.T) {
	t.Run("model.retry-exception-and-chains-ownership", func(t *testing.T) {
		if reflect.TypeFor[EmbedFunc]() != reflect.TypeFor[chains.EmbedFunc]() {
			t.Fatal("std.EmbedFunc is not an alias of chains.EmbedFunc")
		}
		if reflect.TypeFor[EmbedMiddleware]() != reflect.TypeFor[chains.EmbedMiddleware]() {
			t.Fatal("std.EmbedMiddleware is not an alias of chains.EmbedMiddleware")
		}
		if reflect.TypeFor[TranscribeFunc]() != reflect.TypeFor[chains.TranscribeFunc]() {
			t.Fatal("std.TranscribeFunc is not an alias of chains.TranscribeFunc")
		}
		if reflect.TypeFor[TranscribeMiddleware]() != reflect.TypeFor[chains.TranscribeMiddleware]() {
			t.Fatal("std.TranscribeMiddleware is not an alias of chains.TranscribeMiddleware")
		}
		if retry.WithHTTP429Retry() == nil {
			t.Fatal("retry.WithHTTP429Retry returned nil option")
		}
	})
}
