package egress

import (
	"net/http"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// TestEgressRedirectLimitReason pins the redirect-limit denial: it names
// the redirect limit, not the scheme rule.
func TestEgressRedirectLimitReason(t *testing.T) {
	client := Client(types.EgressPolicy{})
	req, _ := http.NewRequest(http.MethodGet, "http://origin.test/", nil)
	err := client.CheckRedirect(req, make([]*http.Request, 4))
	assertDenied(t, err, "redirect limit exceeded")
}

// TestEgressSameHostDowngradeStripsAuthorization pins the endpoint rule:
// an https to http downgrade on the same host strips Authorization.
func TestEgressSameHostDowngradeStripsAuthorization(t *testing.T) {
	client := Client(types.EgressPolicy{Allow: []string{"destination.test"}, Schemes: []string{"http", "https"}})
	prev, _ := http.NewRequest(http.MethodGet, "https://destination.test/x", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://destination.test/x", nil)
	req.Header.Set("Authorization", "secret")
	if err := client.CheckRedirect(req, []*http.Request{prev}); err != nil {
		t.Fatalf("check redirect: %v", err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Fatal("authorization survived an https to http downgrade on the same host")
	}
}

// TestEgressCrossHostRedirectStripsAuthorizationAndCookie pins the
// cross-host rule: neither Authorization nor a caller-set Cookie crosses a
// hostname change.
func TestEgressCrossHostRedirectStripsAuthorizationAndCookie(t *testing.T) {
	client := Client(types.EgressPolicy{Allow: []string{"origin.test", "destination.test"}, Schemes: []string{"http"}})
	prev, _ := http.NewRequest(http.MethodGet, "http://origin.test/x", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://destination.test/x", nil)
	req.Header.Set("Authorization", "secret")
	req.Header.Set("Cookie", "sid=1")
	if err := client.CheckRedirect(req, []*http.Request{prev}); err != nil {
		t.Fatalf("check redirect: %v", err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Fatal("authorization forwarded across hosts")
	}
	if req.Header.Get("Cookie") != "" {
		t.Fatal("cookie forwarded across hosts")
	}
}

// TestEgressSameEndpointKeepsCredentials is the positive control: a
// redirect inside one scheme and host keeps both headers.
func TestEgressSameEndpointKeepsCredentials(t *testing.T) {
	client := Client(types.EgressPolicy{Allow: []string{"destination.test"}, Schemes: []string{"http"}})
	prev, _ := http.NewRequest(http.MethodGet, "http://destination.test/x", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://destination.test/y", nil)
	req.Header.Set("Authorization", "secret")
	req.Header.Set("Cookie", "sid=1")
	if err := client.CheckRedirect(req, []*http.Request{prev}); err != nil {
		t.Fatalf("check redirect: %v", err)
	}
	if req.Header.Get("Authorization") == "" || req.Header.Get("Cookie") == "" {
		t.Fatal("credentials dropped on a same-endpoint redirect")
	}
}

// TestEgressMultiHopPortRedirectStripsCredentials pins the chain-origin
// rule: after a chain changes port, later hops keep both credentials
// stripped even when a hop matches its immediate predecessor.
func TestEgressMultiHopPortRedirectStripsCredentials(t *testing.T) {
	client := Client(types.EgressPolicy{
		Allow:   []string{"origin.test:8080", "origin.test:9090"},
		Schemes: []string{"http"},
	})
	first, _ := http.NewRequest(http.MethodGet, "http://origin.test:8080/x", nil)
	middle, _ := http.NewRequest(http.MethodGet, "http://origin.test:9090/y", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://origin.test:9090/z", nil)
	req.Header.Set("Authorization", "secret")
	req.Header.Set("Cookie", "sid=1")
	if err := client.CheckRedirect(req, []*http.Request{first, middle}); err != nil {
		t.Fatalf("check redirect: %v", err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Fatal("authorization forwarded across a port-changing redirect chain")
	}
	if req.Header.Get("Cookie") != "" {
		t.Fatal("cookie forwarded across a port-changing redirect chain")
	}
}

// TestEgressSubdomainRedirectStripsCredentials pins the origin rule: a
// chain that reaches a subdomain is an origin change, so later hops on the
// subdomain keep both credentials stripped even though it is an allowed host.
func TestEgressSubdomainRedirectStripsCredentials(t *testing.T) {
	client := Client(types.EgressPolicy{
		Allow:   []string{"origin.test", "*.origin.test"},
		Schemes: []string{"http"},
	})
	root, _ := http.NewRequest(http.MethodGet, "http://origin.test/x", nil)
	sub, _ := http.NewRequest(http.MethodGet, "http://sub.origin.test/y", nil)
	req, _ := http.NewRequest(http.MethodGet, "http://sub.origin.test/z", nil)
	req.Header.Set("Authorization", "secret")
	req.Header.Set("Cookie", "sid=1")
	if err := client.CheckRedirect(req, []*http.Request{root, sub}); err != nil {
		t.Fatalf("check redirect: %v", err)
	}
	if req.Header.Get("Authorization") != "" {
		t.Fatal("authorization forwarded to a subdomain redirect")
	}
	if req.Header.Get("Cookie") != "" {
		t.Fatal("cookie forwarded to a subdomain redirect")
	}
}
