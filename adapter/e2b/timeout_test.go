package e2b

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func TestExecTimeoutKill(t *testing.T) {
	var signalled atomic.Bool
	holdOpen := false
	var wantTag atomic.Value
	wantTag.Store("gohan-exec-1")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/process.Process/Start":
			writeStartResponse(t, w, connectEnvelope(0x00, `{"event":{"start":{"pid":9}}}`))
			f, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("no flusher")
			}
			f.Flush()
			for {
				if signalled.Load() {
					if holdOpen {
						// Keep the stream open without events to force
						// the grace window to expire.
						<-r.Context().Done()
						return
					}
					writeStartResponse(t, w,
						connectEnvelope(0x00, `{"event":{"end":{"exitCode":137,"exited":true,"status":"KILLED"}}}`),
						connectEnvelope(0x02, `{"metadata":{}}`),
					)
					return
				}
				writeStartResponse(t, w, connectEnvelope(0x00, `{"event":{"data":{"stdout":"dGlja3M="}}}`))
				f.Flush()
				time.Sleep(10 * time.Millisecond)
			}
		case "/process.Process/SendSignal":
			body, _ := io.ReadAll(r.Body)
			want := `{"process":{"tag":"` + wantTag.Load().(string) + `"},"signal":"SIGNAL_SIGKILL"}`
			if string(body) != want {
				t.Errorf("SendSignal body %s want %s", body, want)
			}
			signalled.Store(true)
		}
	}))
	defer srv.Close()
	w := testWorkspace(t, emptyServer(t), srv)
	ctx := context.Background()

	t.Run("end after kill returns a result", func(t *testing.T) {
		signalled.Store(false)
		holdOpen = false
		wantTag.Store("gohan-exec-1")
		begin := time.Now()
		res, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"yes"}, Timeout: 100 * time.Millisecond})
		if err != nil {
			t.Fatalf("Exec: %v", err)
		}
		if res.ExitCode != 137 || res.Truncated {
			t.Errorf("result %+v", res)
		}
		if elapsed := time.Since(begin); elapsed > time.Second {
			t.Errorf("elapsed %s", elapsed)
		}
	})

	t.Run("no end after kill times out", func(t *testing.T) {
		signalled.Store(false)
		holdOpen = true
		wantTag.Store("gohan-exec-2")
		begin := time.Now()
		_, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"yes"}, Timeout: 100 * time.Millisecond})
		if err == nil {
			t.Fatal("expected timeout error")
		}
		if got := err.Error(); got != "gohan/e2b: exec: timeout after 100ms: no exit event" {
			t.Errorf("err %q", got)
		}
		if elapsed := time.Since(begin); elapsed > 4*time.Second {
			t.Errorf("elapsed %s", elapsed)
		}
	})
}
