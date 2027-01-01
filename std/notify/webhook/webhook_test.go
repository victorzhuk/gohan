package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// verify recomputes the signature the way a receiver holding the plain
// secret does.
func verify(secret, id string, timestamp int64, body []byte, signature string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(id))
	mac.Write([]byte("."))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return signature == want
}

func readAll(r *http.Request) []byte {
	raw, _ := io.ReadAll(r.Body)
	return raw
}

func TestWebhookSign(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString([]byte("tenant-secret"))
	id := "nt-1"
	timestamp := int64(1_760_000_000)
	body := []byte(`{"id":"nt-1","kind":"finished"}`)
	got := Sign("whsec_"+secret, id, timestamp, body)
	if !verify("tenant-secret", id, timestamp, body, got) {
		t.Fatalf("Sign() = %q, does not verify over id.timestamp.body", got)
	}
}

func TestWebhookNotifies(t *testing.T) {
	secret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("s3cret"))
	var gotID, gotTS, gotSig string
	var gotBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID = r.Header.Get("webhook-id")
		gotTS = r.Header.Get("webhook-timestamp")
		gotSig = r.Header.Get("webhook-signature")
		gotBody = readAll(r)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	base := time.Unix(1_760_000_000, 0)
	n := New(func(string) (string, string, bool) { return server.URL, secret, true }, server.Client(), WithClock(func() time.Time { return base }))
	notice := types.RunNotice{ID: "nt-9", Kind: types.NoticeFinished, Tenant: "acme", SessionID: "s-1", RunID: "r-1", Reason: "completed", At: base}
	if err := n.Notify(context.Background(), notice); err != nil {
		t.Fatalf("Notify() error = %v", err)
	}
	ts, _ := strconv.ParseInt(gotTS, 10, 64)
	if gotID != "nt-9" {
		t.Fatalf("webhook-id = %q, want nt-9", gotID)
	}
	if ts != base.Unix() {
		t.Fatalf("webhook-timestamp = %d, want %d", ts, base.Unix())
	}
	if !verify("s3cret", gotID, ts, gotBody, gotSig) {
		t.Fatalf("signature %q does not verify over id.timestamp.body", gotSig)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		status int
		class  types.ErrorClass
	}{
		{429, types.ClassRateLimited},
		{408, types.ClassTransient},
		{500, types.ClassTransient},
		{503, types.ClassTransient},
		{0, types.ClassTransient},
		{301, types.ClassPermanent},
		{400, types.ClassPermanent},
		{404, types.ClassPermanent},
	}
	for _, c := range cases {
		m := Classify(c.status, 0, nil)
		if m.Class != c.class {
			t.Errorf("Classify(%d).Class = %v, want %v", c.status, m.Class, c.class)
		}
	}
	m := Classify(429, 7*time.Second, nil)
	if m.RetryAfter != 7*time.Second {
		t.Fatalf("RetryAfter = %v, want 7s", m.RetryAfter)
	}
}

func TestNotifyClassifiesStatuses(t *testing.T) {
	secret := base64.StdEncoding.EncodeToString([]byte("k"))
	cases := map[int]types.ErrorClass{
		http.StatusTooManyRequests:  types.ClassRateLimited,
		http.StatusGatewayTimeout:   types.ClassTransient,
		http.StatusMovedPermanently: types.ClassPermanent,
		http.StatusForbidden:        types.ClassPermanent,
	}
	for status, want := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		n := New(func(string) (string, string, bool) { return server.URL, secret, true }, server.Client())
		err := n.Notify(context.Background(), types.RunNotice{ID: "nt", Tenant: "acme"})
		var merr *types.ModelError
		if !errors.As(err, &merr) || merr.Class != want {
			t.Errorf("status %d: err = %v, want class %v", status, err, want)
		}
		server.Close()
	}
}

func TestNotifyUnrouted(t *testing.T) {
	n := New(func(string) (string, string, bool) { return "", "", false }, http.DefaultClient)
	if err := n.Notify(context.Background(), types.RunNotice{Tenant: "acme"}); !errors.Is(err, ErrUnrouted) {
		t.Fatalf("err = %v, want ErrUnrouted", err)
	}
}

func TestNewBoundsClient(t *testing.T) {
	reg := func(string) (string, string, bool) { return "http://127.0.0.1/hook", "s", true }
	plain := &http.Client{}
	n := New(reg, plain)
	if n.client == plain {
		t.Fatal("client not copied")
	}
	if n.client.Timeout != sendTimeout {
		t.Fatalf("Timeout = %v, want the %v backstop", n.client.Timeout, sendTimeout)
	}
	custom := &http.Client{Timeout: 5 * time.Second}
	n2 := New(reg, custom)
	if n2.client.Timeout != 5*time.Second {
		t.Fatalf("Timeout = %v, want the caller's 5s preserved", n2.client.Timeout)
	}
}

