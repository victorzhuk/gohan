package gohan

import (
	"context"
	"errors"
	"iter"
	"reflect"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// admissionConv builds a conversation like streamSetup, with an anonymous
// stack, a counted event log and the gated deterministic runtime.
func admissionConv(t *testing.T, log stores.SessionLog, runs stores.Runs, opts ...ConversationOption) (*conversation, *eventGuard, *detRT) {
	t.Helper()
	stack, err := testBuild(AllowAnonymous())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	events := &eventGuard{MemoryEventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))}
	stack.stores = stores.Stores{SessionLog: log}
	rt := &detRT{pre: 3, entered: make(chan struct{}), gate: make(chan struct{})}
	base := append([]ConversationOption{
		WithConversationRuns(runs),
		WithConversationEventLog(events),
	}, opts...)
	conv, err := NewConversation(stack, "chat", rt, base...)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	return conv.(*conversation), events, rt
}

// attachSeed records session s1 owned by t-a/u1 and its run r1.
func attachSeed(t *testing.T, log stores.SessionLog, runs stores.Runs) {
	t.Helper()
	if _, err := log.Append(principalCtx(context.Background()), "s1", 0, userMsg("hi")); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := runs.Start(context.Background(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat"}, stores.LeaseTTL); err != nil {
		t.Fatalf("seed run: %v", err)
	}
}

// drain collects one sequence under a deadline: every tested sequence ends
// on its own, so an exhausted deadline is itself a failure.
func drain(t *testing.T, seq iter.Seq2[stores.Event, error]) ([]stores.Event, []error) {
	t.Helper()
	type collected struct {
		evs  []stores.Event
		errs []error
	}
	done := make(chan collected, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		var out collected
		for ev, err := range seq {
			if err != nil {
				out.errs = append(out.errs, err)
				continue
			}
			out.evs = append(out.evs, ev)
		}
		done <- out
	}()
	select {
	case out := <-done:
		return out.evs, out.errs
	case <-ctx.Done():
		t.Fatalf("sequence did not end within %s", 5*time.Second)
		return nil, nil
	}
}

// attachDeadline bounds one attach sequence in the iterator's own context:
// an attach that never ends fails the test at the deadline instead of
// stranding the reader on a live stream.
func attachDeadline(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// projectAttach adapts the payload-only Attach sequence to the meta shape
// the admission assertions use.
func projectAttach(seq iter.Seq2[types.Event, error]) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		for ev, err := range seq {
			if !yield(stores.Event{Payload: ev}, err) {
				return
			}
		}
	}
}

// compareProjection asserts a payload projection matches the full records
// element for element: every payload survives, no metadata does.
func compareProjection(t *testing.T, evs, full []stores.Event) {
	t.Helper()
	if len(evs) != len(full) {
		t.Fatalf("projection delivered %d events, full records %d, want equal", len(evs), len(full))
	}
	for i := range full {
		want := stores.Event{Payload: full[i].Payload}
		if !reflect.DeepEqual(evs[i], want) {
			t.Fatalf("projected event %d = %+v, want the payload of %+v", i, evs[i], full[i])
		}
	}
}

// oneErrorEventLog serves no events and fails every read once.
type oneErrorEventLog struct {
	stores.EventLog
	err error
}

func (l *oneErrorEventLog) Read(context.Context, string, int64) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		yield(stores.Event{}, l.err)
	}
}

