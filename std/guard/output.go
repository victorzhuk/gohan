package guard

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/redact"
)

// DefaultWindow is the window size the Interactive profile maps to.
const DefaultWindow = 64

// OutputGuard guards the user-facing output of a turn. Guard returns the
// blocks the caller may release, or a *types.GuardBlockedError carrying
// the fallback message.
type OutputGuard interface {
	Name() string
	Guard(ctx context.Context, blocks []types.Block) ([]types.Block, error)
}

// intermediateTurn reports whether a turn consists only of tool calls or
// tool results. Output guards never run on such turns: the user never
// sees them.
func intermediateTurn(blocks []types.Block) bool {
	if len(blocks) == 0 {
		return false
	}
	for _, b := range blocks {
		switch b.(type) {
		case types.ToolUse, types.ToolResult:
		default:
			return false
		}
	}
	return true
}

// Buffered guards the complete answer once before anything is released.
type Buffered struct {
	Inner    guards.Guard
	Fallback guards.Fallback
}

// NewBuffered builds a buffered output guard.
func NewBuffered(inner guards.Guard, fallback guards.Fallback) *Buffered {
	return &Buffered{Inner: inner, Fallback: fallback}
}

// Name reports the decider name recorded by decision observability.
func (b *Buffered) Name() string { return "output-buffered" }

// Guard implements OutputGuard.
func (b *Buffered) Guard(ctx context.Context, blocks []types.Block) ([]types.Block, error) {
	if intermediateTurn(blocks) {
		return blocks, nil
	}
	return release(ctx, b.Inner, blocks, b.Fallback)
}

// Windowed guards an answer window by window: it holds back Window tokens,
// guards each full window before release, and cuts the stream on the first
// Block. A partial window is released after Idle without new chunks. The
// Done(guard_blocked) emission after the fallback message belongs to the
// conversation stream, not to this guard.
type Windowed struct {
	Inner    guards.Guard
	Window   int
	Idle     time.Duration
	Fallback guards.Fallback
	Redactor types.Redactor
	Map      types.RedactionMap
	Counter  redact.Counter
}

// NewWindowed builds a windowed output guard with the given window size.
func NewWindowed(inner guards.Guard, window int, fallback guards.Fallback) *Windowed {
	if window <= 0 {
		window = DefaultWindow
	}
	return &Windowed{Inner: inner, Window: window, Fallback: fallback}
}

// Name reports the decider name recorded by decision observability.
func (w *Windowed) Name() string { return "output-windowed" }

var tokenPattern = regexp.MustCompile(`<gohan:[^<>]*>`)

const tokenPrefix = "<gohan:"

// partialTokenPrefix returns the longest suffix of s that is a proper prefix
// of tokenPrefix, so a token split across chunks is never released early.
func partialTokenPrefix(s string) string {
	max := len(tokenPrefix) - 1
	if len(s) < max {
		max = len(s)
	}
	for n := max; n > 0; n-- {
		if strings.HasPrefix(tokenPrefix, s[len(s)-n:]) {
			return s[len(s)-n:]
		}
	}
	return ""
}

