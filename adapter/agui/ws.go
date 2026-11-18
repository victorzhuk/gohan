package agui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// maxRunInputBytes caps one RunAgentInput frame at the POST /run body limit.
const maxRunInputBytes = 1 << 20

// ServeWebSocket serves one AG-UI run over WebSocket. The first text frame
// carries the RunAgentInput; the run's mapped events follow as text frames,
// and later frames steer the active run.
func (s *Server) ServeWebSocket(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(maxRunInputBytes)

	ctx := gohan.WithPrincipal(r.Context(), *s.principal)
	typ, data, err := c.Read(ctx)
	if err != nil {
		return
	}
	if typ != websocket.MessageText {
		_ = c.Close(websocket.StatusUnsupportedData, "expected text frame")
		return
	}
	in, err := DecodeRunAgentInput(bytes.NewReader(data))
	if err != nil {
		_ = c.Close(websocket.StatusInvalidFramePayloadData, "invalid run input")
		return
	}

	var sendMu sync.Mutex
	send := func(evs ...any) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return wsWrite(c, ctx, evs...)
	}
	// pump maps one event through the stream's mapper, stamps fork
	// metadata and writes the frames; it reports the terminal marker.
	pump := func(st *stream, inputThreadID string, e stores.Event) (bool, error) {
		sendMu.Lock()
		defer sendMu.Unlock()
		terminal := false
		for _, ev := range st.mapper.Map(e.Payload, e.Meta) {
			switch ev.(type) {
			case RunFinished, RunError:
				terminal = true
			}
			if err := wsWrite(c, ctx, s.withThreadMeta(ev, st, inputThreadID)); err != nil {
				return false, err
			}
		}
		return terminal, nil
	}

	st, err := s.open(ctx, in)
	if err != nil {
		_ = send(runErrorFrom(err))
		_ = c.Close(websocket.StatusNormalClosure, "")
		return
	}
	if st.mapper == nil {
		for _, err := range st.events {
			if errors.Is(err, errHandedOff) {
				_ = send(Custom{Type: TypeCustom, Name: "gohan.handed_off"})
				continue
			}
			_ = send(runErrorFrom(err))
		}
		_ = c.Close(websocket.StatusNormalClosure, "")
		return
	}
	if err := send(st.mapper.Begin(s.snapshotFor(ctx, st.threadID))...); err != nil {
		return
	}
	for _, ev := range st.initial {
		_ = send(s.withThreadMeta(ev, st, in.ThreadID))
	}

	go func() {
		defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()
		for e, err := range st.events {
			if err != nil {
				_ = send(runErrorFrom(err))
				return
			}
			terminal, err := pump(st, in.ThreadID, e)
			if err != nil || terminal {
				return
			}
		}
		for _, ev := range st.mapper.Close() {
			_ = send(s.withThreadMeta(ev, st, in.ThreadID))
		}
	}()

	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		next, err := DecodeRunAgentInput(bytes.NewReader(data))
		if err != nil {
			continue
		}
		err = s.steer(ctx, st, next)
		if err == nil {
			continue
		}
		if !errors.Is(err, types.ErrRunNotActive) {
			_ = send(runErrorFrom(err))
			continue
		}
		go func() {
			fresh, err := s.open(ctx, next)
			if err != nil {
				_ = send(runErrorFrom(err))
				return
			}
			if fresh.mapper == nil {
				for _, err := range fresh.events {
					if errors.Is(err, errHandedOff) {
						_ = send(Custom{Type: TypeCustom, Name: "gohan.handed_off"})
						continue
					}
					_ = send(runErrorFrom(err))
				}
				return
			}
			if err := send(fresh.mapper.Begin(s.snapshotFor(ctx, fresh.threadID))...); err != nil {
				return
			}
			for _, ev := range fresh.initial {
				_ = send(s.withThreadMeta(ev, fresh, next.ThreadID))
			}
			for e, err := range fresh.events {
				if err != nil {
					_ = send(runErrorFrom(err))
					return
				}
				terminal, err := pump(fresh, next.ThreadID, e)
				if err != nil || terminal {
					return
				}
			}
			for _, ev := range fresh.mapper.Close() {
				_ = send(s.withThreadMeta(ev, fresh, next.ThreadID))
			}
		}()
	}
}

// wsWrite encodes one batch of wire events and sends each as a text frame.
func wsWrite(c *websocket.Conn, ctx context.Context, evs ...any) error {
	for _, ev := range evs {
		payload, err := Encode(ev)
		if err != nil {
			return fmt.Errorf("agui: encode event: %w", err)
		}
		if err := c.Write(ctx, websocket.MessageText, payload); err != nil {
			return err
		}
	}
	return nil
}
