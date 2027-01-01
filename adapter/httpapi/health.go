package httpapi

import (
	"context"
	"time"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
)

func (a *api) Healthz(ctx context.Context) (gen.HealthzRes, error) {
	return &gen.HealthOK{Status: "ok"}, nil
}

func (a *api) Readyz(ctx context.Context) (gen.ReadyzRes, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rep := a.stack.Health(ctx)
	out := gen.HealthReport{
		Ready:  rep.Ready,
		Checks: make(map[string]gen.HealthCheck, len(rep.Checks)),
	}
	for name, c := range rep.Checks {
		out.Checks[name] = gen.HealthCheck{Ok: c.OK, Detail: c.Detail, LatencyNs: int64(c.Latency)}
	}
	if rep.Ready {
		ok := gen.ReadyzOK(out)
		return &ok, nil
	}
	unavail := gen.ReadyzApplicationJSONServiceUnavailable(out)
	return &unavail, nil
}
