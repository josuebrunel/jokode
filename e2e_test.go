package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

type fakeRequest struct {
	Path          string
	Authorization string
	Body          map[string]any
	Messages      []map[string]any
}

type fakeProvider struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []fakeRequest
	next     int
	handlers []http.HandlerFunc
}

func newFakeProvider(t *testing.T, handlers ...http.HandlerFunc) *fakeProvider {
	t.Helper()
	fp := &fakeProvider{handlers: handlers}
	fp.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
			return
		}
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		var messages []map[string]any
		if rawMsgs, ok := body["messages"].([]any); ok {
			for _, item := range rawMsgs {
				if msg, ok := item.(map[string]any); ok {
					messages = append(messages, msg)
				}
			}
		}
		fp.mu.Lock()
		req := fakeRequest{
			Path:          r.URL.Path,
			Authorization: r.Header.Get("Authorization"),
			Body:          body,
			Messages:      messages,
		}
		fp.requests = append(fp.requests, req)
		idx := fp.next
		if idx >= len(fp.handlers) {
			fp.mu.Unlock()
			http.Error(w, "unexpected extra provider request", http.StatusBadRequest)
			return
		}
		fp.next++
		handler := fp.handlers[idx]
		fp.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(fp.server.Close)
	return fp
}

func (fp *fakeProvider) Requests() []fakeRequest {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	out := make([]fakeRequest, len(fp.requests))
	copy(out, fp.requests)
	return out
}

func sseHandler(events ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			fmt.Fprintf(w, "data: %s\n\n", event)
		}
	}
}

func jsonEvent(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func contentChunk(content string) string {
	return jsonEvent(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"content": content}}},
	})
}

func toolCallChunk(index int, id, name, args string) string {
	fn := map[string]any{"arguments": args}
	if name != "" {
		fn["name"] = name
	}
	call := map[string]any{"index": index, "function": fn}
	if id != "" {
		call["id"] = id
		call["type"] = "function"
	}
	return jsonEvent(map[string]any{
		"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{call}}}},
	})
}

func finishChunk(reason string, prompt, cached, completion, total int) string {
	usage := map[string]any{
		"prompt_tokens":     prompt,
		"completion_tokens": completion,
		"total_tokens":      total,
	}
	if cached > 0 {
		usage["prompt_tokens_details"] = map[string]any{"cached_tokens": cached}
	}
	return jsonEvent(map[string]any{
		"choices": []any{map[string]any{"finish_reason": reason, "delta": map[string]any{}}},
		"usage":   usage,
	})
}

type e2eProject struct {
	dir  string
	root *os.Root
}

func newE2EProject(t *testing.T, files map[string]string) *e2eProject {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return &e2eProject{dir: dir, root: root}
}

