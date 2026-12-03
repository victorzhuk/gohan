package e2b

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func connectEnvelope(flag byte, payload string) []byte {
	var buf bytes.Buffer
	buf.WriteByte(flag)
	var lenBytes [4]byte
	binary.BigEndian.PutUint32(lenBytes[:], uint32(len(payload)))
	buf.Write(lenBytes[:])
	buf.WriteString(payload)
	return buf.Bytes()
}

func writeStartResponse(t *testing.T, w http.ResponseWriter, envelopes ...[]byte) {
	t.Helper()
	for _, e := range envelopes {
		if _, err := w.Write(e); err != nil {
			t.Errorf("write envelope: %v", err)
		}
	}
}

func decodeStartEnvelope(t *testing.T, body []byte) startRequest {
	t.Helper()
	if len(body) < 5 || body[0] != 0x00 {
		t.Fatalf("envelope header % x", body)
	}
	n := binary.BigEndian.Uint32(body[1:5])
	if int(n) != len(body)-5 {
		t.Fatalf("envelope length %d, body %d", n, len(body)-5)
	}
	var req startRequest
	if err := json.Unmarshal(body[5:], &req); err != nil {
		t.Fatalf("decode StartRequest: %v", err)
	}
	return req
}

func TestNewEnvdClientBase(t *testing.T) {
	if got := newEnvdClient("sb-1", "tok", "https://sandbox.e2b.app/").base; got != "https://49983-sb-1.sandbox.e2b.app" {
		t.Fatalf("base %q", got)
	}
	if got := newEnvdClient("sb-1", "tok", "sandbox.e2b.app").base; got != "https://49983-sb-1.sandbox.e2b.app" {
		t.Fatalf("base %q", got)
	}
	if got := newEnvdClient("sb-1", "tok", "").base; got != "" {
		t.Fatalf("base %q", got)
	}
}

func TestEnvDGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/files" || r.Method != http.MethodGet {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-Access-Token") != "tok" {
			t.Errorf("token %q", r.Header.Get("X-Access-Token"))
		}
		if r.URL.Query().Get("path") != "/a b/f.txt" {
			t.Errorf("path %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte("payload"))
	}))
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL

	rc, err := e.get(context.Background(), "/a b/f.txt")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(got) != "payload" {
		t.Fatalf("body %q err %v", got, err)
	}
}

func TestEnvDGetNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL
	if _, err := e.get(context.Background(), "/nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
}

func TestEnvDPut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/files" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("content type %q", r.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "bytes" {
			t.Errorf("body %q", body)
		}
		_, _ = w.Write([]byte(`[{"path":"/f"}]`))
	}))
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL
	if err := e.put(context.Background(), "/f", bytes.NewBufferString("bytes")); err != nil {
		t.Fatalf("put: %v", err)
	}
}

func TestEnvDStartStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/process.Process/Start" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Header.Get("Content-Type") != "application/connect+json" {
			t.Errorf("content type %q", r.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(r.Body)
		decodeStartEnvelope(t, body)
		writeStartResponse(t, w,
			connectEnvelope(0x00, `{"event":{"start":{"pid":3}}}`),
			connectEnvelope(0x00, `{"event":{"keepalive":{}}}`),
			connectEnvelope(0x00, `{"event":{"data":{"stdout":"b3V0"}}}`),
			connectEnvelope(0x00, `{"event":{"data":{"stderr":"ZXJy"}}}`),
			connectEnvelope(0x00, `{"event":{"end":{"exitCode":2,"exited":true,"status":"EXITED"}}}`),
			connectEnvelope(0x02, `{"metadata":{}}`),
		)
	}))
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL

	stream, err := e.start(context.Background(), startRequest{Process: processSpec{Cmd: "true"}, Tag: "gohan-exec-1"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer stream.close()

	var sawKeepalive bool
	var end *endEvent
	for {
		ev, err := stream.next()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("next: %v", err)
			}
			break
		}
		if ev.Keepalive != nil {
			sawKeepalive = true
		}
		if ev.End != nil {
			end = ev.End
		}
	}
	if !sawKeepalive || end == nil || end.ExitCode != 2 || !end.Exited {
		t.Fatalf("events keepalive=%v end=%+v", sawKeepalive, end)
	}
}

func TestEnvDEndStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeStartResponse(t, w, connectEnvelope(0x02, `{"error":{"code":"internal","message":"boom"}}`))
	}))
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL

	stream, err := e.start(context.Background(), startRequest{Process: processSpec{Cmd: "true"}})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer stream.close()
	_, err = stream.next()
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("internal")) || !bytes.Contains([]byte(err.Error()), []byte("boom")) {
		t.Fatalf("next err %v", err)
	}
}

func TestEnvDUnexpectedFlag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeStartResponse(t, w, connectEnvelope(0x01, `{}`))
	}))
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL
	stream, err := e.start(context.Background(), startRequest{Process: processSpec{Cmd: "true"}})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer stream.close()
	_, err = stream.next()
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("0x01")) {
		t.Fatalf("next err %v", err)
	}
}

func TestEnvDUnary(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/process.Process/SendSignal", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"process":{"tag":"gohan-exec-4"},"signal":"SIGNAL_SIGKILL"}` {
			t.Errorf("body %s", body)
		}
	})
	mux.HandleFunc("/process.Process/SendInput", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		want := fmt.Sprintf(`{"process":{"tag":"gohan-exec-4"},"input":{"stdin":"%s"}}`, "aW5wdXQ=")
		if string(body) != want {
			t.Errorf("body %s want %s", body, want)
		}
	})
	mux.HandleFunc("/process.Process/CloseStdin", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"process":{"tag":"gohan-exec-4"}}` {
			t.Errorf("body %s", body)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL
	ctx := context.Background()
	sel := processSelector{Tag: "gohan-exec-4"}

	if err := e.unary(ctx, "SendSignal", sendSignalRequest{Process: sel, Signal: execSignalKill}); err != nil {
		t.Fatalf("SendSignal: %v", err)
	}
	var in sendInputRequest
	in.Process = sel
	in.Input.Stdin = []byte("input")
	if err := e.unary(ctx, "SendInput", in); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	if err := e.unary(ctx, "CloseStdin", closeStdinRequest{Process: sel}); err != nil {
		t.Fatalf("CloseStdin: %v", err)
	}
}

func TestEnvDUnaryDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		_, _ = w.Write([]byte(`{}`))
	}))
	defer func() {
		close(release)
		srv.Close()
	}()
	e := newEnvdClient("sb-1", "tok", "")
	e.base = srv.URL
	e.timeout = 50 * time.Millisecond

	ctx := context.Background()
	calls := []struct {
		name string
		fn   func() error
	}{
		{"get", func() error {
			rc, err := e.get(ctx, "/f")
			if err == nil {
				_ = rc.Close()
			}
			return err
		}},
		{"put", func() error { return e.put(ctx, "/f", bytes.NewBufferString("x")) }},
		{"unary", func() error { return e.unary(ctx, "CloseStdin", closeStdinRequest{}) }},
	}
	for _, c := range calls {
		t.Run(c.name, func(t *testing.T) {
			errCh := make(chan error, 1)
			go func() { errCh <- c.fn() }()
			select {
			case err := <-errCh:
				if err == nil {
					t.Fatal("expected a deadline error")
				}
			case <-time.After(time.Second):
				t.Fatal("call did not end within 1s")
			}
		})
	}
}

func TestEnvDEmptyBase(t *testing.T) {
	e := newEnvdClient("sb-1", "tok", "")
	if _, err := e.get(context.Background(), "/f"); err == nil {
		t.Error("get: expected error")
	}
	if err := e.put(context.Background(), "/f", nil); err == nil {
		t.Error("put: expected error")
	}
	if _, err := e.start(context.Background(), startRequest{Process: processSpec{Cmd: "true"}}); err == nil {
		t.Error("start: expected error")
	}
	if err := e.unary(context.Background(), "CloseStdin", processSelector{}); err == nil {
		t.Error("unary: expected error")
	}
}
