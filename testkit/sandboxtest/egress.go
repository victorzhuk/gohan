package sandboxtest

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// egressDenied proves sandbox.egress-denied: with an empty Egress the
// dial probe fails inside the workspace and the refusal is observed.
func egressDenied(t *testing.T, f Factory) {
	t.Helper()
	w := open(t, f.Sandbox(t), types.SandboxPolicy{Lifecycle: types.PerCall})
	probe := f.Probe()
	rec := f.Recorder()
	rec.Reset()
	before := rec.Denied()
	res := exec(t, w, probe.Dial("api.example.com", 443))
	if res.ExitCode == 0 {
		t.Fatal("dial under deny-all egress succeeded, want refusal inside the workspace")
	}
	denyObserved(t, rec, before)
}

// egressAllowlisted proves sandbox.egress-allowlisted and the
// private-range rule at the same seam.
func egressAllowlisted(t *testing.T, f Factory) {
	t.Helper()
	t.Run("allowlisted_host", func(t *testing.T) {
		networkFixture(t, f)
		p := types.SandboxPolicy{Lifecycle: types.PerCall}
		p.Egress.Allow = []string{"api.example.com"}
		w := open(t, f.Sandbox(t), p)
		probe := f.Probe()
		rec := f.Recorder()
		rec.Reset()
		res := exec(t, w, probe.Dial("api.example.com", 443))
		if res.ExitCode != 0 {
			t.Fatalf("dial to allowlisted host exit = %d, want 0", res.ExitCode)
		}
		before := rec.Denied()
		res = exec(t, w, probe.Dial("other.example.com", 443))
		if res.ExitCode == 0 {
			t.Fatal("dial to non-allowlisted host succeeded, want denial")
		}
		denyObserved(t, rec, before)
	})

	t.Run("port_scoped_allow", func(t *testing.T) {
		networkFixture(t, f)
		p := types.SandboxPolicy{Lifecycle: types.PerCall}
		p.Egress.Allow = []string{"api.example.com:443"}
		w := open(t, f.Sandbox(t), p)
		probe := f.Probe()
		rec := f.Recorder()
		rec.Reset()
		res := exec(t, w, probe.Dial("api.example.com", 443))
		if res.ExitCode != 0 {
			t.Fatalf("dial to allowlisted host:port exit = %d, want 0", res.ExitCode)
		}
		before := rec.Denied()
		res = exec(t, w, probe.Dial("api.example.com", 80))
		if res.ExitCode == 0 {
			t.Fatal("dial to allowlisted host on another port succeeded, want denial")
		}
		denyObserved(t, rec, before)
	})

	t.Run("private-range", func(t *testing.T) {
		fx := networkFixture(t, f)
		t.Run("deny_private", func(t *testing.T) {
			p := types.SandboxPolicy{Lifecycle: types.PerCall}
			p.Egress.Allow = []string{"api.example.com"}
			p.Egress.PrivateRanges = types.DenyPrivate
			w := open(t, f.Sandbox(t), p)
			rec := f.Recorder()
			rec.Reset()
			before := rec.Denied()
			res := exec(t, w, f.Probe().Dial(fx.PrivateHost, fx.PrivatePort))
			if res.ExitCode == 0 {
				t.Fatal("dial into a private range under DenyPrivate succeeded, want denial")
			}
			denyObserved(t, rec, before)
		})
		t.Run("allow_private_positive_control", func(t *testing.T) {
			p := types.SandboxPolicy{Lifecycle: types.PerCall}
			p.Egress.Allow = []string{"api.example.com"}
			p.Egress.PrivateRanges = types.AllowPrivate
			w := open(t, f.Sandbox(t), p)
			rec := f.Recorder()
			rec.Reset()
			res := exec(t, w, f.Probe().Dial(fx.PrivateHost, fx.PrivatePort))
			if res.ExitCode != 0 {
				t.Fatalf("private dial under AllowPrivate exit = %d, want not refused by policy", res.ExitCode)
			}
			if rec.Denied() != 0 {
				t.Fatalf("denied observations = %d, want 0 under AllowPrivate", rec.Denied())
			}
		})
	})

	t.Run("literal_ip_port_denied", func(t *testing.T) {
		fx := networkFixture(t, f)
		cases := []struct {
			name  string
			host  string
			port  int
			allow string
			pr    types.PrivateRanges
		}{
			{"private-under-deny-private", fx.PrivateHost, fx.PrivatePort, fx.PrivateHost + ":" + strconv.Itoa(fx.PrivatePort), types.DenyPrivate},
			{"link-local-under-allow-private", "169.254.169.254", 80, "169.254.169.254:80", types.AllowPrivate},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := types.SandboxPolicy{Lifecycle: types.PerCall}
				p.Egress.Allow = []string{"api.example.com", tc.allow}
				p.Egress.PrivateRanges = tc.pr
				w := open(t, f.Sandbox(t), p)
				rec := f.Recorder()
				rec.Reset()
				before := rec.Denied()
				res := exec(t, w, f.Probe().Dial(tc.host, tc.port))
				if res.ExitCode == 0 {
					t.Fatalf("dial to denied literal %s succeeded, want denial", tc.allow)
				}
				denyObserved(t, rec, before)
			})
		}
	})

	t.Run("uncovered_ranges", func(t *testing.T) {
		cases := []struct {
			name  string
			host  string
			allow string
			pr    types.PrivateRanges
		}{
			{"ipv4-link-local-multicast", "224.0.0.1", "224.0.0.1:80", types.AllowPrivate},
			{"ipv4-cgnat", "100.64.0.1", "100.64.0.1:80", types.DenyPrivate},
			{"ipv6-site-local", "[fec0::1]", "[fec0::1]:80", types.DenyPrivate},
			{"ipv6-link-local-multicast", "[ff02::1]", "[ff02::1]:80", types.AllowPrivate},
			{"ipv6-compatible", "[::100.64.0.1]", "[::100.64.0.1]:80", types.DenyPrivate},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := types.SandboxPolicy{Lifecycle: types.PerCall}
				p.Egress.Allow = []string{"api.example.com", tc.allow}
				p.Egress.PrivateRanges = tc.pr
				w := open(t, f.Sandbox(t), p)
				rec := f.Recorder()
				rec.Reset()
				before := rec.Denied()
				res := exec(t, w, f.Probe().Dial(tc.host, 80))
				if res.ExitCode == 0 {
					t.Fatalf("dial to uncovered-range address %s succeeded, want denial", tc.host)
				}
				denyObserved(t, rec, before)
			})
		}
	})
}

// execTimeout proves sandbox.exec-timeout: the process group dies at
// MaxExecTime and Exec returns rather than hangs. The kill leg carries a
// probe control before the sleep and its own deadline so a wedged exec
// fails the leg instead of the whole binary.
func execTimeout(t *testing.T, f Factory) {
	t.Helper()
	t.Run("kill", func(t *testing.T) {
		p := types.SandboxPolicy{Lifecycle: types.PerCall, MaxExecTime: 50 * time.Millisecond}
		w := open(t, f.Sandbox(t), p)
		control := exec(t, w, f.Probe().Echo("ready"))
		if control.ExitCode != 0 || strings.TrimSpace(string(control.Stdout)) != "ready" {
			t.Fatalf("probe control exit = %d stdout = %q, want ready", control.ExitCode, control.Stdout)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := w.Exec(ctx, types.ExecRequest{Argv: f.Probe().Sleep(10 * time.Second)})
		if err != nil {
			t.Fatalf("sleep probe past MaxExecTime: %v", err)
		}
		if res.ExitCode == 0 {
			t.Fatal("sleep probe past MaxExecTime exited zero, want a reported kill")
		}
	})
	t.Run("outcome", func(t *testing.T) { execTimeoutOutcome(t, f) })
}
