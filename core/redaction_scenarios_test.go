package gohan

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/guard"
	"github.com/victorzhuk/gohan/std/redact"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

type scenarioDetector struct{}

func (scenarioDetector) Detect(_ context.Context, blocks []types.Block) ([]types.Span, error) {
	var spans []types.Span
	for i, block := range blocks {
		text, ok := block.(types.Text)
		if !ok {
			continue
		}
		for _, entity := range []string{"Ada Lovelace", "Anna Petrova"} {
			start := strings.Index(text.Text, entity)
			if start >= 0 {
				spans = append(spans, types.Span{Block: i, Start: start, End: start + len(entity), Kind: types.EntityPerson})
			}
		}
	}
	return spans, nil
}

func scenarioRedactor() *redact.Redactor {
	return redact.New(redact.KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
}

func scenarioPolicy() types.RedactionPolicy {
	return types.RedactionPolicy{Detectors: []types.Detector{scenarioDetector{}}}
}

type regionEventLog struct {
	stores.EventLog
	region string
}

func (s regionEventLog) Region() string { return s.region }

type regionOutputStore struct {
	stores.OutputStore
	region string
}

func (s regionOutputStore) Region() string { return s.region }

type regionNotes struct {
	stores.NotesStore
	region string
}

func (s regionNotes) Region() string { return s.region }

type regionFeedback struct {
	stores.FeedbackStore
	region string
}

func (s regionFeedback) Region() string { return s.region }

type regionAudit struct {
	stores.AuditLog
	region string
}

func (s regionAudit) Region() string { return s.region }

type regionlessEventLog struct{ stores.EventLog }

type regionlessOutputStore struct{ stores.OutputStore }

type regionlessNotes struct{ stores.NotesStore }

type regionlessFeedback struct{ stores.FeedbackStore }

type regionlessAudit struct{ stores.AuditLog }

func scenarioResidencyStores(region string) stores.Stores {
	return stores.Stores{
		SessionLog:    stores.NewMemorySessionLog(stores.WithMemorySessionRegion(region), stores.WithSessionPrincipals(types.PrincipalFrom)),
		Runs:          stores.NewMemoryRuns(stores.WithMemoryRunRegion(region)),
		Checkpoints:   stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRegion(region)),
		OutputStore:   regionOutputStore{OutputStore: stores.NewMemoryOutputs(), region: region},
		EventLog:      regionEventLog{EventLog: stores.NewMemoryEventLog(), region: region},
		Notes:         regionNotes{NotesStore: stores.NewMemoryNotes(), region: region},
		Feedback:      regionFeedback{FeedbackStore: stores.NewMemoryFeedback(), region: region},
		Audit:         regionAudit{AuditLog: stores.NewMemoryAuditLog(), region: region},
		Journal:       stores.NewMemoryJournal(stores.WithMemoryJournalRegion(region)),
		RedactionMaps: stores.NewMemoryRedactionMaps(stores.WithMemoryRedactionMapsRegion(region)),
	}
}