func TestAttachAdmission(t *testing.T) {
	t.Run("identity.attach-requires-session-read", func(t *testing.T) {
		// payloads marks the projection surface: Attach yields payload
		// values only, so its replay is compared against the full records
		// AttachStream delivers.
		surfaces := []struct {
			name     string
			payloads bool
			attach   func(*testing.T, *conversation, context.Context, string, int64) ([]stores.Event, []error)
		}{
			{"AttachStream", false, func(t *testing.T, c *conversation, ctx context.Context, runID string, after int64) ([]stores.Event, []error) {
				return drain(t, c.AttachStream(attachDeadline(t, ctx), runID, after))
			}},
			{"Attach", true, func(t *testing.T, c *conversation, ctx context.Context, runID string, after int64) ([]stores.Event, []error) {
				return drain(t, projectAttach(c.Attach(attachDeadline(t, ctx), runID, after)))
			}},
		}

		seeded := func(t *testing.T) (*sessionGuard, stores.Runs) {
			t.Helper()
			log := &sessionGuard{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
			runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
			attachSeed(t, log, runs)
			return log, runs
		}
		refusals := []struct {
			name string
			run  func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error)
		}{
			{"absent principal", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				return context.Background(), log, runs, "r1", types.ErrNoPrincipal
			}},
			{"cross-tenant", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-b", Subject: "u1"})
				return ctx, log, runs, "r1", types.ErrSessionForbidden
			}},
			{"same-tenant nonowner", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-a", Subject: "u2"})
				return ctx, log, runs, "r1", types.ErrSessionForbidden
			}},
			{"missing session id", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				if _, err := runs.Start(context.Background(), stores.Run{SessionID: "", RunID: "r0", Flow: "chat"}, stores.LeaseTTL); err != nil {
					t.Fatalf("seed run r0: %v", err)
				}
				return principalCtx(context.Background()), log, runs, "r0", types.ErrSessionForbidden
			}},
			{"run lookup fails", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				return principalCtx(context.Background()), log, runs, "no-such-run", stores.ErrRunNotFound
			}},
			{"run read not wired", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				return principalCtx(context.Background()), log, runsNoByID{runs}, "r1", types.ErrSessionForbidden
			}},
			{"owner read not wired", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				return principalCtx(context.Background()), logNoOwner{log}, runs, "r1", types.ErrSessionForbidden
			}},
			{"owner lookup fails", func(t *testing.T) (context.Context, stores.SessionLog, stores.Runs, string, error) {
				log, runs := seeded(t)
				wired := ownerFailLog{MemorySessionLog: log.MemorySessionLog, err: errBoom}
				return principalCtx(context.Background()), wired, runs, "r1", errBoom
			}},
		}

		newReplay := func(t *testing.T, waitEvents bool, extra ...ConversationOption) (*conversation, *detRT, string) {
			t.Helper()
			log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
			runs := stores.NewMemoryRuns(
				stores.WithMemoryRunClock(time.Now),
				stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
					p, ok := types.PrincipalFrom(ctx)
					return types.RunInfo{Principal: p}, ok
				}),
			)
			opts := append([]ConversationOption{Detached()}, extra...)
			conv, _, rt := admissionConv(t, log, runs, opts...)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			start := make(chan streamResult, 1)
			go func() { start <- collectStream(conv.Send(principalCtx(ctx), "s1", userMsg("hi"))) }()
			got := <-start
			if got.err != nil || len(got.evs) != 0 {
				t.Fatalf("detached send = %+v, want no events and no error", got)
			}
			runID := liveRunID(conv, "s1")
			if runID == "" {
				t.Fatal("detached run not tracked")
			}
			<-rt.entered
			if waitEvents {
				waitFor(t, "first three events recorded", func() bool {
					return lenEvents(t, conv, runID) >= 3
				})
			}
			return conv, rt, runID
		}
		finish := func(t *testing.T, conv *conversation, rt *detRT) {
			t.Helper()
			close(rt.gate)
			waitFor(t, "run done recorded", func() bool { return liveRunID(conv, "s1") == "" })
		}

		caller := []struct {
			name string
			ctx  context.Context
		}{
			{"owner", principalCtx(context.Background())},
			{"scoped reader", types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-a", Subject: "u2", Scopes: []string{types.ScopeSessionRead}})},
		}

		for _, surface := range surfaces {
			t.Run(surface.name, func(t *testing.T) {
				for _, tc := range refusals {
					t.Run(tc.name, func(t *testing.T) {
						ctx, log, runs, runID, want := tc.run(t)
						conv, events, _ := admissionConv(t, log, runs)
						evs, errs := surface.attach(t, conv, ctx, runID, 0)
						if len(errs) != 1 || !errors.Is(errs[0], want) {
							t.Fatalf("attach errors = %v, want exactly one %v", errs, want)
						}
						if len(evs) != 0 {
							t.Fatalf("refused attach delivered %+v, want no events", evs)
						}
						if events.reads != 0 {
							t.Fatalf("refused attach read the event log %d times, want none", events.reads)
						}
					})
				}

				for _, c := range caller {
					t.Run(c.name, func(t *testing.T) {
						t.Run("replays in cursor order", func(t *testing.T) {
							conv, rt, runID := newReplay(t, true)
							finish(t, conv, rt)
							evs, errs := surface.attach(t, conv, c.ctx, runID, 0)
							if len(errs) != 0 {
								t.Fatalf("replay errors = %v, want none", errs)
							}
							if len(evs) == 0 {
								t.Fatal("replay delivered no events")
							}
							if !surface.payloads {
								last := int64(0)
								for _, ev := range evs {
									if ev.Meta.Seq <= last {
										t.Fatalf("seq %d after %d, want strictly increasing", ev.Meta.Seq, last)
									}
									last = ev.Meta.Seq
								}
								if _, ok := evs[len(evs)-1].Payload.(Done); !ok {
									t.Fatalf("last payload = %T, want Done", evs[len(evs)-1].Payload)
								}
								return
							}
							full, errs := drain(t, conv.AttachStream(attachDeadline(t, c.ctx), runID, 0))
							if len(errs) != 0 {
								t.Fatalf("full record replay errors = %v, want none", errs)
							}
							compareProjection(t, evs, full)
						})

						t.Run("cursor", func(t *testing.T) {
							conv, rt, runID := newReplay(t, true)
							finish(t, conv, rt)
							evs, errs := surface.attach(t, conv, c.ctx, runID, 1)
							if len(errs) != 0 {
								t.Fatalf("replay after the cursor errors = %v, want none", errs)
							}
							if len(evs) == 0 {
								t.Fatal("replay delivered no events")
							}
							if !surface.payloads {
								if evs[0].Meta.Seq != 2 {
									t.Fatalf("first seq = %d, want 2", evs[0].Meta.Seq)
								}
								return
							}
							full, errs := drain(t, conv.AttachStream(attachDeadline(t, c.ctx), runID, 1))
							if len(errs) != 0 {
								t.Fatalf("full record replay errors = %v, want none", errs)
							}
							if len(full) == 0 {
								t.Fatal("full record replay delivered no events")
							}
							if full[0].Meta.Seq != 2 {
								t.Fatalf("full replay first seq = %d, want 2", full[0].Meta.Seq)
							}
							compareProjection(t, evs, full)
						})

						t.Run("early termination", func(t *testing.T) {
							conv, rt, runID := newReplay(t, true)
							finish(t, conv, rt)
							seq := conv.AttachStream(attachDeadline(t, c.ctx), runID, 0)
							if surface.payloads {
								seq = projectAttach(conv.Attach(attachDeadline(t, c.ctx), runID, 0))
							}
							seen := 0
							var gotErr error
							for _, err := range seq {
								if err != nil {
									gotErr = err
								}
								seen++
								break
							}
							if seen != 1 {
								t.Fatalf("early termination saw %d events, want one", seen)
							}
							if gotErr != nil {
								t.Fatalf("early termination error: %v", gotErr)
							}
						})
					})
				}

				t.Run("one read error", func(t *testing.T) {
					failing := &oneErrorEventLog{EventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)), err: errBoom}
					conv, rt, runID := newReplay(t, false, WithConversationEventLog(failing))
					finish(t, conv, rt)
					evs, errs := surface.attach(t, conv, principalCtx(context.Background()), runID, 0)
					if len(errs) != 1 || !errors.Is(errs[0], errBoom) {
						t.Fatalf("read errors = %v, want exactly one errBoom", errs)
					}
					if len(evs) != 0 {
						t.Fatalf("delivered %+v alongside the read error, want none", evs)
					}
				})
			})
		}
	})
}