func TestNewAcceptsNilClient(t *testing.T) {
	reg := func(string) (string, string, bool) { return "http://127.0.0.1/hook", "s", true }
	n := New(reg, nil)
	if n.client == nil {
		t.Fatal("New() with a nil client left the notifier without a client")
	}
	if n.client == http.DefaultClient {
		t.Fatal("New() with a nil client did not copy the default client")
	}
	if n.client.Timeout != sendTimeout {
		t.Fatalf("Timeout = %v, want the %v backstop", n.client.Timeout, sendTimeout)
	}
	if err := n.client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect() error = %v, want http.ErrUseLastResponse", err)
	}
	if http.DefaultClient.CheckRedirect != nil || http.DefaultClient.Timeout != 0 {
		t.Fatal("New() mutated http.DefaultClient")
	}
	shared := New(reg, &http.Client{Timeout: time.Minute})
	bound, ok := shared.BindClient(nil).(*Notifier)
	if !ok || bound == nil {
		t.Fatal("BindClient(nil) did not return a notifier")
	}
	if bound == shared {
		t.Fatal("BindClient(nil) returned the shared notifier instead of a copy")
	}
	if bound.client == nil || bound.client == http.DefaultClient {
		t.Fatal("BindClient(nil) did not bind a copy of the default client")
	}
	if bound.client.Timeout != sendTimeout {
		t.Fatalf("BindClient(nil) Timeout = %v, want the %v backstop", bound.client.Timeout, sendTimeout)
	}
	if err := bound.client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("BindClient(nil) CheckRedirect() error = %v, want http.ErrUseLastResponse", err)
	}
	if shared.client == bound.client || shared.client.Timeout != time.Minute {
		t.Fatal("BindClient(nil) mutated the original notifier")
	}
}

func TestNotifyRefusesNonHTTPScheme(t *testing.T) {
	n := New(func(string) (string, string, bool) { return "ftp://example.test/hook", "s", true }, &http.Client{})
	err := n.Notify(context.Background(), types.RunNotice{ID: "nt", Tenant: "acme"})
	var denied types.EgressDenied
	if !errors.As(err, &denied) {
		t.Fatalf("err = %v, want types.EgressDenied", err)
	}
	if denied.URL != "ftp://example.test/hook" {
		t.Fatalf("denied.URL = %q, want the endpoint", denied.URL)
	}
	if denied.Reason == "" {
		t.Fatal("denied.Reason is empty")
	}
}

func TestNotifyRetryAfter(t *testing.T) {
	base := time.Unix(1_760_000_000, 0)
	secret := base64.StdEncoding.EncodeToString([]byte("k"))
	cases := []struct {
		name      string
		header    string
		wantDelay time.Duration
	}{
		{"seconds header", "7", 7 * time.Second},
		{"future http date", base.Add(30 * time.Second).UTC().Format(http.TimeFormat), 30 * time.Second},
		{"expired http date", base.Add(-time.Second).UTC().Format(http.TimeFormat), 0},
		{"zero", "0", 0},
		{"negative", "-3", 0},
		{"malformed", "soon", 0},
		{"absent", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer server.Close()
			n := New(func(string) (string, string, bool) { return server.URL, secret, true }, server.Client(), WithClock(func() time.Time { return base }))
			err := n.Notify(context.Background(), types.RunNotice{ID: "nt", Tenant: "acme"})
			var merr *types.ModelError
			if !errors.As(err, &merr) || merr.Class != types.ClassRateLimited {
				t.Fatalf("err = %v, want a rate-limited model error", err)
			}
			if merr.RetryAfter != tc.wantDelay {
				t.Errorf("RetryAfter = %v, want %v", merr.RetryAfter, tc.wantDelay)
			}
		})
	}
}

func TestNotifyNeverFollowsRedirects(t *testing.T) {
	var followerHits int
	follower := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followerHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer follower.Close()
	leader := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, follower.URL, http.StatusFound)
	}))
	defer leader.Close()
	// The injected client carries its own permissive redirect policy; the
	// boundary must still refuse to follow.
	follow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return nil }}
	n := New(func(string) (string, string, bool) { return leader.URL, "whsec_s", true }, follow)
	err := n.Notify(context.Background(), types.RunNotice{ID: "nt", Tenant: "acme"})
	var merr *types.ModelError
	if !errors.As(err, &merr) || merr.Class != types.ClassPermanent {
		t.Fatalf("err = %v, want the 302 surfaced as permanent", err)
	}
	if followerHits != 0 {
		t.Fatalf("redirect was followed %d times, want 0", followerHits)
	}
}