func TestRedactionScenarios(t *testing.T) {
	t.Run("redaction.pseudonym-stable-within-session", func(t *testing.T) {
		redactor := scenarioRedactor()
		ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
		store := stores.NewMemoryRedactionMaps()
		assemble := nativeAssemble("chat", chains.PromptSet{}, func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{Messages: append([]types.Message(nil), in.Input...)}, nil
		}, redactor, scenarioPolicy(), store, blobAssembly{})
		var token string
		for _, turn := range []string{"Anna Petrova", "other", "other", "Anna Petrova"} {
			req, err := assemble(ctx, types.AssembleInput{Run: types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}}, Input: []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: turn}}}}})
			if err != nil {
				t.Fatal(err)
			}
			got := req.Messages[0].Blocks[0].(types.Text).Text
			if turn == "Anna Petrova" {
				if token != "" && token != got {
					t.Fatalf("token changed: %q != %q", token, got)
				}
				token = got
				if strings.Contains(got, turn) {
					t.Fatalf("model received raw entity: %q", got)
				}
			}
		}
		history, err := store.Get(ctx, "t1", "s1")
		if err != nil {
			t.Fatal(err)
		}
		if history.Entries[token].Value != "Anna Petrova" {
			t.Fatalf("map entry = %+v", history.Entries[token])
		}
	})

	t.Run("redaction.streaming-rehydration", func(t *testing.T) {
		redactor := scenarioRedactor()
		ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
		blocks, mapping, err := redactor.Redact(ctx, []types.Block{types.Text{Text: "Anna Petrova"}}, scenarioPolicy())
		if err != nil {
			t.Fatal(err)
		}
		token := blocks[0].(types.Text).Text
		chunks := make(chan types.Text, 2)
		chunks <- types.Text{Text: token[:len(token)/2]}
		chunks <- types.Text{Text: token[len(token)/2:]}
		close(chunks)
		w := guard.NewWindowed(nil, 1, nil)
		w.Redactor, w.Map = redactor, mapping
		var got strings.Builder
		if err := w.GuardStream(ctx, chunks, func(out types.Text) error { got.WriteString(out.Text); return nil }); err != nil {
			t.Fatal(err)
		}
		if got.String() != "Anna Petrova" {
			t.Fatalf("client output = %q", got.String())
		}
	})

	t.Run("redaction.hallucinated-token-dropped", func(t *testing.T) {
		counter := &scenarioCounter{}
		w := guard.NewWindowed(nil, 1, nil)
		w.Redactor, w.Counter = scenarioRedactor(), counter
		chunks := make(chan types.Text, 1)
		chunks <- types.Text{Text: "<gohan:invented>"}
		close(chunks)
		var got strings.Builder
		if err := w.GuardStream(context.Background(), chunks, func(out types.Text) error { got.WriteString(out.Text); return nil }); err != nil {
			t.Fatal(err)
		}
		if got.String() != "" || counter.n != 1 {
			t.Fatalf("output=%q unknown count=%d", got.String(), counter.n)
		}
	})

	t.Run("guards.redaction", func(t *testing.T) {
		redactor := scenarioRedactor()
		input := []types.Block{types.Text{Text: "Book for Ada Lovelace"}}
		decision, err := guard.NewRedactionGuard(redactor, scenarioPolicy()).Decide(context.Background(), guards.GuardInput{Stage: types.StageInput, Blocks: input})
		if err != nil {
			t.Fatal(err)
		}
		if decision.Value.Action != guards.Rewrite {
			t.Fatalf("action = %v", decision.Value.Action)
		}
		got := decision.Value.Blocks[0].(types.Text).Text
		if strings.Contains(got, "Ada Lovelace") {
			t.Fatalf("rewritten input contains entity: %q", got)
		}
	})

	t.Run("redaction.native-history-and-checkpoint", func(t *testing.T) {
		redactor := scenarioRedactor()
		maps := stores.NewMemoryRedactionMaps()
		log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
		cps := stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		)
		lookup := gohantest.NewFakeTool("lookup", gohantest.WithToolResult(types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: "Found Ada Lovelace"}},
		}))
		book := gohantest.NewFakeTool("book", gohantest.WithToolSpec(func(spec *types.ToolSpec) {
			spec.Effect = types.SideEffect
		}))
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			gohantest.Text("Reply for Anna Petrova"),
			gohantest.ToolCall("lookup", map[string]any{"id": "l1"}),
			gohantest.Text("looked up"),
			gohantest.ToolCall("book", map[string]any{"guest": "Ada Lovelace"}),
		)
		stack, err := testBuild(
			WithStores(stores.Stores{
				SessionLog:    log,
				Runs:          runs,
				Checkpoints:   cps,
				RedactionMaps: maps,
			}),
			WithModels(model),
			WithRedactor(redactor),
			WithRedactionPolicy(scenarioPolicy()),
			WithNativeAgent(NativeSpec{
				Request: FlowRequest{Name: "chat"},
				Profile: "native",
				Tools:   []types.Tool{lookup, book},
				Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
					return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
				},
			}),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		conv, err := NewNativeConversation(stack, "chat",
			WithConversationRuns(runs),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
			WithConversationCheckpoints(cps),
			WithConversationApprovalPolicy(nrrAllowPolicy{}),
		)
		if err != nil {
			t.Fatalf("NewNativeConversation: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"})
		var token types.ResumeToken
		for _, text := range []string{"first", "lookup", "book"} {
			for ev, err := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}) {
				if err != nil {
					t.Fatalf("Send %q: %v", text, err)
				}
				if susp, ok := ev.(types.Suspended); ok {
					token = susp.Token
				}
			}
		}
		if token == "" {
			t.Fatal("Send: no suspension")
		}
		history, err := log.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("load history: %v", err)
		}
		var histBuf strings.Builder
		histEncoder := json.NewEncoder(&histBuf)
		histEncoder.SetEscapeHTML(false)
		if err := histEncoder.Encode(history.Messages); err != nil {
			t.Fatalf("encode history: %v", err)
		}
		histJSON := []byte(histBuf.String())
		redactionMap, err := maps.Get(ctx, "t1", "s1")
		if err != nil {
			t.Fatalf("load redaction map: %v", err)
		}
		tokens := make(map[string]string, len(redactionMap.Entries))
		for entryToken, entity := range redactionMap.Entries {
			tokens[entity.Value] = entryToken
		}
		for _, entity := range []string{"Anna Petrova", "Ada Lovelace"} {
			if tokens[entity] == "" {
				t.Fatalf("redaction map missing %q: %+v", entity, redactionMap.Entries)
			}
			if strings.Contains(string(histJSON), entity) {
				t.Fatalf("history contains raw entity %q: %s", entity, histJSON)
			}
		}
		if !strings.Contains(string(histJSON), tokens["Anna Petrova"]) {
			t.Fatalf("history lacks the model reply token: %s", histJSON)
		}
		if !strings.Contains(string(histJSON), tokens["Ada Lovelace"]) {
			t.Fatalf("history lacks the tool result token: %s", histJSON)
		}
		lookupCalls := map[string]bool{}
		for _, msg := range history.Messages {
			for _, block := range msg.Blocks {
				if use, ok := block.(types.ToolUse); ok && use.Name == "lookup" {
					lookupCalls[use.ID] = true
				}
			}
		}
		if len(lookupCalls) == 0 {
			t.Fatalf("history lacks a lookup tool call id: %s", histJSON)
		}
		var modelReply, lookupResult string
		for _, msg := range history.Messages {
			for _, block := range msg.Blocks {
				switch b := block.(type) {
				case types.Text:
					if msg.Role == types.RoleAssistant && strings.Contains(b.Text, tokens["Anna Petrova"]) && !strings.Contains(b.Text, "Anna Petrova") {
						modelReply = b.Text
					}
				case types.ToolResult:
					if lookupCalls[b.ID] {
						lookupResult = historyBlockText(b)
					}
				}
			}
		}
		if modelReply == "" || strings.Contains(modelReply, "Anna Petrova") {
			t.Fatalf("assistant reply = %q, want token %q", modelReply, tokens["Anna Petrova"])
		}
		if lookupResult == "" || strings.Contains(lookupResult, "Ada Lovelace") || !strings.Contains(lookupResult, tokens["Ada Lovelace"]) {
			t.Fatalf("lookup result by call id = %q, want token %q", lookupResult, tokens["Ada Lovelace"])
		}
		cp, err := cps.Peek(context.Background(), token)
		if err != nil {
			t.Fatalf("Peek: %v", err)
		}
		env, _, err := decodeCheckpoint(cp, runtime.NewNative(), "chat")
		if err != nil {
			t.Fatalf("decode checkpoint: %v", err)
		}
		stateJSON, err := json.Marshal(env.State)
		if err != nil {
			t.Fatalf("marshal checkpoint state: %v", err)
		}
		approvalJSON, err := json.Marshal(env.Approvals)
		if err != nil {
			t.Fatalf("marshal checkpoint approvals: %v", err)
		}
		checkpointParts := []string{string(cp.Data), string(stateJSON), string(env.State.Backend), string(approvalJSON)}
		for _, entity := range []string{"Anna Petrova", "Ada Lovelace"} {
			for i, part := range checkpointParts {
				if at := strings.Index(part, entity); at >= 0 {
					start := max(0, at-80)
					t.Fatalf("checkpoint part %d contains raw entity %q: %s", i, entity, part[start:min(len(part), at+len(entity)+80)])
				}
			}
		}
		if len(env.State.Pending) == 0 {
			t.Fatal("checkpoint has no pending call")
		}
		if !strings.Contains(string(env.State.Pending[0].Args), tokens["Ada Lovelace"]) {
			t.Fatalf("pending call args = %s, want token %q", env.State.Pending[0].Args, tokens["Ada Lovelace"])
		}
		if len(env.Approvals) != 1 || !strings.Contains(string(env.Approvals[0].Call.Args), tokens["Ada Lovelace"]) {
			t.Fatalf("approval call args = %+v, want token %q", env.Approvals, tokens["Ada Lovelace"])
		}
		if !strings.Contains(string(env.State.Backend), strings.Trim(tokens["Ada Lovelace"], "<>")) {
			t.Fatalf("checkpoint backend = %s, want token %q", env.State.Backend, tokens["Ada Lovelace"])
		}

		deliveryCtx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"})
		firstCall := []types.ToolUse{{ID: "call-1", Name: "lookup", Args: json.RawMessage(`{"id":"l1"}`)}}
		directRT := &redactionDeliveryRuntime{
			firstPending: firstCall,
			nextPending:  []types.ToolUse{{ID: "call-2", Name: "lookup", Args: json.RawMessage(`{"guest":"Ada Lovelace"}`)}},
		}
		directLog := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		directRuns := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
		directCps := stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		)
		directMaps := stores.NewMemoryRedactionMaps()
		directStack := redactionDeliveryStack(t, directRT, directLog, directRuns, directCps, directMaps)
		directConv, err := NewConversation(directStack, "chat", directRT,
			WithConversationRuns(directRuns),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
			WithConversationCheckpoints(directCps),
		)
		if err != nil {
			t.Fatalf("NewConversation delivery: %v", err)
		}
		var directFirst types.ResumeToken
		for ev, err := range directConv.Send(deliveryCtx, "direct", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "start"}}}) {
			if err != nil {
				t.Fatalf("Send delivery: %v", err)
			}
			if susp, ok := ev.(types.Suspended); ok {
				directFirst = susp.Token
			}
		}
		if directFirst == "" {
			t.Fatal("direct delivery: Send suspended without a token")
		}
		var directNext types.ResumeToken
		for ev, err := range directConv.Resume(deliveryCtx, directFirst, Deliver(json.RawMessage("direct Ada Lovelace"))) {
			if err != nil {
				t.Fatalf("Resume delivery: %v", err)
			}
			if susp, ok := ev.(types.Suspended); ok {
				directNext = susp.Token
			}
		}
		if directNext == "" {
			t.Fatal("direct delivery: Resume suspended without a token")
		}
		directCP, err := directCps.Peek(context.Background(), directNext)
		if err != nil {
			t.Fatalf("direct delivery Peek: %v", err)
		}
		assertRedactedDeliveryPersistence(t, directLog, directMaps, directCP, directRT, deliveryCtx, "direct", "call-1", "Ada Lovelace", "Ada Lovelace")

		recoverRT := &redactionDeliveryRuntime{
			firstPending: firstCall,
			nextPending:  []types.ToolUse{{ID: "call-2", Name: "lookup", Args: json.RawMessage(`{"guest":"Anna Petrova"}`)}},
		}
		recoverLog := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		recoverRuns := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
		recoverCps := stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
			stores.WithMemoryCheckpointRuns(recoverRuns),
		)
		recoverMaps := stores.NewMemoryRedactionMaps()
		recoverStack := redactionDeliveryStack(t, recoverRT, recoverLog, recoverRuns, recoverCps, recoverMaps)
		recoverConv, err := NewConversation(recoverStack, "chat", recoverRT,
			WithConversationRuns(recoverRuns),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
			WithConversationCheckpoints(recoverCps),
		)
		if err != nil {
			t.Fatalf("NewConversation recovered delivery: %v", err)
		}
		var recoverFirst types.ResumeToken
		for ev, err := range recoverConv.Send(deliveryCtx, "recovered", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "start"}}}) {
			if err != nil {
				t.Fatalf("Send recovered delivery: %v", err)
			}
			if susp, ok := ev.(types.Suspended); ok {
				recoverFirst = susp.Token
			}
		}
		if recoverFirst == "" {
			t.Fatal("recovered delivery: Send suspended without a token")
		}
		sessionRuns, err := recoverRuns.SessionRuns(deliveryCtx, "recovered")
		if err != nil || len(sessionRuns) == 0 {
			t.Fatalf("SessionRuns recovered: %v", err)
		}
		recoverRunID := sessionRuns[0].RunID
		if _, err := recoverCps.Consume(deliveryCtx, recoverFirst, Deliver(json.RawMessage("recovered Anna Petrova"))); err != nil {
			t.Fatalf("Consume recovered delivery: %v", err)
		}
		recoveryCtx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "ops", Subject: "reaper"})
		if err := recoverStack.Recover(recoveryCtx, 10); err != nil {
			t.Fatalf("Recover delivery: %v", err)
		}
		recoverCP, _, err := recoverCps.PendingInput(context.Background(), recoverRunID)
		if err != nil {
			t.Fatalf("recovered delivery PendingInput: %v", err)
		}
		// Recovery re-drove the run past the consumed checkpoint: the
		// runtime stepped a second time, so the checkpoint the run now
		// waits on carries the second pending call, not the one the
		// consumed token left behind.
		if recoverRT.steps != 2 {
			t.Fatalf("recovered delivery runtime steps = %d, want 2", recoverRT.steps)
		}
		recoverEnv, _, err := decodeCheckpoint(recoverCP, recoverRT, "chat")
		if err != nil {
			t.Fatalf("decode recovered delivery checkpoint: %v", err)
		}
		if len(recoverEnv.State.Pending) != 1 || recoverEnv.State.Pending[0].ID != "call-2" {
			t.Fatalf("recovered delivery pending = %+v, want call-2", recoverEnv.State.Pending)
		}
		if recovered, ok, err := recoverStack.runByID(context.Background(), recoverRunID); err != nil || !ok || recovered.State != stores.Suspended {
			t.Fatalf("recovered delivery run = %+v ok=%v err=%v, want suspended", recovered, ok, err)
		}
		assertRedactedDeliveryPersistence(t, recoverLog, recoverMaps, recoverCP, recoverRT, deliveryCtx, "recovered", "call-1", "Anna Petrova", "Anna Petrova")
	})

	t.Run("redaction.residency-checks-all-stores", func(t *testing.T) {
		eu := scenarioResidencyStores("eu")
		regionlessCases := []struct {
			name string
			bad  func(region string) stores.Stores
			none func() stores.Stores
		}{
			{
				"event_log",
				func(region string) stores.Stores {
					s := scenarioResidencyStores("eu")
					s.EventLog = regionEventLog{EventLog: stores.NewMemoryEventLog(), region: region}
					return s
				},
				func() stores.Stores {
					s := scenarioResidencyStores("eu")
					s.EventLog = regionlessEventLog{stores.NewMemoryEventLog()}
					return s
				},
			},
			{
				"output_store",
				func(region string) stores.Stores {
					s := scenarioResidencyStores("eu")
					s.OutputStore = regionOutputStore{OutputStore: stores.NewMemoryOutputs(), region: region}
					return s
				},
				func() stores.Stores {
					s := scenarioResidencyStores("eu")
					s.OutputStore = regionlessOutputStore{stores.NewMemoryOutputs()}
					return s
				},
			},
			{
				"notes",
				func(region string) stores.Stores {
					s := scenarioResidencyStores("eu")
					s.Notes = regionNotes{NotesStore: stores.NewMemoryNotes(), region: region}
					return s
				},
				func() stores.Stores {
					s := scenarioResidencyStores("eu")
					s.Notes = regionlessNotes{stores.NewMemoryNotes()}
					return s
				},
			},
			{
				"feedback",
				func(region string) stores.Stores {
					s := scenarioResidencyStores("eu")
					s.Feedback = regionFeedback{FeedbackStore: stores.NewMemoryFeedback(), region: region}
					return s
				},
				func() stores.Stores {
					s := scenarioResidencyStores("eu")
					s.Feedback = regionlessFeedback{stores.NewMemoryFeedback()}
					return s
				},
			},
			{
				"audit",
				func(region string) stores.Stores {
					s := scenarioResidencyStores("eu")
					s.Audit = regionAudit{AuditLog: stores.NewMemoryAuditLog(), region: region}
					return s
				},
				func() stores.Stores {
					s := scenarioResidencyStores("eu")
					s.Audit = regionlessAudit{stores.NewMemoryAuditLog()}
					return s
				},
			},
		}
		for _, tc := range regionlessCases {
			t.Run(tc.name+" mismatch", func(t *testing.T) {
				_, err := testBuild(
					WithTenant(types.Tenant{ID: "t1", Residency: "eu"}),
					WithStores(tc.bad("us")),
					WithModels(residencyProfile("primary", "eu")),
				)
				if err == nil {
					t.Fatal("Build = nil error, want residency refusal")
				}
				for _, want := range []string{`t1`, tc.name, `us`, `eu`} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q misses %q", err, want)
					}
				}
			})
			t.Run(tc.name+" regionless", func(t *testing.T) {
				_, err := testBuild(
					WithTenant(types.Tenant{ID: "t1", Residency: "eu"}),
					WithStores(tc.none()),
					WithModels(residencyProfile("primary", "eu")),
				)
				if err == nil || !strings.Contains(err.Error(), tc.name) || !strings.Contains(err.Error(), "no region") {
					t.Fatalf("Build error = %v, want regionless refusal naming %s", err, tc.name)
				}
			})
		}

		if _, err := testBuild(
			WithTenant(types.Tenant{ID: "t1", Residency: "eu"}),
			WithStores(eu),
			WithModels(residencyProfile("primary", "eu")),
		); err != nil {
			t.Fatalf("Build with matching ports: %v", err)
		}

		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1", Residency: "eu"}),
			WithStores(scenarioResidencyStores("eu")),
			WithModels(residencyProfile("primary", "eu")),
			WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "chat"}, Profile: "primary"}),
			WithForeignAgent(ForeignSpec{
				Request:    FlowRequest{Name: "ext"},
				Profile:    "primary",
				NewRuntime: func() runtime.Runtime { return runtime.NewNative() },
			}),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		matchingRuns := stores.NewMemoryRuns(stores.WithMemoryRunRegion("eu"))
		matchingEvents := regionEventLog{EventLog: stores.NewMemoryEventLog(), region: "eu"}
		t.Run("run override mismatch", func(t *testing.T) {
			_, err := NewNativeConversationWithTools(stack, "chat", nil,
				WithConversationRuns(stores.NewMemoryRuns(stores.WithMemoryRunRegion("us"))),
				WithConversationEventLog(matchingEvents),
			)
			if err == nil || !strings.Contains(err.Error(), "runs") || !strings.Contains(err.Error(), "us") {
				t.Fatalf("NewNativeConversationWithTools error = %v, want runs region refusal", err)
			}
		})
		t.Run("foreign override mismatch", func(t *testing.T) {
			_, err := NewForeignConversation(stack, "ext",
				WithConversationRuns(stores.NewMemoryRuns(stores.WithMemoryRunRegion("us"))),
				WithConversationEventLog(matchingEvents),
			)
			if err == nil || !strings.Contains(err.Error(), "runs") || !strings.Contains(err.Error(), "us") {
				t.Fatalf("NewForeignConversation error = %v, want runs region refusal", err)
			}
		})
		t.Run("event override regionless", func(t *testing.T) {
			_, err := NewConversation(stack, "chat", runtime.NewNative(),
				WithConversationRuns(matchingRuns),
				WithConversationEventLog(regionlessEventLog{stores.NewMemoryEventLog()}),
				WithConversationCheckpoints(stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRegion("eu"))),
			)
			if err == nil || !strings.Contains(err.Error(), "event_log") || !strings.Contains(err.Error(), "no region") {
				t.Fatalf("NewConversation error = %v, want event_log regionless refusal", err)
			}
		})
		t.Run("event override mismatch", func(t *testing.T) {
			_, err := NewConversation(stack, "chat", runtime.NewNative(),
				WithConversationRuns(matchingRuns),
				WithConversationEventLog(regionEventLog{EventLog: stores.NewMemoryEventLog(), region: "us"}),
				WithConversationCheckpoints(stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRegion("eu"))),
			)
			if err == nil || !strings.Contains(err.Error(), "event_log") || !strings.Contains(err.Error(), "us") {
				t.Fatalf("NewConversation error = %v, want event_log region refusal", err)
			}
		})
		t.Run("checkpoint override mismatch", func(t *testing.T) {
			_, err := NewNativeConversationWithTools(stack, "chat", nil,
				WithConversationRuns(matchingRuns),
				WithConversationEventLog(matchingEvents),
				WithConversationCheckpoints(stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRegion("us"))),
			)
			if err == nil || !strings.Contains(err.Error(), "checkpoints") || !strings.Contains(err.Error(), "us") {
				t.Fatalf("NewNativeConversationWithTools error = %v, want checkpoints region refusal", err)
			}
		})
		t.Run("matching overrides", func(t *testing.T) {
			if _, err := NewConversation(stack, "chat", runtime.NewNative(),
				WithConversationRuns(matchingRuns),
				WithConversationEventLog(matchingEvents),
				WithConversationCheckpoints(stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRegion("eu"))),
			); err != nil {
				t.Fatalf("NewConversation: %v", err)
			}
			if _, err := NewNativeConversationWithTools(stack, "chat", nil,
				WithConversationRuns(matchingRuns),
				WithConversationEventLog(matchingEvents),
				WithConversationCheckpoints(stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRegion("eu"))),
			); err != nil {
				t.Fatalf("NewNativeConversationWithTools: %v", err)
			}
		})
		t.Run("no residency skips override checks", func(t *testing.T) {
			unbound, err := testBuild(
				WithStores(scenarioResidencyStores("us")),
				WithModels(residencyProfile("primary", "us")),
				WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "chat"}, Profile: "primary"}),
			)
			if err != nil {
				t.Fatalf("Build without residency: %v", err)
			}
			if _, err := NewConversation(unbound, "chat", runtime.NewNative(),
				WithConversationRuns(stores.NewMemoryRuns(stores.WithMemoryRunRegion("us"))),
				WithConversationEventLog(regionEventLog{EventLog: stores.NewMemoryEventLog(), region: "us"}),
			); err != nil {
				t.Fatalf("NewConversation without residency: %v", err)
			}
		})
	})
}

