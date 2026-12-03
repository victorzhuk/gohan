package types

import (
	"errors"
	"net"
	"strings"
	"testing"
)

func TestToolEgressContract(t *testing.T) {
	t.Run("tools.egress-policy-required", func(t *testing.T) {
		spec := ToolSpec{Name: "web_fetch", Capabilities: Capabilities{Exfil: true}}
		if !RequiresEgress(spec, true) {
			t.Fatal("network tool must require an egress policy")
		}
		err := CheckEgress(spec, true)
		if !errors.Is(err, ErrEgressPolicyRequired) {
			t.Fatalf("got %v, want ErrEgressPolicyRequired", err)
		}
		if !strings.Contains(err.Error(), "web_fetch") {
			t.Fatalf("error %q does not name the tool", err)
		}
		if err := CheckEgress(spec, false); err != nil {
			t.Fatalf("non-network tool without policy: got %v", err)
		}
		policy := EgressPolicy{Allow: []string{"api.example.com"}}
		if err := CheckEgress(ToolSpec{Name: "web_fetch", Egress: &policy}, true); err != nil {
			t.Fatalf("network tool with policy: got %v", err)
		}
	})

	t.Run("build.exfil-derived-from-egress", func(t *testing.T) {
		spec := ToolSpec{
			Name: "internal_fetch",
			Egress: &EgressPolicy{
				Allow:         []string{"*.internal.example"},
				PrivateRanges: AllowPrivate,
			},
		}
		if DeriveExfil(spec) {
			t.Fatal("allow list holding only private entries must derive Exfil false")
		}
		spec.Egress.Allow = append(spec.Egress.Allow, "api.example.com")
		if !DeriveExfil(spec) {
			t.Fatal("adding a public host must derive Exfil true")
		}
	})
}

func TestDeniedAddress(t *testing.T) {
	cases := []struct {
		ip   string
		pr   PrivateRanges
		deny bool
	}{
		{"100.63.255.255", DenyPrivate, false},
		{"100.64.0.0", DenyPrivate, true},
		{"100.64.0.1", DenyPrivate, true},
		{"100.127.255.255", DenyPrivate, true},
		{"100.128.0.0", DenyPrivate, false},
		{"::ffff:100.64.0.1", DenyPrivate, true},
		{"169.254.1.1", DenyPrivate, true},
		{"169.254.1.1", AllowPrivate, true},
		{"127.0.0.1", DenyPrivate, true},
		{"127.0.0.1", AllowPrivate, false},
		{"10.0.0.7", DenyPrivate, true},
		{"10.0.0.7", AllowPrivate, false},
		{"192.168.1.10", DenyPrivate, true},
		{"192.168.1.10", AllowPrivate, false},
		{"0.0.0.0", DenyPrivate, true},
		{"224.0.0.1", DenyPrivate, true},
		{"fe80::1", DenyPrivate, true},
		{"::1", DenyPrivate, true},
		{"8.8.8.8", DenyPrivate, false},
		{"100.64.0.1", AllowPrivate, false},
		{"::10.0.0.5", DenyPrivate, true},
		{"::127.0.0.1", DenyPrivate, true},
		{"::100.64.0.1", DenyPrivate, true},
		{"::", DenyPrivate, true},
		{"fec0::1", DenyPrivate, true},
		{"febf::1", DenyPrivate, true},
		{"2600::1", DenyPrivate, false},
		{"fec0::1", AllowPrivate, false},
		{"fe80::1", AllowPrivate, true},
	}
	for _, c := range cases {
		if got := DeniedAddress(net.ParseIP(c.ip), c.pr); got != c.deny {
			t.Errorf("DeniedAddress(%s, %d) = %v, want %v", c.ip, c.pr, got, c.deny)
		}
	}
}
