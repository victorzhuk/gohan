package cel

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/flowdef"
)

func TestConversionBounds(t *testing.T) {
	t.Run("languages.adapter-conversion-bounded", func(t *testing.T) {
		if err := checkInput(context.Background(), flowdef.Data{"x": []any{string(make([]byte, 80))}}, 16); !errors.Is(err, ErrBudgetExceeded) {
			t.Errorf("checkInput err = %v, want ErrBudgetExceeded", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := checkInput(ctx, flowdef.Data{"x": []any{"a"}}, 1<<20); !errors.Is(err, context.Canceled) {
			t.Errorf("checkInput canceled err = %v, want context.Canceled", err)
		}
	})
}