func newE2EStore(t *testing.T) *SessionStore {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func messageRole(message map[string]any) string {
	role, _ := message["role"].(string)
	return role
}

func messageContent(message map[string]any) string {
	content, _ := message["content"].(string)
	return content
}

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
	project := newE2EProject(t, map[string]string{"README.md": "fixture project\n"})
	store := newE2EStore(t)

	firstEvents := []string{
		jsonEvent(map[string]any{
			"choices": []any{map[string]any{"delta": map[string]any{
				"reasoning_content": "r1",
				"content":           "Working <thought>secret</thought>now",
			}}},
		}),
		toolCallChunk(0, "call_1", "write", `{"path":"out.txt","`),
		toolCallChunk(0, "", "", `content":"hello\n"}`),
		finishChunk("tool_calls", 20, 2, 10, 30),
		"[DONE]",
	}
	secondEvents := []string{
		contentChunk("Done"),
		contentChunk("!"),
		finishChunk("stop", 40, 3, 5, 45),
		"[DONE]",
	}

	type partialResult struct {
		session *Session
		err     error
	}
	partialCh := make(chan partialResult, 1)
	secondHandler := sseHandler(secondEvents...)
	fp := newFakeProvider(t,
		sseHandler(firstEvents...),
		func(w http.ResponseWriter, r *http.Request) {
			partial, err := store.LoadSession("e2e-full")
			partialCh <- partialResult{session: partial, err: err}
			secondHandler(w, r)
		},
	)

	var got toolResult
	agent := &Agent{
		provider:   "openai",
		baseURL:    fp.server.URL,
		key:        "sk-e2e",
		model:      "test-model",
		root:       project.root,
		store:      store,
		sessionID:  "e2e-full",
		title:      "full loop",
		history:    []Message{{Role: "system", Content: "sys"}},
		send:       got.send,
		maxRetries: 0,
	}
	agent.Run(context.Background(), "write a file", false)

	out, err := os.ReadFile(filepath.Join(project.dir, "out.txt"))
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
		if gotRole := messageRole(requests[1].Messages[i]); gotRole != wantRole {
			t.Errorf("second request message %d role = %q, want %q", i, gotRole, wantRole)
		}
	}
	assistantOut := requests[1].Messages[2]
	if got := messageContent(assistantOut); got != "Working now" {
		t.Errorf("outbound assistant content = %q, want stripped inline thought", got)
	}
	if got, ok := assistantOut["reasoning_content"]; ok && got != "" {
		t.Errorf("outbound assistant resent reasoning_content: %v", got)
	}
	if got := messageContent(requests[1].Messages[3]); got != "written" {
		t.Errorf("outbound tool result = %q, want written", got)
	}

	// Local history and session preserve the raw content, reasoning, fragments,
	// and per-message usage.
	history := agent.history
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
		case deltaMsg:
			content.WriteString(string(m))
		case thoughtDeltaMsg:
			thought.WriteString(string(m))
		case toolMsg:
			if strings.Contains(string(m), "write out.txt") {
				sawTool = true
			}
		case usageMsg:
			usageCount++
		case doneMsg:
			if m.err != nil {
				t.Errorf("done error = %v", m.err)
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
	project := newE2EProject(t, map[string]string{"README.md": "fixture\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "write", `{"path":"plan.txt","content":"nope"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			toolCallChunk(0, "call_2", "bash", `{"command":"printf hello-plan"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("plan done"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)

	var approvals []approvalMsg
	var doneErr error
	var sawDone bool
	agent := &Agent{
		provider:   "openai",
		baseURL:    fp.server.URL,
		key:        "test",
		model:      "test-model",
		root:       project.root,
		history:    []Message{{Role: "system", Content: "sys"}},
		maxRetries: 0,
		send: func(msg tea.Msg) {
			switch m := msg.(type) {
			case approvalMsg:
				approvals = append(approvals, m)
				m.reply <- true
			case doneMsg:
				sawDone = true
				doneErr = m.err
			}
		},
	}
	agent.Run(context.Background(), "plan this", true)

	if !sawDone || doneErr != nil {
		t.Fatalf("done=%v err=%v", sawDone, doneErr)
	}
	if _, err := os.Stat(filepath.Join(project.dir, "plan.txt")); !os.IsNotExist(err) {
		t.Errorf("plan mode created file: err=%v", err)
	}
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (bash only)", len(approvals))
	}
	if approvals[0].tool != "bash" || !strings.Contains(approvals[0].prompt, "printf hello-plan") || !strings.Contains(approvals[0].prompt, "Plan mode") {
		t.Errorf("approval prompt = %+v", approvals[0])
	}
	var toolOutputs []string
	for _, msg := range agent.history {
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
	project := newE2EProject(t, map[string]string{"README.md": "fixture\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "bash", `{"command":"touch denied-e2e.txt"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("denied handled"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		provider:            "openai",
		baseURL:             fp.server.URL,
		key:                 "test",
		model:               "test-model",
		root:                project.root,
		history:             []Message{{Role: "system", Content: "sys"}},
		permissionOverrides: map[string]string{"bash": "deny"},
		maxRetries:          0,
		send:                func(tea.Msg) {},
	}
	agent.Run(context.Background(), "run command", false)

	if _, err := os.Stat(filepath.Join(project.dir, "denied-e2e.txt")); !os.IsNotExist(err) {
		t.Errorf("denied bash created file: err=%v", err)
	}
	foundDenied := false
	for _, msg := range agent.history {
		if msg.Role == "tool" && strings.Contains(msg.Content, "permission denied for bash") {
			foundDenied = true
		}
	}
	if !foundDenied {
		t.Errorf("history missing permission denial: %+v", agent.history)
	}
	if requests := fp.Requests(); len(requests) != 2 {
		t.Errorf("provider requests = %d, want 2", len(requests))
	}
}

func TestE2ECancellationDuringStream(t *testing.T) {
	var once sync.Once
	release := make(chan struct{})
	handlerStarted := make(chan struct{})
	fp := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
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
	doneMsgs := make(chan doneMsg, 1)
	agent := &Agent{
		provider:    "openai",
		baseURL:     fp.server.URL,
		key:         "test",
		model:       "test-model",
		history:     []Message{{Role: "system", Content: "sys"}},
		maxRetries:  3,
		retryBase:   time.Millisecond,
		turnTimeout: 2 * time.Second,
		send: func(msg tea.Msg) {
			switch m := msg.(type) {
			case deltaMsg:
				deltaOnce.Do(func() { close(deltaSeen) })
			case doneMsg:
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
	if done.err == nil || !strings.Contains(done.err.Error(), "cancelled") {
		t.Errorf("cancellation error = %v, want cancelled", done.err)
	}
	if requests := fp.Requests(); len(requests) != 1 {
		t.Errorf("requests = %d, want 1 (no retry after cancellation)", len(requests))
	}
	if len(agent.history) != 2 {
		t.Errorf("history length = %d, want system+user only", len(agent.history))
	}
}

func TestE2ECancellationDuringApproval(t *testing.T) {
	project := newE2EProject(t, map[string]string{"README.md": "fixture\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "bash", `{"command":"touch cancelled-e2e.txt"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("should not happen"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	approvalSeen := make(chan approvalMsg, 1)
	doneMsgs := make(chan doneMsg, 1)
	agent := &Agent{
		provider:            "openai",
		baseURL:             fp.server.URL,
		key:                 "test",
		model:               "test-model",
		root:                project.root,
		history:             []Message{{Role: "system", Content: "sys"}},
		permissionOverrides: map[string]string{"bash": "ask"},
		maxRetries:          0,
		send: func(msg tea.Msg) {
			switch m := msg.(type) {
			case approvalMsg:
				approvalSeen <- m
			case doneMsg:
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
	if done.err == nil || !strings.Contains(done.err.Error(), "cancelled") {
		t.Errorf("cancellation error = %v, want cancelled", done.err)
	}
	if _, err := os.Stat(filepath.Join(project.dir, "cancelled-e2e.txt")); !os.IsNotExist(err) {
		t.Errorf("cancelled approval still ran bash: err=%v", err)
	}
	if requests := fp.Requests(); len(requests) != 1 {
		t.Errorf("requests = %d, want 1", len(requests))
	}
	foundCancelled := false
	for _, msg := range agent.history {
		if msg.Role == "tool" && msg.Content == "cancelled by user" {
			foundCancelled = true
		}
	}
	if !foundCancelled {
		t.Errorf("history missing cancelled tool result: %+v", agent.history)
	}
}

func TestE2ERetriesBeforeStreamingThenCompletes(t *testing.T) {
	fp := newFakeProvider(t,
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		},
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "overloaded", http.StatusServiceUnavailable)
		},
		sseHandler(
			contentChunk("recovered"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	doneMsgs := make(chan doneMsg, 1)
	agent := &Agent{
		provider:    "openai",
		baseURL:     fp.server.URL,
		key:         "test",
		model:       "test-model",
		history:     []Message{{Role: "system", Content: "sys"}},
		maxRetries:  3,
		retryBase:   time.Hour, // Retry-After: 0 should avoid waiting
		turnTimeout: 2 * time.Second,
		send: func(msg tea.Msg) {
			if done, ok := msg.(doneMsg); ok {
				doneMsgs <- done
			}
		},
	}
	agent.Run(context.Background(), "please retry", false)
	done := <-doneMsgs
	if done.err != nil {
		t.Fatalf("Run error: %v", done.err)
	}
	if requests := fp.Requests(); len(requests) != 3 {
		t.Errorf("requests = %d, want 3", len(requests))
	}
	if len(agent.history) != 3 || agent.history[2].Content != "recovered" {
		t.Errorf("history = %+v", agent.history)
	}
	if agent.sessionPromptTokens != 10 || agent.sessionOutputTokens != 5 {
		t.Errorf("session usage = %d/%d, want 10/5", agent.sessionPromptTokens, agent.sessionOutputTokens)
	}
}

func TestE2ECompactionLogsAndKeepsFinalAnswer(t *testing.T) {
	project := newE2EProject(t, map[string]string{"README.md": "fixture\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "bash", `{"command":"printf compacted"}`),
			finishChunk("tool_calls", 120, 0, 5, 125),
			"[DONE]",
		),
		sseHandler(
			contentChunk("earlier conversation summary"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("done after compact"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	history := []Message{{Role: "system", Content: "sys"}}
	for i := 0; i < 5; i++ {
		history = append(history,
			Message{Role: "user", Content: fmt.Sprintf("u%d %s", i, strings.Repeat("x", 120))},
			Message{Role: "assistant", Content: strings.Repeat("a", 120)},
			Message{Role: "tool", Content: strings.Repeat("t", 160)},
		)
	}
	var logBuf bytes.Buffer
	base := traceBufferLogger(t, &logBuf)
	agent := &Agent{
		provider:     "openai",
		baseURL:      fp.server.URL,
		key:          "test",
		model:        "test-model",
		root:         project.root,
		history:      history,
		contextLimit: 100,
		trace:        base.trace,
		maxRetries:   0,
		send:         func(tea.Msg) {},
	}
	var events []tea.Msg
	agent.send = func(msg tea.Msg) { events = append(events, msg) }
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
	for _, msg := range agent.history {
		if msg.Role == "user" && strings.Contains(msg.Content, "[Summary of earlier conversation:") && strings.Contains(msg.Content, "earlier conversation summary") {
			foundSummary = true
		}
		if msg.Role == "assistant" && msg.Content == "done after compact" {
			foundFinal = true
		}
	}
	for _, msg := range events {
		if m, ok := msg.(compactionMsg); ok && m.result.Compacted {
			foundCompactionMsg = true
		}
	}
	if !foundSummary {
		t.Errorf("history missing compaction summary: %+v", agent.history)
	}
	if !foundFinal {
		t.Errorf("history missing final assistant answer: %+v", agent.history)
	}
	if !foundCompactionMsg {
		t.Error("missing auto-compaction notification event")
	}
}

func TestE2EHeadlessRunResumeAndIncrementalUsage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-headless")
	t.Setenv("JOKOD_MAX_RETRIES", "0")

	firstAnswer := []string{
		contentChunk("first "),
		contentChunk("answer"),
		finishChunk("stop", 4, 1, 2, 6),
		"[DONE]",
	}
	secondAnswer := []string{
		contentChunk("second answer"),
		finishChunk("stop", 6, 1, 3, 9),
		"[DONE]",
	}
	fp := newFakeProvider(t, sseHandler(firstAnswer...), sseHandler(secondAnswer...))
	overrides := RuntimeOverrides{BaseURL: fp.server.URL, Model: "test-model"}

	var stdout, stderr bytes.Buffer
	if err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "first question",
		overrides:  overrides,
	}, &stdout, &stderr, strings.NewReader("")); err != nil {
		t.Fatalf("first runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "first answer" {
		t.Errorf("first stdout = %q", got)
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	sessions, err := store.ListSessions(5)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(sessions))
	}
	sessionID := sessions[0].ID
	firstLoaded, err := store.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession first: %v", err)
	}
	createdAt := firstLoaded.CreatedAt
	if createdAt == 0 {
		t.Fatal("first session missing created_at")
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if err := runHeadless(cliOptions{
		command:    cmdRun,
		sessionID:  sessionID,
		runMessage: "second question",
		overrides:  overrides,
	}, &stdout, &stderr, strings.NewReader("")); err != nil {
		t.Fatalf("second runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "second answer" {
		t.Errorf("second stdout = %q", got)
	}

	requests := fp.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(requests))
	}
	if len(requests[0].Messages) != 2 {
		t.Errorf("first request messages = %d, want 2", len(requests[0].Messages))
	}
	if len(requests[1].Messages) != 4 {
		t.Fatalf("second request messages = %d, want 4", len(requests[1].Messages))
	}
	for i, wantRole := range []string{"system", "user", "assistant", "user"} {
		if gotRole := messageRole(requests[1].Messages[i]); gotRole != wantRole {
			t.Errorf("second request message %d role = %q, want %q", i, gotRole, wantRole)
		}
	}
	if got := messageContent(requests[1].Messages[2]); got != "first answer" {
		t.Errorf("resumed history assistant content = %q, want first answer", got)
	}

	store, err = NewSessionStore()
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()
	loaded, err := store.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession second: %v", err)
	}
	if loaded.CreatedAt != createdAt {
		t.Errorf("created_at = %d, want preserved %d", loaded.CreatedAt, createdAt)
	}
	if loaded.Title != "first question" || loaded.Model != "test-model" {
		t.Errorf("session metadata = title %q model %q", loaded.Title, loaded.Model)
	}
	if len(loaded.Messages) != 5 {
		t.Fatalf("resumed session messages = %d, want 5", len(loaded.Messages))
	}
	if loaded.Messages[2].Content != "first answer" || loaded.Messages[4].Content != "second answer" {
		t.Errorf("resumed messages = %q, %q", loaded.Messages[2].Content, loaded.Messages[4].Content)
	}
	if loaded.PromptTokens != 10 || loaded.CachedTokens != 2 || loaded.OutputTokens != 5 {
		t.Errorf("resumed usage = %d/%d/%d, want 10/2/5", loaded.PromptTokens, loaded.CachedTokens, loaded.OutputTokens)
	}
}
