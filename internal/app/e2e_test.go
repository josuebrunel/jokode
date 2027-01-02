package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

type toolResult struct {
	mu       sync.Mutex
	messages []tea.Msg
}

func (r *toolResult) send(msg tea.Msg) {
	r.mu.Lock()
	r.messages = append(r.messages, msg)
	r.mu.Unlock()
}

func (r *toolResult) snapshot() []tea.Msg {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]tea.Msg, len(r.messages))
	copy(out, r.messages)
	return out
}

func TestE2EFullToolLoopWithReasoningUsageAndIncrementalSave(t *testing.T) {
	project := testutil.NewProject(t, map[string]string{"README.md": "fixture project\n"})
	store := testutil.NewStore(t)

	firstEvents := []string{
		testutil.JSONEvent(map[string]any{
			"choices": []any{map[string]any{"delta": map[string]any{
				"reasoning_content": "r1",
				"content":           "Working <thought>secret</thought>now",
			}}},
		}),
		testutil.ToolCallChunk(0, "call_1", "write", `{"path":"out.txt","`),
		testutil.ToolCallChunk(0, "", "", `content":"hello\n"}`),
		testutil.FinishChunk("tool_calls", 20, 2, 10, 30),
		"[DONE]",
	}
	secondEvents := []string{
		testutil.ContentChunk("Done"),
		testutil.ContentChunk("!"),
		testutil.FinishChunk("stop", 40, 3, 5, 45),
		"[DONE]",
	}

	type partialResult struct {
		session *domain.Session
		err     error
	}
	partialCh := make(chan partialResult, 1)
	secondHandler := testutil.SSEHandler(secondEvents...)
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(firstEvents...),
		func(w http.ResponseWriter, r *http.Request) {
			partial, err := store.LoadSession("e2e-full")
			partialCh <- partialResult{session: partial, err: err}
			secondHandler(w, r)
		},
	)

	var got toolResult
	agent := &Agent{
		Provider:   "openai",
		BaseURL:    fp.Server.URL,
		Key:        "sk-e2e",
		Model:      "test-model",
		Root:       project.Root,
		Store:      store,
		SessionID:  "e2e-full",
		Title:      "full loop",
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		Send:       got.send,
		MaxRetries: 0,
	}
	agent.Run(context.Background(), "write a file", false)

	out, err := os.ReadFile(filepath.Join(project.Dir, "out.txt"))
	if err != nil {
		t.Fatalf("read written file: %v", err)
	}
	if string(out) != "hello\n" {
		t.Errorf("out.txt = %q, want hello newline", out)
	}

	// The provider received two requests and the second one had the tool result
	// with prior reasoning and inline thoughts stripped.
	requests := fp.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(requests))
	}
	if requests[0].Authorization != "Bearer sk-e2e" {
		t.Errorf("authorization = %q", requests[0].Authorization)
	}
	if requests[0].Body["model"] != "test-model" || requests[0].Body["stream"] != true {
		t.Errorf("first request body = %#v", requests[0].Body)
	}
	if gotTools, ok := requests[0].Body["tools"].([]any); !ok || len(gotTools) != len(tools) {
		t.Errorf("first request tools = %#v, want %d tools", requests[0].Body["tools"], len(tools))
	}
	if len(requests[1].Messages) != 4 {
		t.Fatalf("second request messages = %d, want 4", len(requests[1].Messages))
	}
	for i, wantRole := range []string{"system", "user", "assistant", "tool"} {
		if gotRole := testutil.MessageRole(requests[1].Messages[i]); gotRole != wantRole {
			t.Errorf("second request message %d role = %q, want %q", i, gotRole, wantRole)
		}
	}
	assistantOut := requests[1].Messages[2]
	if got := testutil.MessageContent(assistantOut); got != "Working now" {
		t.Errorf("outbound assistant content = %q, want stripped inline thought", got)
	}
	if got, ok := assistantOut["reasoning_content"]; ok && got != "" {
		t.Errorf("outbound assistant resent reasoning_content: %v", got)
	}
	if got := testutil.MessageContent(requests[1].Messages[3]); got != "written" {
		t.Errorf("outbound tool result = %q, want written", got)
	}

	// Local history and session preserve the raw content, reasoning, fragments,
	// and per-message usage.
	history := agent.History
	if len(history) != 5 {
		t.Fatalf("history length = %d, want 5", len(history))
	}
	if history[2].Reasoning != "r1" {
		t.Errorf("assistant reasoning = %q, want r1", history[2].Reasoning)
	}
	if !strings.Contains(history[2].Content, "inline") && !strings.Contains(history[2].Content, "secret") {
		t.Errorf("assistant raw content lost inline thought: %q", history[2].Content)
	}
	if len(history[2].ToolCalls) != 1 || history[2].ToolCalls[0].Function.Name != "write" {
		t.Errorf("tool calls = %+v", history[2].ToolCalls)
	}
	if got := history[2].ToolCalls[0].Function.Arguments; got != `{"path":"out.txt","content":"hello\n"}` {
		t.Errorf("inflated tool args = %q", got)
	}
	if history[2].PromptTokens != 20 || history[2].CachedTokens != 2 || history[2].OutputTokens != 10 {
		t.Errorf("assistant1 usage = %d/%d/%d", history[2].PromptTokens, history[2].CachedTokens, history[2].OutputTokens)
	}
	if history[3].Role != "tool" || history[3].Content != "written" {
		t.Errorf("tool result message = %+v", history[3])
	}
	if history[4].Content != "Done!" || history[4].PromptTokens != 40 || history[4].CachedTokens != 3 || history[4].OutputTokens != 5 {
		t.Errorf("assistant2 = %+v", history[4])
	}

	partial := <-partialCh
	if partial.err != nil {
		t.Fatalf("load partial session: %v", partial.err)
	}
	if partial.session == nil || len(partial.session.Messages) != 4 {
		t.Fatalf("partial session = %+v, want 4 messages saved before final model call", partial.session)
	}
	if partial.session.PromptTokens != 20 || partial.session.OutputTokens != 10 {
		t.Errorf("partial usage = %d/%d, want 20/10", partial.session.PromptTokens, partial.session.OutputTokens)
	}

	loaded, err := store.LoadSession("e2e-full")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.Title != "full loop" || loaded.Model != "test-model" || len(loaded.Messages) != 5 {
		t.Errorf("loaded session = title %q model %q messages %d", loaded.Title, loaded.Model, len(loaded.Messages))
	}
	if loaded.PromptTokens != 60 || loaded.CachedTokens != 5 || loaded.OutputTokens != 15 {
		t.Errorf("loaded usage = %d/%d/%d, want 60/5/15", loaded.PromptTokens, loaded.CachedTokens, loaded.OutputTokens)
	}

	// UI events include streamed reasoning/content, tool start/summary, usage, and a clean done.
	var content, thought strings.Builder
	sawDone, sawTool, usageCount := false, false, 0
	for _, msg := range got.snapshot() {
		switch m := msg.(type) {
		case DeltaMsg:
			content.WriteString(string(m))
		case ThoughtDeltaMsg:
			thought.WriteString(string(m))
		case ToolMsg:
			if strings.Contains(string(m), "write out.txt") {
				sawTool = true
			}
		case UsageMsg:
			usageCount++
		case DoneMsg:
			if m.Err != nil {
				t.Errorf("done error = %v", m.Err)
			}
			sawDone = true
		}
	}
	if !strings.Contains(content.String(), "Done!") {
		t.Errorf("streamed content = %q, want Done!", content.String())
	}
	if !strings.Contains(thought.String(), "r1") {
		t.Errorf("streamed reasoning = %q, want r1", thought.String())
	}
	if !sawTool {
		t.Error("missing write tool status message")
	}
	if usageCount != 2 {
		t.Errorf("usage messages = %d, want 2", usageCount)
	}
	if !sawDone {
		t.Error("missing done message")
	}
}

