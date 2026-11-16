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
		t.Fatalf("Kinds after reset %v", got)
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
		if !reflect.DeepEqual(got.DenyOut, denyPrivateCIDRs) {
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
		if len(got.DenyOut) != 0 {
			t.Fatalf("DenyOut %v", got.DenyOut)
		}
		if got.AllowInternetAccess != nil {
			t.Fatalf("AllowInternetAccess %+v", got.AllowInternetAccess)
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

	t.Run("empty allow with allow private sends nothing", func(t *testing.T) {
		got := networkForPolicy(types.SandboxPolicy{Egress: types.EgressPolicy{PrivateRanges: types.AllowPrivate}})
		if got.AllowInternetAccess != nil || len(got.AllowOut) != 0 || len(got.DenyOut) != 0 {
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
}
