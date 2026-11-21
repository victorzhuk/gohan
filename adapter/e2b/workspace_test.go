package e2b

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestSetEnv(t *testing.T) {
	var mu sync.Mutex
	var sawEnvs map[string]map[string]string
	envd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/process.Process/Start" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		body, _ := io.ReadAll(r.Body)
		req := decodeStartEnvelope(t, body)
		mu.Lock()
		sawEnvs = map[string]map[string]string{"envs": req.Process.Envs}
		mu.Unlock()
		writeStartResponse(t, w,
			connectEnvelope(0x00, `{"event":{"start":{"pid":1}}}`),
			connectEnvelope(0x00, `{"event":{"end":{"exitCode":0,"exited":true}}}`),
			connectEnvelope(0x02, `{"metadata":{}}`),
		)
	}))
	defer envd.Close()
	w := testWorkspace(t, httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected control-plane request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})), envd)
	ctx := context.Background()

	if err := w.SetEnv(ctx, map[string]string{"A": "1", "B": "2"}); err != nil {
		t.Fatalf("SetEnv: %v", err)
	}
	if err := w.SetEnv(ctx, map[string]string{"B": "3"}); err != nil {
		t.Fatalf("SetEnv: %v", err)
	}
	env := w.envSnapshot()
	if env["A"] != "1" || env["B"] != "3" || len(env) != 2 {
		t.Fatalf("env %+v", env)
	}
	if _, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"true"}}); err != nil {
		t.Fatalf("Exec: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	got := sawEnvs["envs"]
	if got["A"] != "1" || got["B"] != "3" || len(got) != 2 {
		t.Fatalf("wire envs %+v", got)
	}
}

func TestClose(t *testing.T) {
	ctx := context.Background()
	kills := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/sandboxes/sb-9" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		kills++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	w := &workspace{c: newTestClient(t, srv), id: "sb-9"}

	if err := w.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := w.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if kills != 1 {
		t.Fatalf("kills %d", kills)
	}
}

func TestCloseAlreadyKilled(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	w := &workspace{c: newTestClient(t, srv), id: "sb-dead"}

	if err := w.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestExec(t *testing.T) {
	newExecSrv := func(t *testing.T, check func(req startRequest)) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/process.Process/Start" {
				t.Errorf("got path %s", r.URL.Path)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if r.Header.Get("Content-Type") != "application/connect+json" {
				t.Errorf("content type %q", r.Header.Get("Content-Type"))
			}
			if r.Header.Get("X-Access-Token") != "tok" {
				t.Errorf("access token %q", r.Header.Get("X-Access-Token"))
			}
			body, _ := io.ReadAll(r.Body)
			check(decodeStartEnvelope(t, body))
			writeStartResponse(t, w,
				connectEnvelope(0x00, `{"event":{"start":{"pid":7}}}`),
				connectEnvelope(0x00, `{"event":{"data":{"stdout":"b3V0LWxpbmU=","stderr":"ZXJyLWxpbmU="}}}`),
				connectEnvelope(0x00, `{"event":{"end":{"exitCode":3,"exited":true,"status":"EXITED"}}}`),
				connectEnvelope(0x02, `{"metadata":{}}`),
			)
		}))
	}
	ctx := context.Background()

	t.Run("argv cwd envs tag", func(t *testing.T) {
		srv := newExecSrv(t, func(req startRequest) {
			if req.Process.Cmd != "sh" || len(req.Process.Args) != 2 || req.Process.Args[0] != "-c" || req.Process.Args[1] != "echo hi" {
				t.Errorf("argv %+v", req.Process)
			}
			if req.Process.Cwd != "/tmp" {
				t.Errorf("cwd %q", req.Process.Cwd)
			}
			if req.Process.Envs["A"] != "1" {
				t.Errorf("envs %+v", req.Process.Envs)
			}
			if req.Stdin {
				t.Error("stdin true without input")
			}
			if req.Tag != "gohan-exec-1" {
				t.Errorf("tag %q", req.Tag)
			}
		})
		defer srv.Close()
		w := testWorkspace(t, emptyServer(t), srv)
		if err := w.SetEnv(ctx, map[string]string{"A": "1"}); err != nil {
			t.Fatalf("SetEnv: %v", err)
		}
		res, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"sh", "-c", "echo hi"}, Cwd: "/tmp"})
		if err != nil {
			t.Fatalf("Exec: %v", err)
		}
		if res.ExitCode != 3 {
			t.Errorf("exit %d", res.ExitCode)
		}
		if string(res.Stdout) != "out-line" || string(res.Stderr) != "err-line" {
			t.Errorf("stdout %q stderr %q", res.Stdout, res.Stderr)
		}
		if res.Truncated {
			t.Error("truncated")
		}
		if res.Seconds < 0 {
			t.Errorf("seconds %f", res.Seconds)
		}
	})

	t.Run("stdin path", func(t *testing.T) {
		var mu sync.Mutex
		var got []string
		stdinDone := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			switch r.URL.Path {
			case "/process.Process/Start":
				req := decodeStartEnvelope(t, body)
				if !req.Stdin {
					t.Error("stdin false with input")
				}
				writeStartResponse(t, w, connectEnvelope(0x00, `{"event":{"start":{"pid":1}}}`))
				f, ok := w.(http.Flusher)
				if !ok {
					t.Fatal("no flusher")
				}
				f.Flush()
				<-stdinDone
				writeStartResponse(t, w,
					connectEnvelope(0x00, `{"event":{"end":{"exitCode":0,"exited":true}}}`),
					connectEnvelope(0x02, `{"metadata":{}}`),
				)
			case "/process.Process/SendInput":
				var in sendInputRequest
				if err := json.Unmarshal(body, &in); err != nil {
					t.Fatalf("decode SendInput: %v", err)
				}
				if string(in.Input.Stdin) != "pipedin" {
					t.Errorf("stdin %q", in.Input.Stdin)
				}
				mu.Lock()
				got = append(got, "SendInput")
				mu.Unlock()
			case "/process.Process/CloseStdin":
				var sel closeStdinRequest
				if err := json.Unmarshal(body, &sel); err != nil {
					t.Fatalf("decode CloseStdin: %v", err)
				}
				if sel.Process.Tag == "" {
					t.Error("empty tag")
				}
				mu.Lock()
				got = append(got, "CloseStdin")
				mu.Unlock()
				close(stdinDone)
			}
		}))
		defer srv.Close()
		w := testWorkspace(t, emptyServer(t), srv)
		res, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"cat"}, Stdin: []byte("pipedin")})
		if err != nil {
			t.Fatalf("Exec: %v", err)
		}
		if res.ExitCode != 0 {
			t.Errorf("exit %d", res.ExitCode)
		}
		mu.Lock()
		defer mu.Unlock()
		if strings.Join(got, ",") != "SendInput,CloseStdin" {
			t.Errorf("unary order %v", got)
		}
	})

	t.Run("start 500 is an error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		w := testWorkspace(t, emptyServer(t), srv)
		if _, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"true"}}); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty argv errors without a request", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		w := testWorkspace(t, emptyServer(t), srv)
		if _, err := w.Exec(ctx, types.ExecRequest{}); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestPutGet(t *testing.T) {
	mux := http.NewServeMux()
	content := []byte("file-bytes")
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Access-Token") != "tok" {
			t.Errorf("access token %q", r.Header.Get("X-Access-Token"))
		}
		switch r.Method {
		case http.MethodGet:
			if r.URL.Query().Get("path") != "/home/x/f.txt" {
				t.Errorf("path %q", r.URL.Query().Get("path"))
			}
			_, _ = w.Write(content)
		case http.MethodPost:
			if r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Errorf("content type %q", r.Header.Get("Content-Type"))
			}
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(body, content) {
				t.Errorf("body %q", body)
			}
			_, _ = w.Write([]byte("[]"))
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	w := testWorkspace(t, emptyServer(t), srv)
	ctx := context.Background()

	if err := w.Put(ctx, "/home/x/f.txt", bytes.NewReader(content)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	rc, err := w.Get(ctx, "/home/x/f.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Errorf("got %q", got)
	}
}

func emptyServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	return srv
}
