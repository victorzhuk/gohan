package evals

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type fixedCalibrationEvaluator struct {
	score float64
}

func (fixedCalibrationEvaluator) Dimension() string { return types.EvalQuality }
func (fixedCalibrationEvaluator) Version() string   { return "fixed-v1" }
func (e fixedCalibrationEvaluator) Evaluate(Evidence) types.EvalDimensionResult {
	return types.EvalDimensionResult{
		Dimension: types.EvalQuality,
		Status:    types.EvalScored,
		Score:     e.score,
		Scale:     types.ScaleUnit,
		Median:    e.score,
		Evaluator: "fixed-v1",
	}
}

func TestCalibrationExactBoundary(t *testing.T) {
	t.Run("release.calibration-exact-boundary", func(t *testing.T) {
		cases := []struct {
			name         string
			score        float64
			expected     float64
			tolerance    float64
			minAgreement float64
			maxClassErr  float64
			wantErr      bool
		}{
			{name: "zero error at zero ceiling", score: 0, expected: 0, tolerance: 0.1, minAgreement: 1, maxClassErr: 0},
			{name: "exact agreement tolerance boundary", score: 0.5, expected: 0.25, tolerance: 0.25, minAgreement: 1, maxClassErr: 0.25},
			{name: "mae equals ceiling", score: 0.25, expected: 0.5, tolerance: 1, minAgreement: 1, maxClassErr: 0.25},
			{name: "mae within tolerance above ceiling", score: 0.25 + 1e-9, expected: 0, tolerance: 1, minAgreement: 1, maxClassErr: 0.25},
			{name: "mae above tolerance above ceiling", score: 0.25 + 2e-9, expected: 0, tolerance: 1, minAgreement: 1, maxClassErr: 0.25, wantErr: true},
			{name: "nan score", score: math.NaN(), expected: 0, tolerance: 1, minAgreement: 0, maxClassErr: 0.1, wantErr: true},
			{name: "nan expected", score: 0, expected: math.NaN(), tolerance: 1, minAgreement: 0, maxClassErr: 0.1, wantErr: true},
			{name: "nan ceiling", score: 0.5, expected: 0.5, tolerance: 1, minAgreement: 1, maxClassErr: math.NaN(), wantErr: true},
			{name: "nan tolerance", score: 0, expected: 0, tolerance: math.NaN(), minAgreement: 0, maxClassErr: 0.1, wantErr: true},
			{name: "nan min agreement", score: 0, expected: 0, tolerance: 1, minAgreement: math.NaN(), maxClassErr: 0.1, wantErr: true},
		}
		for _, tc := range cases {
			label := CalibratedLabel{
				ID:       "l1",
				Class:    "easy",
				Expected: map[string]float64{types.EvalQuality: tc.expected},
			}
			gate := CalibrationGate{
				Set: CalibrationSet{Version: "cal-set-v1", Labels: []CalibratedLabel{label}},
				Criteria: AcceptanceCriteria{
					MinAgreement:  tc.minAgreement,
					Tolerance:     tc.tolerance,
					MaxClassError: map[string]float64{"easy": tc.maxClassErr},
				},
			}
			judge := Judge{Dimension: types.EvalQuality, Version: "fixed-v1", Evaluator: fixedCalibrationEvaluator{score: tc.score}}
			approval, err := gate.Review(context.Background(), judge)
			if tc.wantErr {
				if !errors.Is(err, ErrCalibrationCriteria) {
					t.Errorf("%s: Review error = %v; want errors.Is ErrCalibrationCriteria", tc.name, err)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: Review: %v", tc.name, err)
				continue
			}
			if approval.Fingerprint != judge.Fingerprint() {
				t.Errorf("%s: approval fingerprint = %q; want %q", tc.name, approval.Fingerprint, judge.Fingerprint())
			}
		}
	})
}
