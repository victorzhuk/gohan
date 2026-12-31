package evals

import "testing"

func activatedOnline(t *testing.T, rate float64, judges []Judge, opts ...OnlineOption) (*Online, error) {
	t.Helper()
	o, err := NewOnline(rate, judges, opts...)
	if err != nil {
		return nil, err
	}
	for _, j := range judges {
		if j.Evaluator != nil {
			continue
		}
		if err := o.Activate(CalibrationApproval{
			Fingerprint: j.Fingerprint(),
			SetVersion:  "test-calibration-set",
		}); err != nil {
			t.Fatalf("Activate: %v", err)
		}
	}
	return o, nil
}
