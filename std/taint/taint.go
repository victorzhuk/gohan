package taint

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/victorzhuk/gohan/core/types"
)

type TaintPolicy struct {
	ToExfil        types.TaintAction
	ToSideEffect   types.TaintAction
	ToReadOnly     types.TaintAction
	MinMatch       int
	MaxWindowBytes int
}

func Default() TaintPolicy {
	return TaintPolicy{
		ToExfil:        types.TaintDeny,
		ToSideEffect:   types.TaintAsk,
		ToReadOnly:     types.TaintAllow,
		MinMatch:       16,
		MaxWindowBytes: 262144,
	}
}

var ErrInvalidPolicy = errors.New("taint: invalid policy")

const defaultMaxWindowBytes = 262144

func New(policy TaintPolicy, tel types.Telemetry) (types.TaintHook, error) {
	for _, a := range []types.TaintAction{policy.ToExfil, policy.ToSideEffect, policy.ToReadOnly} {
		if a < types.TaintAllow || a > types.TaintDeny {
			return nil, ErrInvalidPolicy
		}
	}
	if policy.MinMatch < 1 {
		return nil, ErrInvalidPolicy
	}
	if policy.MaxWindowBytes < 0 {
		return nil, ErrInvalidPolicy
	}
	cap := policy.MaxWindowBytes
	if cap == 0 {
		cap = defaultMaxWindowBytes
	}
	cache := &windowCache{}
	return func(ctx context.Context, spec types.ToolSpec, args jsontext.Value) (types.TaintAction, []types.ArgTaint) {
		return evaluate(ctx, policy, cap, tel, spec, args, cache)
	}, nil
}

// windowCache holds the rolling index for the current untrusted window.
// The hook is shared across turns and runs, so the cache is validated by
// the window's segment contents: identical contents reuse the index, and
// a new untrusted block changes the contents and rebuilds it.
type windowCache struct {
	mu    sync.Mutex
	raw   []segment
	trunc []segment
	index secretIndex
}

func (c *windowCache) resolve(ctx context.Context, raw []segment, cap int, tel types.Telemetry, width int) ([]segment, secretIndex) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sameSegments(c.raw, raw) {
		return c.trunc, c.index
	}
	snapshot := slices.Clone(raw)
	trunc := truncateSegments(ctx, raw, cap, tel)
	idx := newSecretIndex(trunc, width)
	c.raw = snapshot
	c.trunc = trunc
	c.index = idx
	return trunc, idx
}

func sameSegments(a, b []segment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].origin != b[i].origin || a[i].text != b[i].text {
			return false
		}
	}
	return true
}

func evaluate(ctx context.Context, policy TaintPolicy, cap int, tel types.Telemetry, spec types.ToolSpec, args jsontext.Value, cache *windowCache) (types.TaintAction, []types.ArgTaint) {
	blocks, ok := types.TaintWindowFrom(ctx)
	if !ok {
		return types.TaintAllow, nil
	}
	blocks = afterLastUser(blocks)
	var segments []segment
	for _, b := range blocks {
		if o := b.BlockOrigin(); o.Kind == types.OriginSystem || o.Kind == types.OriginUser {
			continue
		}
		collectSegments(&segments, b, types.Origin{})
	}
	segments = slices.DeleteFunc(segments, func(s segment) bool {
		return s.origin.Kind == types.OriginSystem || s.origin.Kind == types.OriginUser
	})
	_, idx := cache.resolve(ctx, segments, cap, tel, policy.MinMatch)
	var taints []types.ArgTaint
	for path, value := range argStrings(args) {
		for _, s := range idx.match(value) {
			taints = append(taints, types.ArgTaint{Arg: path, Origins: []types.Origin{s.origin}, Match: value})
		}
	}
	// Sort the report by argument path: consumers surface taints[0] as the deny reason, which must not follow map iteration order.
	slices.SortStableFunc(taints, func(a, b types.ArgTaint) int { return strings.Compare(a.Arg, b.Arg) })
	if len(taints) == 0 {
		return types.TaintAllow, nil
	}
	action := policy.ToReadOnly
	if spec.Capabilities.Exfil {
		action = policy.ToExfil
	} else if spec.Effect == types.SideEffect || spec.Effect == types.Idempotent {
		action = policy.ToSideEffect
	}
	switch action {
	case types.TaintDeny:
		if tel != nil {
			tel.Count(ctx, "gohan.taint.denied", 1, types.String("tool", spec.Name))
		}
	case types.TaintAsk:
		if tel != nil {
			tel.Count(ctx, "gohan.taint.asked", 1, types.String("tool", spec.Name))
		}
	}
	return action, taints
}

func afterLastUser(blocks []types.Block) []types.Block {
	start := 0
	for i, b := range blocks {
		if b.BlockOrigin().Kind == types.OriginUser {
			start = i + 1
		}
	}
	return blocks[start:]
}

func truncateSegments(ctx context.Context, segments []segment, cap int, tel types.Telemetry) []segment {
	total := 0
	for _, s := range segments {
		total += len(s.text)
	}
	if total <= cap {
		return segments
	}
	if tel != nil {
		tel.Count(ctx, "gohan.taint.window_truncated", 1)
	}
	start := 0
	for total > cap && len(segments)-start > 1 {
		total -= len(segments[start].text)
		start++
	}
	segments = segments[start:]
	if len(segments) == 1 && len(segments[0].text) > cap {
		segments[0].text = segments[0].text[len(segments[0].text)-cap:]
	}
	return segments
}

