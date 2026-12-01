package e2b

import (
	"reflect"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestEgressDenialObserved(t *testing.T) {
	r := NewRecorder()
	r.RecordDenial()

	if got := r.Denied(); got != 1 {
		t.Fatalf("Denied %d", got)
	}
	kinds := r.Kinds()
	want := []stores.AuditKind{stores.AuditEgressDenied}
	if len(kinds) != 1 || kinds[0] != want[0] {
		t.Fatalf("Kinds %v", kinds)
	}

	r.Reset()
	if got := r.Denied(); got != 0 {
		t.Fatalf("Denied after reset %d", got)
	}
	if got := r.Kinds(); len(got) != 0 {
		t.Fatalf("Kinds after reset %d", len(got))
	}
}

func TestEgressAllowlist(t *testing.T) {
	full := []string{
		"example.com", "*.example.com", "8.8.8.8/32", "10.0.0.5", "172.16.0.0/12",
	}
	stripped := []string{"example.com", "*.example.com", "8.8.8.8/32"}

	t.Run("deny private strips private entries", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{Allow: full, PrivateRanges: types.DenyPrivate}})
		if !reflect.DeepEqual(got.AllowOut, stripped) {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
		if !reflect.DeepEqual(got.DenyOut, denyPrivateAndMulticastCIDRs) {
			t.Fatalf("DenyOut %v", got.DenyOut)
		}
		if got.AllowInternetAccess != nil {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
		}
	})

	t.Run("allow private keeps entries verbatim", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{Allow: full, PrivateRanges: types.AllowPrivate}})
		if !reflect.DeepEqual(got.AllowOut, full) {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
		if !reflect.DeepEqual(got.DenyOut, linkLocalCIDRs) {
			t.Fatalf("DenyOut %v", got.DenyOut)
		}
		if got.AllowInternetAccess != nil {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
		}
	})

	t.Run("allow private strips link-local to an empty allowlist", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"169.254.169.254/32"},
			PrivateRanges: types.AllowPrivate,
		}})
		if len(got.AllowOut) != 0 {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
		if !reflect.DeepEqual(got.DenyOut, linkLocalCIDRs) {
			t.Fatalf("DenyOut %v", got.DenyOut)
		}
		if got.AllowInternetAccess == nil || *got.AllowInternetAccess {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
		}
	})

	t.Run("deny private fully refused allowlist denies internet", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"224.0.0.1"},
			PrivateRanges: types.DenyPrivate,
		}})
		if len(got.AllowOut) != 0 {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
		if !reflect.DeepEqual(got.DenyOut, denyPrivateAndMulticastCIDRs) {
			t.Fatalf("DenyOut %v", got.DenyOut)
		}
		if got.AllowInternetAccess == nil || *got.AllowInternetAccess {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
		}
	})

	t.Run("deny private refuses multicast entries", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"224.0.0.1", "10.0.0.1", "8.8.8.8"},
			PrivateRanges: types.DenyPrivate,
		}})
		want := []string{"8.8.8.8"}
		if !reflect.DeepEqual(got.AllowOut, want) {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
		if !reflect.DeepEqual(got.DenyOut, denyPrivateAndMulticastCIDRs) {
			t.Fatalf("DenyOut %v", got.DenyOut)
		}
	})

	t.Run("ipv4-mapped entries compare unmapped", func(t *testing.T) {
		deny := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"::ffff:224.0.0.1", "::ffff:10.0.0.0/104", "::ffff:8.8.8.8"},
			PrivateRanges: types.DenyPrivate,
		}})
		if !reflect.DeepEqual(deny.AllowOut, []string{"::ffff:8.8.8.8"}) {
			t.Fatalf("DenyPrivate AllowOut %v", deny.AllowOut)
		}
		allow := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"::ffff:169.254.169.254/128", "::ffff:8.8.8.8"},
			PrivateRanges: types.AllowPrivate,
		}})
		if !reflect.DeepEqual(allow.AllowOut, []string{"::ffff:8.8.8.8"}) {
			t.Fatalf("AllowPrivate AllowOut %v", allow.AllowOut)
		}
	})

	t.Run("ipv6 families", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"fd00::1", "2001:db8::/32", "example.org"},
			PrivateRanges: types.DenyPrivate,
		}})
		want := []string{"2001:db8::/32", "example.org"}
		if !reflect.DeepEqual(got.AllowOut, want) {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
	})

	t.Run("sandbox.mapped-range-entry-stripped", func(t *testing.T) {
		deny := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"::ffff:0:0/80", "::ffff:10.0.0.0/80", "8.8.8.8"},
			PrivateRanges: types.DenyPrivate,
		}})
		if !reflect.DeepEqual(deny.AllowOut, []string{"8.8.8.8"}) {
			t.Fatalf("DenyPrivate AllowOut %v", deny.AllowOut)
		}
		allow := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"::/16", "2001:db8::/32"},
			PrivateRanges: types.AllowPrivate,
		}})
		if !reflect.DeepEqual(allow.AllowOut, []string{"2001:db8::/32"}) {
			t.Fatalf("AllowPrivate AllowOut %v", allow.AllowOut)
		}
	})

	t.Run("unparseable domain kept", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"api.example.internal:443"},
			PrivateRanges: types.DenyPrivate,
		}})
		want := []string{"api.example.internal:443"}
		if !reflect.DeepEqual(got.AllowOut, want) {
			t.Fatalf("AllowOut %v", got.AllowOut)
		}
	})
}

func TestEgressPrivateRanges(t *testing.T) {
	t.Run("zero policy denies internet without network block", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{})
		if got.AllowInternetAccess == nil || *got.AllowInternetAccess {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
		}
		if len(got.AllowOut) != 0 || len(got.DenyOut) != 0 {
			t.Fatalf("network fields %+v", got)
		}
	})

	t.Run("sandbox.empty-allow-denies-under-allow-private", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{PrivateRanges: types.AllowPrivate}})
		if got.AllowInternetAccess == nil || *got.AllowInternetAccess {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
		}
		if len(got.AllowOut) != 0 || len(got.DenyOut) != 0 {
			t.Fatalf("network fields %+v", got)
		}
	})

	t.Run("cidr set matches core types", func(t *testing.T) {
		want := []string{
			"10.0.0.0/8",
			"172.16.0.0/12",
			"192.168.0.0/16",
			"127.0.0.0/8",
			"169.254.0.0/16",
			"100.64.0.0/10",
			"fc00::/7",
			"fe80::/10",
			"::1/128",
		}
		if !reflect.DeepEqual(denyPrivateCIDRs, want) {
			t.Fatalf("denyPrivateCIDRs %v", denyPrivateCIDRs)
		}
	})

	t.Run("link-local and multicast sets match core refusals", func(t *testing.T) {
		if !reflect.DeepEqual(linkLocalCIDRs, []string{"169.254.0.0/16", "fe80::/10"}) {
			t.Fatalf("linkLocalCIDRs %v", linkLocalCIDRs)
		}
		if !reflect.DeepEqual(multicastCIDRs, []string{"224.0.0.0/4", "ff00::/8"}) {
			t.Fatalf("multicastCIDRs %v", multicastCIDRs)
		}
		want := append(append([]string(nil), denyPrivateCIDRs...), "224.0.0.0/4", "ff00::/8")
		if !reflect.DeepEqual(denyPrivateAndMulticastCIDRs, want) {
			t.Fatalf("denyPrivateAndMulticastCIDRs %v", denyPrivateAndMulticastCIDRs)
		}
	})
}
