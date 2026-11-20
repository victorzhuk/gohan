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
