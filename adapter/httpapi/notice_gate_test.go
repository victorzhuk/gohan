package httpapi

import (
	"testing"
)

// std/egress resolves through its unexported resolver seam, so this table
// cannot inject a hostile answer for a fresh name: the resolved-name leg
// rides localhost's loopback resolution, the remaining legs cover the
// policy's literal address rules.
func TestNoticeEndpointAllowed(t *testing.T) {
	cases := []struct {
		name    string
		url     string
		refused bool
	}{
		{"public literal accepted", "http://1.1.1.1:8080/hook", false},
		{"public https literal accepted", "https://1.0.0.1/hook", false},
		{"loopback literal refused", "http://127.0.0.1:8080/hook", true},
		{"cgnat literal refused", "http://100.64.0.1/hook", true},
		{"metadata literal refused", "http://169.254.169.254/latest/meta-data/", true},
		{"link-local literal refused", "http://169.254.10.10/hook", true},
		{"unspecified literal refused", "http://0.0.0.0/hook", true},
		{"resolved loopback refused", "http://localhost:9099/hook", true},
		{"unresolvable host refused", "http://no-such-host.invalid/hook", true},
		{"file scheme refused", "file:///etc/passwd", true},
		{"empty host refused", "http:///hook", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := noticeEndpointAllowed(t.Context(), tc.url)
			if tc.refused && err == nil {
				t.Fatalf("noticeEndpointAllowed(%q) accepted, want refused", tc.url)
			}
			if !tc.refused && err != nil {
				t.Fatalf("noticeEndpointAllowed(%q) = %v, want accepted", tc.url, err)
			}
		})
	}
}