func TestE2EPlanModePermissionsAndApproval(t *testing.T) {
	project := testutil.NewProject(t, map[string]string{"README.md": "fixture\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "write", `{"path":"plan.txt","content":"nope"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_2", "bash", `{"command":"printf hello-plan"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("plan done"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)

	var approvals []ApprovalMsg
	var doneErr error
	var sawDone bool
	agent := &Agent{
		Provider:   "openai",
		BaseURL:    fp.Server.URL,
		Key:        "test",
		Model:      "test-model",
		Root:       project.Root,
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		MaxRetries: 0,
		Send: func(msg tea.Msg) {
			switch m := msg.(type) {
			case ApprovalMsg:
				approvals = append(approvals, m)
				m.Reply <- true
			case DoneMsg:
				sawDone = true
				doneErr = m.Err
			}
		},
	}
	agent.Run(context.Background(), "plan this", true)

	if !sawDone || doneErr != nil {
		t.Fatalf("done=%v err=%v", sawDone, doneErr)
	}
	if _, err := os.Stat(filepath.Join(project.Dir, "plan.txt")); !os.IsNotExist(err) {
		t.Errorf("plan mode created file: err=%v", err)
	}
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (bash only)", len(approvals))
	}
	if approvals[0].Tool != "bash" || !strings.Contains(approvals[0].Prompt, "printf hello-plan") || !strings.Contains(approvals[0].Prompt, "Plan mode") {
		t.Errorf("approval prompt = %+v", approvals[0])
	}
	var toolOutputs []string
	for _, msg := range agent.History {
		if msg.Role == "tool" {
			toolOutputs = append(toolOutputs, msg.Content)
		}
	}
	if len(toolOutputs) != 2 {
		t.Fatalf("tool outputs = %d, want 2: %v", len(toolOutputs), toolOutputs)
	}
	if !strings.Contains(toolOutputs[0], "not allowed in plan mode") {
		t.Errorf("write tool output = %q", toolOutputs[0])
	}
	if !strings.Contains(toolOutputs[1], "hello-plan") {
		t.Errorf("approved bash output = %q", toolOutputs[1])
	}
	if requests := fp.Requests(); len(requests) != 3 {
		t.Errorf("provider requests = %d, want 3", len(requests))
	}
}

func TestE2EBuildModeExplicitPermissionDeny(t *testing.T) {
	project := testutil.NewProject(t, map[string]string{"README.md": "fixture\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"touch denied-e2e.txt"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("denied handled"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		Provider:            "openai",
		BaseURL:             fp.Server.URL,
		Key:                 "test",
		Model:               "test-model",
		Root:                project.Root,
		History:             []domain.Message{{Role: "system", Content: "sys"}},
		PermissionOverrides: map[string]string{"bash": "deny"},
		MaxRetries:          0,
		Send:                func(tea.Msg) {},
	}
	agent.Run(context.Background(), "run command", false)

	if _, err := os.Stat(filepath.Join(project.Dir, "denied-e2e.txt")); !os.IsNotExist(err) {
		t.Errorf("denied bash created file: err=%v", err)
	}
	foundDenied := false
	for _, msg := range agent.History {
		if msg.Role == "tool" && strings.Contains(msg.Content, "permission denied for bash") {
			foundDenied = true
		}
	}
	if !foundDenied {
		t.Errorf("history missing permission denial: %+v", agent.History)
	}
	if requests := fp.Requests(); len(requests) != 2 {
		t.Errorf("provider requests = %d, want 2", len(requests))
	}
}

func TestE2ECancellationDuringStream(t *testing.T) {
	var once sync.Once
	release := make(chan struct{})
	handlerStarted := make(chan struct{})
	fp := testutil.NewFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		once.Do(func() { close(handlerStarted) })
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) })

	deltaSeen := make(chan struct{})
	var deltaOnce sync.Once
	doneMsgs := make(chan DoneMsg, 1)
	agent := &Agent{
		Provider:    "openai",
		BaseURL:     fp.Server.URL,
		Key:         "test",
		Model:       "test-model",
		History:     []domain.Message{{Role: "system", Content: "sys"}},
		MaxRetries:  3,
		RetryBase:   time.Millisecond,
		TurnTimeout: 2 * time.Second,
		Send: func(msg tea.Msg) {
			switch m := msg.(type) {
			case DeltaMsg:
				deltaOnce.Do(func() { close(deltaSeen) })
			case DoneMsg:
				doneMsgs <- m
			}
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		agent.Run(ctx, "slow stream", false)
		close(finished)
	}()

	select {
	case <-deltaSeen:
	case <-handlerStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for partial stream")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancellation")
	}
	done := <-doneMsgs
	if done.Err == nil || !strings.Contains(done.Err.Error(), "cancelled") {
		t.Errorf("cancellation error = %v, want cancelled", done.Err)
	}
	if requests := fp.Requests(); len(requests) != 1 {
		t.Errorf("requests = %d, want 1 (no retry after cancellation)", len(requests))
	}
	if len(agent.History) != 2 {
		t.Errorf("history length = %d, want system+user only", len(agent.History))
	}
}

func TestE2ECancellationDuringApproval(t *testing.T) {
	project := testutil.NewProject(t, map[string]string{"README.md": "fixture\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"touch cancelled-e2e.txt"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("should not happen"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	approvalSeen := make(chan ApprovalMsg, 1)
	doneMsgs := make(chan DoneMsg, 1)
	agent := &Agent{
		Provider:            "openai",
		BaseURL:             fp.Server.URL,
		Key:                 "test",
		Model:               "test-model",
		Root:                project.Root,
		History:             []domain.Message{{Role: "system", Content: "sys"}},
		PermissionOverrides: map[string]string{"bash": "ask"},
		MaxRetries:          0,
		Send: func(msg tea.Msg) {
			switch m := msg.(type) {
			case ApprovalMsg:
				approvalSeen <- m
			case DoneMsg:
				doneMsgs <- m
			}
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		agent.Run(ctx, "needs approval", false)
		close(finished)
	}()

	select {
	case <-approvalSeen:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval prompt")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancellation")
	}
	done := <-doneMsgs
	if done.Err == nil || !strings.Contains(done.Err.Error(), "cancelled") {
		t.Errorf("cancellation error = %v, want cancelled", done.Err)
	}
	if _, err := os.Stat(filepath.Join(project.Dir, "cancelled-e2e.txt")); !os.IsNotExist(err) {
		t.Errorf("cancelled approval still ran bash: err=%v", err)
	}
	if requests := fp.Requests(); len(requests) != 1 {
		t.Errorf("requests = %d, want 1", len(requests))
	}
	foundCancelled := false
	for _, msg := range agent.History {
		if msg.Role == "tool" && msg.Content == "cancelled by user" {
			foundCancelled = true
		}
	}
	if !foundCancelled {
		t.Errorf("history missing cancelled tool result: %+v", agent.History)
	}
}

func TestE2ERetriesBeforeStreamingThenCompletes(t *testing.T) {
	fp := testutil.NewFakeProvider(t,
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		},
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "overloaded", http.StatusServiceUnavailable)
		},
		testutil.SSEHandler(
			testutil.ContentChunk("recovered"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	doneMsgs := make(chan DoneMsg, 1)
	agent := &Agent{
		Provider:    "openai",
		BaseURL:     fp.Server.URL,
		Key:         "test",
		Model:       "test-model",
		History:     []domain.Message{{Role: "system", Content: "sys"}},
		MaxRetries:  3,
		RetryBase:   time.Hour, // Retry-After: 0 should avoid waiting
		TurnTimeout: 2 * time.Second,
		Send: func(msg tea.Msg) {
			if done, ok := msg.(DoneMsg); ok {
				doneMsgs <- done
			}
		},
	}
	agent.Run(context.Background(), "please retry", false)
	done := <-doneMsgs
	if done.Err != nil {
		t.Fatalf("Run error: %v", done.Err)
	}
	if requests := fp.Requests(); len(requests) != 3 {
		t.Errorf("requests = %d, want 3", len(requests))
	}
	if len(agent.History) != 3 || agent.History[2].Content != "recovered" {
		t.Errorf("history = %+v", agent.History)
	}
	if agent.SessionPromptTokens != 10 || agent.SessionOutputTokens != 5 {
		t.Errorf("session usage = %d/%d, want 10/5", agent.SessionPromptTokens, agent.SessionOutputTokens)
	}
}

func TestE2ECompactionLogsAndKeepsFinalAnswer(t *testing.T) {
	project := testutil.NewProject(t, map[string]string{"README.md": "fixture\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"printf compacted"}`),
			testutil.FinishChunk("tool_calls", 120, 0, 5, 125),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("earlier conversation summary"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("done after compact"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	history := []domain.Message{{Role: "system", Content: "sys"}}
	for i := 0; i < 5; i++ {
		history = append(history,
			domain.Message{Role: "user", Content: fmt.Sprintf("u%d %s", i, strings.Repeat("x", 120))},
			domain.Message{Role: "assistant", Content: strings.Repeat("a", 120)},
			domain.Message{Role: "tool", Content: strings.Repeat("t", 160)},
		)
	}
	var logBuf bytes.Buffer
	base := traceBufferLogger(t, &logBuf)
	agent := &Agent{
		Provider:     "openai",
		BaseURL:      fp.Server.URL,
		Key:          "test",
		Model:        "test-model",
		Root:         project.Root,
		History:      history,
		ContextLimit: 100,
		Trace:        base.Trace,
		MaxRetries:   0,
		Send:         func(tea.Msg) {},
	}
	var events []tea.Msg
	agent.Send = func(msg tea.Msg) { events = append(events, msg) }
	agent.Run(context.Background(), "continue", false)

	entries := traceEntries(t, logBuf.String())
	if findTraceEvent(entries, "compaction.summarize") == nil {
		t.Errorf("missing compaction.summarize in trace:\n%s", logBuf.String())
	}
	summarize := findTraceEvent(entries, "compaction.summarize")
	if summarize["source"] != "model" {
		t.Errorf("compaction source = %v, want model", summarize["source"])
	}
	foundSummary, foundFinal, foundCompactionMsg := false, false, false
	for _, msg := range agent.History {
		if msg.Role == "user" && strings.Contains(msg.Content, "[Summary of earlier conversation:") && strings.Contains(msg.Content, "earlier conversation summary") {
			foundSummary = true
		}
		if msg.Role == "assistant" && msg.Content == "done after compact" {
			foundFinal = true
		}
	}
	for _, msg := range events {
		if m, ok := msg.(CompactionMsg); ok && m.Result.Compacted {
			foundCompactionMsg = true
		}
	}
	if !foundSummary {
		t.Errorf("history missing compaction summary: %+v", agent.History)
	}
	if !foundFinal {
		t.Errorf("history missing final assistant answer: %+v", agent.History)
	}
	if !foundCompactionMsg {
		t.Error("missing auto-compaction notification event")
	}
}
