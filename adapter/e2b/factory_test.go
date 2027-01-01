package e2b

import (
	"strconv"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/sandboxtest"
)

// Factory binds the E2B adapter to the shared conformance suite. The
// testing import mirrors the Docker adapter's factory seam.
type Factory struct {
	cfg config
	c   *client
	rec *Recorder
}

// NewFactory builds a Factory, failing fast on configuration like New.
func NewFactory(opts ...Option) (*Factory, error) {
	cfg, err := newConfig(opts...)
	if err != nil {
		return nil, err
	}
	return &Factory{cfg: cfg, c: newClient(cfg), rec: NewRecorder()}, nil
}

// Sandbox returns a fresh adapter bound to no live workspace.
func (f *Factory) Sandbox(t *testing.T) types.Sandbox {
	t.Helper()
	return &Sandbox{cfg: f.cfg, c: f.c, rec: f.rec}
}

// Probe declares the argv shapes the adapter runs inside a workspace.
func (f *Factory) Probe() sandboxtest.Probe { return probe{} }

// Recorder receives the observations the suite asserts.
func (f *Factory) Recorder() sandboxtest.Recorder { return f.rec }

// NetworkFixture is the NetworkFixtureProvider companion. No
// provider-controlled RFC1918 endpoint is reachable from a cloud
// sandbox, so the fixture is unreconciled and the suite fails here at
// construction rather than silently skipping the network cases.
func (f *Factory) NetworkFixture(t *testing.T) sandboxtest.NetworkFixture {
	t.Fatalf("gohan: E2B network fixture is unreconciled (design O3); no provider-controlled RFC1918 endpoint is reachable from a cloud sandbox")
	return sandboxtest.NetworkFixture{}
}

type probe struct{}

func (probe) Dial(host string, port int) []string {
	return []string{"sh", "-c",
		"wget -q -T 4 -O /dev/null http://" + host + ":" + strconv.Itoa(port) + "/ || { echo dial failed; exit 1; }"}
}

func (probe) Sleep(d time.Duration) []string {
	return []string{"sleep", strconv.Itoa(int((d + time.Second - 1) / time.Second))}
}

func (probe) Echo(s string) []string {
	return []string{"echo", s}
}
