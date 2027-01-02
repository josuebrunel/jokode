package main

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

func TestParseArgsDebugAndLogFileFlags(t *testing.T) {
	opts, err := parseArgs([]string{"run", "--debug", "--log-file", "/tmp/jokod-trace.log", "hello"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !opts.debug || opts.logFile != "/tmp/jokod-trace.log" || opts.command != cmdRun {
		t.Errorf("opts = %+v", opts)
	}
	opts, err = parseArgs([]string{"run", "--verbose", "hello"})
	if err != nil || !opts.debug {
		t.Errorf("verbose parse = %+v, %v", opts, err)
	}
}

func TestResolveLogSettingsPrecedence(t *testing.T) {
	t.Setenv("JOKOD_DEBUG", "")
	t.Setenv("JOKOD_LOG", "")
	t.Setenv("JOKOD_LOG_FILE", "")

	if got := resolveLogSettings(cliOptions{}, nil); got.enabled {
		t.Errorf("default logging should be disabled: %+v", got)
	}
	if got := resolveLogSettings(cliOptions{debug: true}, nil); !got.enabled || got.dest != "" {
		t.Errorf("--debug settings = %+v", got)
	}
	t.Setenv("JOKOD_DEBUG", "1")
	if got := resolveLogSettings(cliOptions{}, nil); !got.enabled {
		t.Errorf("JOKOD_DEBUG settings = %+v", got)
	}
	if got := resolveLogSettings(cliOptions{}, &RuntimeConfig{Debug: true}); !got.enabled {
		t.Errorf("config debug settings = %+v", got)
	}
	t.Setenv("JOKOD_LOG_FILE", "/tmp/from-env.log")
	if got := resolveLogSettings(cliOptions{logFile: "/tmp/from-cli.log"}, nil); !got.enabled || got.dest != "/tmp/from-cli.log" {
		t.Errorf("CLI log file should win: %+v", got)
	}
	if got := resolveLogSettings(cliOptions{debug: true, logFile: "off"}, nil); got.enabled {
		t.Errorf("log-file off should disable logging: %+v", got)
	}
	t.Setenv("JOKOD_LOG_FILE", "")
	t.Setenv("JOKOD_LOG", "STDERR")
	if got := resolveLogSettings(cliOptions{}, nil); !got.enabled || !strings.EqualFold(got.dest, "stderr") {
		t.Errorf("JOKOD_LOG settings = %+v", got)
	}
}

func TestOpenTraceLoggerHeadlessDefaultsToStderrAndRedacts(t *testing.T) {
	secret := "sk-very-secret-value"
	var stderr bytes.Buffer
	logger, closeLog, settings, err := openTraceLogger("headless", cliOptions{debug: true}, nil, &stderr, secret)
	if err != nil {
		t.Fatalf("openTraceLogger: %v", err)
	}
	defer closeLog()
	if !settings.enabled || settings.dest != "" {
		t.Errorf("settings = %+v", settings)
	}
	logger.Log("probe", map[string]any{"note": "using " + secret, "api_key": "raw-key"})
	out := stderr.String()
	if !strings.Contains(out, `"event":"probe"`) {
		t.Errorf("stderr missing trace event: %q", out)
	}
	if strings.Contains(out, secret) || strings.Contains(out, "raw-key") {
		t.Errorf("trace leaked secret: %q", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Errorf("trace missing redaction marker: %q", out)
	}
}

func TestOpenTraceLoggerTUIFileRouting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JOKOD_DEBUG", "")
	t.Setenv("JOKOD_LOG", "")
	t.Setenv("JOKOD_LOG_FILE", "")

	var stderr bytes.Buffer
	logger, closeLog, settings, err := openTraceLogger("tui", cliOptions{debug: true}, nil, &stderr, "")
	if err != nil {
		t.Fatalf("openTraceLogger: %v", err)
	}
	if !settings.enabled {
		t.Fatal("logging not enabled")
	}
	logger.Log("tui.event", map[string]any{"mode": "tui"})
	closeLog()
	if stderr.Len() != 0 {
		t.Errorf("TUI logging should not write to stderr: %q", stderr.String())
	}
	path := filepath.Join(home, ".jokod", "jokod.log")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read default TUI log: %v", err)
	}
	if !strings.Contains(string(data), `"event":"tui.event"`) {
		t.Errorf("log file missing event: %q", data)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("log file mode = %o, want 600", info.Mode().Perm())
	}

	// Explicit log file path overrides the TUI default.
	explicit := filepath.Join(t.TempDir(), "nested", "trace.log")
	logger, closeLog, _, err = openTraceLogger("tui", cliOptions{debug: true, logFile: explicit}, nil, &stderr, "")
	if err != nil {
		t.Fatalf("openTraceLogger explicit: %v", err)
	}
	logger.Log("explicit.event", nil)
	closeLog()
	data, err = os.ReadFile(explicit)
	if err != nil {
		t.Fatalf("read explicit log: %v", err)
	}
	if !strings.Contains(string(data), `"event":"explicit.event"`) {
		t.Errorf("explicit log missing event: %q", data)
	}
}

func TestAgentTraceLogsRequestToolAndCompactionEvents(t *testing.T) {
	var logBuf bytes.Buffer
	secret := "sk-trace-secret-999"
	logger, closeLog, _, err := openTraceLogger("headless", cliOptions{debug: true}, nil, &logBuf, secret)
	if err != nil {
		t.Fatalf("openTraceLogger: %v", err)
	}
	defer closeLog()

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
		provider: "openai",
		baseURL:  server.URL,
		key:      secret,
		model:    "test-model",
		trace:    logger,
		send:     func(tea.Msg) {},
		history:  []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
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
	toolAgent := &Agent{root: root, trace: logger, send: func(tea.Msg) {}}
	readCall := ToolCall{ID: "call_1"}
	readCall.Function.Name = "read"
	readCall.Function.Arguments = `{"path":"note.txt"}`
	out := toolAgent.call(context.Background(), readCall)
	if !strings.Contains(out, "hello") {
		t.Errorf("read output = %q", out)
	}
	bashCall := ToolCall{ID: "call_2"}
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
	history := []Message{{Role: "system", Content: "sys"}}
	for i := 0; i < 5; i++ {
		history = append(history,
			Message{Role: "user", Content: strings.Repeat("u", 80)},
			Message{Role: "assistant", Content: strings.Repeat("a", 80)},
			Message{Role: "tool", Content: strings.Repeat("t", 120)},
		)
	}
	compactAgent := &Agent{history: history, contextLimit: 100, trace: logger}
	res := compactAgent.compactHistory(context.Background())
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

func TestRunHeadlessDebugLogsToStderr(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("JOKOD_DEBUG", "")
	t.Setenv("JOKOD_LOG", "")
	t.Setenv("JOKOD_LOG_FILE", "")
	t.Setenv("OPENAI_API_KEY", "sk-headless-secret")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2,\"total_tokens\":6}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "say hi",
		debug:      true,
		overrides:  RuntimeOverrides{BaseURL: server.URL},
	}, &stdout, &stderr, strings.NewReader(""))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "Hello" {
		t.Errorf("stdout = %q", stdout.String())
	}
	entries := traceEntries(t, stderr.String())
	if findTraceEvent(entries, "request.start") == nil || findTraceEvent(entries, "request.end") == nil || findTraceEvent(entries, "session.save") == nil {
		t.Errorf("stderr missing expected trace events:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "sk-headless-secret") {
		t.Errorf("debug stderr leaked API key:\n%s", stderr.String())
	}
}