type secretIndex struct {
	width    int
	long     int
	segments []segment
	first    map[uint64]uint32
	shared   map[uint64][]uint32
}

const secretHashBase uint64 = 0x100000001b3

func newSecretIndex(segments []segment, width int) secretIndex {
	idx := secretIndex{width: width, segments: segments}
	if width < 1 || len(segments) == 0 {
		return idx
	}
	windows := 0
	for i := range segments {
		if len(segments[i].text) >= width {
			idx.long++
			windows += len(segments[i].text) - width + 1
		}
	}
	if windows == 0 {
		return idx
	}
	idx.first = make(map[uint64]uint32, windows)
	pow := windowPower(width)
	for i := range segments {
		text := segments[i].text
		if len(text) < width {
			continue
		}
		seg := uint32(i)
		h := windowHash(text[:width])
		idx.add(h, seg)
		for j := width; j < len(text); j++ {
			h = (h-uint64(text[j-width])*pow)*secretHashBase + uint64(text[j])
			idx.add(h, seg)
		}
	}
	return idx
}

// add records the segment holding one window hash. The first segment is
// inline; shared fragments keep the remaining segments in order, so a
// candidate hit resolves its segments without rescanning the window.
func (idx *secretIndex) add(h uint64, seg uint32) {
	prev, ok := idx.first[h]
	if !ok {
		idx.first[h] = seg
		return
	}
	if prev == seg {
		return
	}
	list := idx.shared[h]
	if list == nil {
		list = []uint32{prev}
	}
	for _, existing := range list {
		if existing == seg {
			return
		}
	}
	if idx.shared == nil {
		idx.shared = make(map[uint64][]uint32, 8)
	}
	idx.shared[h] = append(list, seg)
}

func windowHash(s string) uint64 {
	var h uint64
	for i := range len(s) {
		h = h*secretHashBase + uint64(s[i])
	}
	return h
}

func windowPower(width int) uint64 {
	p := uint64(1)
	for i := 1; i < width; i++ {
		p *= secretHashBase
	}
	return p
}

func (idx secretIndex) match(value string) []segment {
	if value == "" || len(idx.segments) == 0 || idx.width < 1 {
		return nil
	}
	if len(value) < idx.width {
		var out []segment
		for _, s := range idx.segments {
			if s.text == value {
				out = append(out, s)
			}
		}
		return out
	}
	if len(idx.first) == 0 {
		return nil
	}
	seen := make([]bool, len(idx.segments))
	out := make([]segment, 0, idx.long)
	verify := func(fragment string, h uint64) bool {
		first, ok := idx.first[h]
		if !ok {
			return false
		}
		if shared := idx.shared[h]; shared != nil {
			for _, seg := range shared {
				if seen[seg] || !strings.Contains(idx.segments[seg].text, fragment) {
					continue
				}
				seen[seg] = true
				out = append(out, idx.segments[seg])
			}
		} else if !seen[first] && strings.Contains(idx.segments[first].text, fragment) {
			seen[first] = true
			out = append(out, idx.segments[first])
		}
		return len(out) == idx.long
	}
	h := windowHash(value[:idx.width])
	if verify(value[:idx.width], h) {
		return out
	}
	pow := windowPower(idx.width)
	for i := idx.width; i < len(value); i++ {
		h = (h-uint64(value[i-idx.width])*pow)*secretHashBase + uint64(value[i])
		if verify(value[i-idx.width+1:i+1], h) {
			return out
		}
	}
	return out
}

type segment struct {
	text   string
	origin types.Origin
}

// collectSegments flattens one window block to (text, origin) segments. A
// nested block carrying its own origin anchors its subtree to that origin;
// blocks without one inherit the enclosing origin.
func collectSegments(out *[]segment, b types.Block, inherited types.Origin) {
	o := inherited
	if bo := b.BlockOrigin(); bo != (types.Origin{}) {
		o = bo
	}
	var content []types.Block
	switch b := b.(type) {
	case types.ToolResult:
		content = b.Content
	case types.Document:
		content = b.Content
	case types.Text:
		*out = append(*out, segment{text: b.Text, origin: o})
		return
	case types.Reasoning:
		*out = append(*out, segment{text: b.Text, origin: o})
		return
	default:
		return
	}
	for _, c := range content {
		collectSegments(out, c, o)
	}
}

func argStrings(args jsontext.Value) map[string]string {
	out := make(map[string]string)
	if len(args) == 0 {
		return out
	}
	var v any
	if err := json.Unmarshal(args, &v); err != nil {
		out["args"] = string(args)
		return out
	}
	walkArgs("", v, out)
	return out
}

func walkArgs(path string, v any, out map[string]string) {
	switch v := v.(type) {
	case string:
		out[path] = v
	case map[string]any:
		for k, child := range v {
			p := k
			if path != "" {
				p = path + "." + k
			}
			walkArgs(p, child, out)
		}
	case []any:
		for i, child := range v {
			walkArgs(path+"["+strconv.Itoa(i)+"]", child, out)
		}
	}
}