// GuardStream consumes chunks, guards and emits them window by window, and
// emits the fallback message before returning a *types.GuardBlockedError.
func (w *Windowed) GuardStream(ctx context.Context, chunks <-chan types.Text, emit func(types.Text) error) error {
	const (
		flushWindow = iota
		flushIdle
		flushFinal
	)
	var pending []types.Text
	carry := ""
	count := 0
	var timer *time.Timer
	armed := false
	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		armed = false
	}
	if w.Idle > 0 {
		timer = time.NewTimer(w.Idle)
		stopTimer()
		defer stopTimer()
	}
	armTimer := func() {
		if timer == nil {
			return
		}
		stopTimer()
		timer.Reset(w.Idle)
		armed = true
	}
	emitBlock := func(b types.Block) error {
		txt, ok := b.(types.Text)
		if !ok {
			return fmt.Errorf("output guard cannot emit %T block", b)
		}
		return emit(txt)
	}
	flush := func(mode int) error {
		if len(pending) == 0 && carry == "" {
			return nil
		}
		var text strings.Builder
		text.WriteString(carry)
		for _, t := range pending {
			text.WriteString(t.Text)
		}
		pending = nil
		count = 0
		value := text.String()
		carry = ""
		if w.Redactor != nil {
			carryToken := ""
			if strings.Contains(value, tokenPrefix) {
				var b strings.Builder
				b.Grow(len(value))
				cursor := 0
				for {
					rel := strings.Index(value[cursor:], tokenPrefix)
					if rel < 0 {
						b.WriteString(value[cursor:])
						break
					}
					start := cursor + rel
					sep := strings.IndexAny(value[start+len(tokenPrefix):], "<>")
					if sep < 0 {
						b.WriteString(value[cursor:start])
						if mode != flushFinal {
							carryToken = value[start:]
						} else {
							redact.UnknownToken(w.Counter, ctx)
						}
						break
					}
					sep += start + len(tokenPrefix)
					if value[sep] == '<' {
						b.WriteString(value[cursor:start])
						cursor = sep
						continue
					}
					b.WriteString(value[cursor : sep+1])
					cursor = sep + 1
				}
				value = b.String()
			}
			if carryToken != "" {
				carry = carryToken
			} else if suffix := partialTokenPrefix(value); suffix != "" && mode != flushFinal {
				carry = suffix
				value = value[:len(value)-len(suffix)]
			}
		}
		if value == "" {
			return nil
		}
		blocks := []types.Block{types.Text{Text: value}}
		if w.Redactor != nil {
			if len(w.Map.Entries) != 0 {
				var err error
				blocks, err = w.Redactor.Rehydrate(ctx, blocks, w.Map)
				if err != nil {
					return err
				}
			}
			for i, b := range blocks {
				txt, ok := b.(types.Text)
				if !ok {
					continue
				}
				matches := tokenPattern.FindAllString(txt.Text, -1)
				for _, token := range matches {
					if _, ok := w.Map.Entries[token]; !ok {
						txt.Text = strings.ReplaceAll(txt.Text, token, "")
						redact.UnknownToken(w.Counter, ctx)
					}
				}
				blocks[i] = txt
			}
		}
		blocks, err := release(ctx, w.Inner, blocks, w.Fallback)
		if err != nil {
			var gbe *types.GuardBlockedError
			if errors.As(err, &gbe) && gbe.Fallback.Blocks != nil {
				for _, b := range gbe.Fallback.Blocks {
					if err := emitBlock(b); err != nil {
						return err
					}
				}
			}
			return err
		}
		for _, b := range blocks {
			if err := emitBlock(b); err != nil {
				return err
			}
		}
		return nil
	}
	for {
		var timerC <-chan time.Time
		if armed {
			timerC = timer.C
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timerC:
			armed = false
			if err := flush(flushIdle); err != nil {
				return err
			}
		case chunk, ok := <-chunks:
			if !ok {
				return flush(flushFinal)
			}
			if w.Redactor != nil && carry != "" {
				chunk.Text = carry + chunk.Text
				carry = ""
			}
			pending = append(pending, chunk)
			count += tokenCount(chunk.Text)
			armTimer()
			if count >= w.Window {
				if err := flush(flushWindow); err != nil {
					return err
				}
				if len(pending) == 0 && carry == "" {
					stopTimer()
				}
			}
		}
	}
}

func tokenCount(s string) int { return len(strings.Fields(s)) }

// release decides on the given blocks: a Pass releases them unchanged, a
// Rewrite releases the replacement, and a Block emits nothing and fails
// with the guarded error carrying the fallback message.
func release(ctx context.Context, inner guards.Guard, blocks []types.Block, fallback guards.Fallback) ([]types.Block, error) {
	if inner == nil {
		return blocks, nil
	}
	d, err := inner.Decide(ctx, guards.GuardInput{Stage: types.StageOutput, Blocks: blocks})
	if err != nil {
		gbe := guards.BlockedFromError(types.StageOutput, err)
		if fallback != nil {
			gbe.Fallback = fallback(ctx, gbe)
		}
		return nil, gbe
	}
	if guards.Undecided(d) {
		d.Value.Action = guards.Block
		d.Value.Reason = "undecided guard verdict"
	}
	switch d.Value.Action {
	case guards.Block:
		gbe := &types.GuardBlockedError{Stage: types.StageOutput, Reason: d.Value.Reason}
		if fallback != nil {
			gbe.Fallback = fallback(ctx, gbe)
		}
		return nil, gbe
	case guards.Rewrite:
		return d.Value.Blocks, nil
	case guards.Pass:
		return blocks, nil
	default:
		return nil, fmt.Errorf("unknown guard action %d", d.Value.Action)
	}
}
