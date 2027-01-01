package agui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// TestRestartReplay proves a run driven by server A stays attachable from
// server B: both servers share the memory stores, so a Last-Event-ID
// reattach on B continues the event sequence A recorded without a gap or
// a duplicate.
func TestRestartReplay(t *testing.T) {
	t.Parallel()

	turn := make(modelTurn, 0, 26)
	for i := range 25 {
		turn = append(turn, types.ModelChunk{Kind: types.DeltaText, Delta: fmt.Sprintf("c%02d", i)})
	}
	turn = append(turn, types.ModelChunk{Finish: types.FinishStop})
	model := &gatedModel{
		profile: types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		turns:   []modelTurn{turn},
		pause:   17,
		gate:    make(chan struct{}),
	}
	f := newFixtureWithModel(t, model, nil)
	release := sync.OnceFunc(func() { close(model.gate) })
	t.Cleanup(release)

	// Server B shares every store with server A and owns only its
	// conversations and HTTP mux.
	srvB, err := NewServer(
		f.factory,
		WithEventLog(f.events),
		WithRuns(f.runs),
		WithCheckpoints(f.cps),
		WithSessionLog(f.sessions),
		WithPrincipal(f.principal),
	)
	if err != nil {
		t.Fatalf("server B: %v", err)
	}
	httpB := httptest.NewServer(srvB.Handler())
	t.Cleanup(httpB.Close)

	first := f.postLive(t, RunAgentInput{
		ThreadID: "s1",
		RunID:    "r1",
		Messages: []Message{{ID: "u1", Role: RoleUser, Content: "long answer"}},
	})
	first.waitID("17")

	req, err := http.NewRequest(http.MethodGet, httpB.URL+"/events?threadId=s1", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Last-Event-ID", "17")
	reconn := startStream(t, req)
	reconn.waitHeaders()

	release()

	// Server A's stream stays open while server B's continuation is judged.
	reconn.waitDone()
	first.waitDone()
	requireFinished(t, reconn.all())
	requireFinished(t, first.all())

	// One recorded event maps onto several frames repeating its id, so the
	// id sequence is judged one entry per event: strictly increasing, above
	// the cursor, never revisited with a gap in between, and contiguous —
	// every id from the first replayed one through the terminal one is seen.
	var prev, seenFrom int64
	seen := map[int64]bool{}
	events := 0
	for _, fr := range reconn.all() {
		if fr.id == "" {
			continue
		}
		seqPart, _, _ := strings.Cut(fr.id, ":")
		v, err := strconv.ParseInt(seqPart, 10, 64)
		if err != nil {
			t.Fatalf("server B frame id %q: %v", fr.id, err)
		}
		if v <= 17 {
			t.Fatalf("server B id %d is not above the Last-Event-ID cursor 17", v)
		}
		if seen[v] {
			if prev == v {
				continue
			}
			t.Fatalf("server B delivered event id %d twice with a gap", v)
		}
		if events > 0 && v < prev {
			t.Fatalf("server B ids not strictly increasing: %d after %d", v, prev)
		}
		if events == 0 {
			seenFrom = v
		}
		seen[v] = true
		prev = v
		events++
	}
	if events == 0 {
		t.Fatal("server B attached stream carried no live events")
	}
	for v := seenFrom; v <= prev; v++ {
		if !seen[v] {
			t.Fatalf("server B replay has a hole: event id %d missing between %d and %d", v, seenFrom, prev)
		}
	}
}
