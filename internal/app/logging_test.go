package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/trace"
)

func traceEntries(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var entries []map[string]any
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("parse trace line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func findTraceEvent(entries []map[string]any, event string) map[string]any {
	for _, entry := range entries {
		if entry["event"] == event {
			return entry
		}
	}
	return nil
}

func TestAgentTraceLogsRequestToolAndCompactionEvents(t *testing.T) {
	var logBuf bytes.Buffer
	secret := "sk-trace-secret-999"
	logger := trace.New(&logBuf, []string{secret}, trace.DefaultMaxLen)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"finish_reason":"stop","delta":{"content":"ok"}}],"usage":{"total_tokens":15,"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":2}}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	agent := &Agent{
		Provider: "openai",
		BaseURL:  server.URL,
		Key:      secret,
		Model:    "test-model",
		Trace:    logger,
		Send:     func(tea.Msg) {},
		History:  []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if msg.Content != "ok" {
		t.Errorf("content = %q", msg.Content)
	}
	entries := traceEntries(t, logBuf.String())
	start := findTraceEvent(entries, "request.start")
	if start == nil {
		t.Fatalf("missing request.start in %s", logBuf.String())
	}
	if start["provider"] != "openai" || start["model"] != "test-model" {
		t.Errorf("request.start = %#v", start)
	}
	if payload, _ := start["payload"].(string); payload == "" || len(payload) > 1024 {
		t.Errorf("request.start payload missing or uncapped: len=%d", len(payload))
	}
	end := findTraceEvent(entries, "request.end")
	if end == nil {
		t.Fatalf("missing request.end in %s", logBuf.String())
	}
	if end["prompt_tokens"] != float64(10) || end["cached_tokens"] != float64(2) || end["output_tokens"] != float64(5) {
		t.Errorf("request.end usage = %#v", end)
	}
	if _, ok := end["duration_ms"]; !ok {
		t.Errorf("request.end missing duration_ms: %#v", end)
	}

	// Tool execution logs name, target, duration, and exit status.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	logBuf.Reset()
	toolAgent := &Agent{Root: root, Trace: logger, Send: func(tea.Msg) {}}
	readCall := domain.ToolCall{ID: "call_1"}
	readCall.Function.Name = "read"
	readCall.Function.Arguments = `{"path":"note.txt"}`
	out := toolAgent.call(context.Background(), readCall)
	if !strings.Contains(out, "hello") {
		t.Errorf("read output = %q", out)
	}
	bashCall := domain.ToolCall{ID: "call_2"}
	bashCall.Function.Name = "bash"
	bashCall.Function.Arguments = `{"command":"printf nope; exit 3"}`
	out = toolAgent.call(context.Background(), bashCall)
	if !strings.Contains(out, "exit status 3") {
		t.Errorf("bash output = %q", out)
	}
	entries = traceEntries(t, logBuf.String())
	var toolEnds []map[string]any
	for _, entry := range entries {
		if entry["event"] == "tool.end" {
			toolEnds = append(toolEnds, entry)
		}
	}
	if len(toolEnds) != 2 {
		t.Fatalf("tool.end events = %d, want 2: %s", len(toolEnds), logBuf.String())
	}
	if toolEnds[0]["name"] != "read" || toolEnds[0]["target"] != "note.txt" || toolEnds[0]["exit"] != float64(0) || toolEnds[0]["status"] != "ok" {
		t.Errorf("read tool.end = %#v", toolEnds[0])
	}
	if toolEnds[1]["name"] != "bash" || toolEnds[1]["exit"] != float64(3) || toolEnds[1]["status"] != "error" {
		t.Errorf("bash tool.end = %#v", toolEnds[1])
	}
	for _, entry := range toolEnds {
		if _, ok := entry["duration_ms"]; !ok {
			t.Errorf("tool.end missing duration_ms: %#v", entry)
		}
	}

	// Compaction logs summarization events with fallback summary.
	logBuf.Reset()
	history := []domain.Message{{Role: "system", Content: "sys"}}
	for i := 0; i < 5; i++ {
		history = append(history,
			domain.Message{Role: "user", Content: strings.Repeat("u", 80)},
			domain.Message{Role: "assistant", Content: strings.Repeat("a", 80)},
			domain.Message{Role: "tool", Content: strings.Repeat("t", 120)},
		)
	}
	compactAgent := &Agent{History: history, ContextLimit: 100, Trace: logger}
	res := compactAgent.CompactHistory(context.Background())
	if !res.Compacted {
		t.Fatalf("compaction did not run: %+v", res)
	}
	entries = traceEntries(t, logBuf.String())
	summarize := findTraceEvent(entries, "compaction.summarize")
	if summarize == nil {
		t.Errorf("missing compaction.summarize in %s", logBuf.String())
	} else if summarize["source"] != "fallback" {
		t.Errorf("compaction source = %v, want fallback", summarize["source"])
	}
	if strings.Contains(logBuf.String(), secret) {
		t.Errorf("logs leaked secret: %s", logBuf.String())
	}
}