type redactionDeliveryRuntime struct {
	steps        int
	firstPending []types.ToolUse
	nextPending  []types.ToolUse
}

func (r *redactionDeliveryRuntime) Name() string { return "redaction.delivery" }

func (r *redactionDeliveryRuntime) Granularity() runtime.StepGranularity {
	return runtime.GranularityEffect
}

func (r *redactionDeliveryRuntime) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}

func (r *redactionDeliveryRuntime) Step(_ context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	r.steps++
	switch r.steps {
	case 1:
		return runtime.State{Turn: st.Turn + 1, HistoryVersion: st.HistoryVersion, Pending: r.firstPending}, nil, runtime.Continue,
			&types.SuspendError{Reason: types.AwaitingTool, Payload: "job-1"}
	case 2:
		return runtime.State{Turn: st.Turn + 1, HistoryVersion: st.HistoryVersion, Pending: r.nextPending}, nil, runtime.Continue,
			&types.SuspendError{Reason: types.AwaitingInput, Payload: "job-2"}
	default:
		return st, nil, runtime.DoneStatus, nil
	}
}

func redactionDeliveryStack(
	t *testing.T,
	rt runtime.Runtime,
	log *stores.MemorySessionLog,
	runs *stores.MemoryRuns,
	cps *stores.MemoryCheckpoints,
	maps *stores.MemoryRedactionMaps,
) *Stack {
	t.Helper()
	stack, err := testBuild(
		WithStores(stores.Stores{SessionLog: log, Runs: runs, Checkpoints: cps, RedactionMaps: maps}),
		WithModels(gohantest.NewScriptedModel(types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}})),
		WithRedactor(scenarioRedactor()),
		WithRedactionPolicy(scenarioPolicy()),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "native",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
		WithRecoveryRuntime("chat", rt),
	)
	if err != nil {
		t.Fatalf("Build delivery: %v", err)
	}
	return stack
}

