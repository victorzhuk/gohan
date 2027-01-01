package lispico

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/go-lispico/core"
)

func TestConversionBounds(t *testing.T) {
	t.Run("languages.adapter-conversion-bounded", func(t *testing.T) {
		remaining := 8
		if _, err := fromGoValue(context.Background(), []any{1, 2, 3, 4}, &remaining, 8); !errors.Is(err, ErrBudgetExceeded) {
			t.Errorf("fromGoValue err = %v, want ErrBudgetExceeded", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		remaining = 1 << 20
		if _, err := toGoValue(ctx, core.NewVector([]core.Value{core.Int{V: 1}}), &remaining, 1<<20); !errors.Is(err, context.Canceled) {
			t.Errorf("toGoValue canceled err = %v, want context.Canceled", err)
		}
	})
}
