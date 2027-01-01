package openfeature

import (
	"context"
	"testing"

	sdk "github.com/open-feature/go-sdk/openfeature"

	"github.com/victorzhuk/gohan/core/types"
)

func TestErrorReasonReturnsDefault(t *testing.T) {
	for name, reason := range map[string]sdk.Reason{
		"flags.error-reason-returns-default": sdk.ErrorReason,
		"flags.empty-reason-returns-default": "",
	} {
		t.Run(name, func(t *testing.T) {
			got, freshness, err := evaluate(&Flags{}, context.Background(), "flag", true, types.FlagContext{},
				func(sdk.EvaluationContext) (bool, sdk.EvaluationDetails, error) {
					return false, sdk.EvaluationDetails{Reason: reason}, nil
				})
			if err != nil {
				t.Fatalf("evaluate err = %v", err)
			}
			if !got {
				t.Errorf("value = %v, want caller default true", got)
			}
			if !freshness.FromDefault || !freshness.EvaluatedAt.IsZero() {
				t.Errorf("freshness = %+v, want defaulted with zero EvaluatedAt", freshness)
			}
		})
	}
}