func historyBlockText(block types.Block) string {
	result, ok := block.(types.ToolResult)
	if !ok {
		return ""
	}
	var parts []string
	for _, inner := range result.Content {
		if text, ok := inner.(types.Text); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "")
}

func historyToolResultByCallID(history stores.History, callID string) string {
	for _, msg := range history.Messages {
		for _, block := range msg.Blocks {
			if result, ok := block.(types.ToolResult); ok && result.ID == callID {
				return historyBlockText(result)
			}
		}
	}
	return ""
}

func assertRedactedDeliveryPersistence(
	t *testing.T,
	log *stores.MemorySessionLog,
	maps *stores.MemoryRedactionMaps,
	cp stores.Checkpoint,
	rt runtime.Runtime,
	ctx context.Context,
	sessionID, callID, deliveredEntity, pendingEntity string,
) {
	t.Helper()
	history, err := log.Load(ctx, sessionID)
	if err != nil {
		t.Fatalf("load %s history: %v", sessionID, err)
	}
	redactionMap, err := maps.Get(ctx, "t1", sessionID)
	if err != nil {
		t.Fatalf("load %s redaction map: %v", sessionID, err)
	}
	tokens := make(map[string]string, len(redactionMap.Entries))
	for entryToken, entity := range redactionMap.Entries {
		tokens[entity.Value] = entryToken
	}
	delivered := historyToolResultByCallID(history, callID)
	if delivered == "" || strings.Contains(delivered, deliveredEntity) || !strings.Contains(delivered, tokens[deliveredEntity]) {
		t.Fatalf("%s delivered result by call id = %q, want token %q", sessionID, delivered, tokens[deliveredEntity])
	}
	env, _, err := decodeCheckpoint(cp, rt, "chat")
	if err != nil {
		t.Fatalf("decode %s subsequent checkpoint: %v", sessionID, err)
	}
	if len(env.State.Pending) == 0 {
		t.Fatalf("%s subsequent checkpoint has no pending call", sessionID)
	}
	pending := string(env.State.Pending[0].Args)
	if strings.Contains(pending, pendingEntity) || !strings.Contains(pending, tokens[pendingEntity]) {
		t.Fatalf("%s subsequent checkpoint pending args = %s, want token %q", sessionID, pending, tokens[pendingEntity])
	}
}

type scenarioCounter struct{ n int64 }

func (c *scenarioCounter) Add(_ context.Context, name string, value int64) {
	if name == "gohan.redact.unknown_token" {
		c.n += value
	}
}
