package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func newBashTestAgent(t *testing.T, timeout time.Duration) *Agent {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { root.Close() })
	t.Chdir(dir)
	agent := &Agent{
		root:        root,
		model:       "test-model",
		bashTimeout: timeout,
		send:        func(tea.Msg) {},
	}
	t.Cleanup(agent.stopBashJobs)
	return agent
}

func extractJobID(t *testing.T, out string) string {
	t.Helper()
	match := regexp.MustCompile(`job-\d+`).FindString(out)
	if match == "" {
		t.Fatalf("no job id in output: %q", out)
	}
	return match
}

func pollJobUntil(t *testing.T, agent *Agent, id, contains string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		out := agent.call(context.Background(), testToolCall("bash", `{"action":"poll","job_id":"`+id+`"}`))
		last = out
		if strings.Contains(out, contains) {
			return out
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("poll %s never contained %q; last output:\n%s", id, contains, last)
	return ""
}

func TestResolveBashTimeoutSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	t.Setenv("OPENAI_API_KEY", "sk-bash")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.BashTimeout != defaultBashTimeout {
		t.Errorf("default bash timeout = %v, want %v", rc.BashTimeout, defaultBashTimeout)
	}

	t.Setenv("JOKOD_BASH_TIMEOUT", "45s")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env: %v", err)
	}
	if rc.BashTimeout != 45*time.Second {
		t.Errorf("env bash timeout = %v, want 45s", rc.BashTimeout)
	}

	store.cfgMu.Lock()
	store.cfg.BashTimeout = "30s"
	store.cfgMu.Unlock()
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config: %v", err)
	}
	if rc.BashTimeout != 30*time.Second {
		t.Errorf("config bash timeout = %v, want 30s", rc.BashTimeout)
	}

	rc, err = store.ResolveConfigWithOverrides(RuntimeOverrides{BashTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("ResolveConfig override: %v", err)
	}
	if rc.BashTimeout != 10*time.Second {
		t.Errorf("override bash timeout = %v, want 10s", rc.BashTimeout)
	}

	if _, err := store.ResolveConfigWithOverrides(RuntimeOverrides{BashTimeout: -time.Second}); err == nil {
		t.Error("negative bash override should fail")
	}
	t.Setenv("JOKOD_BASH_TIMEOUT", "nope")
	store.cfgMu.Lock()
	store.cfg.BashTimeout = ""
	store.cfgMu.Unlock()
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "bash_timeout") {
		t.Errorf("invalid env timeout error = %v", err)
	}
	t.Setenv("JOKOD_BASH_TIMEOUT", "0s")
	if _, err := store.ResolveConfig(); err == nil {
		t.Error("zero env bash timeout should fail")
	}
}

func TestParseBashTimeoutFlag(t *testing.T) {
	opts, err := parseArgs([]string{"run", "--bash-timeout", "90s", "hello"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.overrides.BashTimeout != 90*time.Second {
		t.Errorf("bash timeout = %v, want 90s", opts.overrides.BashTimeout)
	}
	if _, err := parseArgs([]string{"run", "--bash-timeout", "-1s", "hello"}); err == nil {
		t.Error("negative --bash-timeout should fail")
	}
	var usage bytes.Buffer
	printUsage(&usage)
	if !strings.Contains(usage.String(), "--bash-timeout") {
		t.Error("help missing --bash-timeout")
	}
}

func TestBashTimeoutAndCancellation(t *testing.T) {
	agent := newBashTestAgent(t, 60*time.Millisecond)

	start := time.Now()
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"sleep 5; echo finished"}`))
	elapsed := time.Since(start)
	if !strings.Contains(out, "timed out after 60ms") {
		t.Errorf("timeout output = %q", out)
	}
	if strings.Contains(out, "finished") {
		t.Errorf("timed-out command kept running: %q", out)
	}
	if elapsed > 2*time.Second {
		t.Errorf("timeout took %v, want well under 2s", elapsed)
	}

	// The timeout error carries exit code 124 for traces.
	_, err := agent.runBashForeground(context.Background(), "sleep 5", 0, nil)
	var timeoutErr *bashTimeoutError
	if !errors.As(err, &timeoutErr) || timeoutErr.ExitCode() != 124 {
		t.Errorf("timeout error = %v", err)
	}

	// Parent cancellation kills the process group promptly.
	agent.bashTimeout = 30 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start = time.Now()
	out, err = agent.runBashForeground(ctx, "sleep 5; echo finished", 0, nil)
	var cancelledErr *bashCancelledError
	if !errors.As(err, &cancelledErr) || cancelledErr.ExitCode() != 130 {
		t.Errorf("cancel error = %v", err)
	}
	if strings.Contains(out, "finished") {
		t.Errorf("cancelled command kept running: %q", out)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("cancellation took %v, want well under 2s", elapsed)
	}

	// Per-call override beats the configured timeout, and invalid values fail.
	if d, err := agent.effectiveBashTimeout(7); err != nil || d != 7*time.Second {
		t.Errorf("effectiveBashTimeout(7) = %v, %v", d, err)
	}
	if _, err := agent.effectiveBashTimeout(-1); err == nil {
		t.Error("negative timeout_seconds should fail")
	}
	out = agent.call(context.Background(), testToolCall("bash", `{"command":"echo hi","timeout_seconds":-1}`))
	if !strings.Contains(out, "timeout_seconds") {
		t.Errorf("negative per-call timeout output = %q", out)
	}
}

func TestBashStreamsOutputTail(t *testing.T) {
	agent := newBashTestAgent(t, 10*time.Second)
	lines := make(chan string, 20)
	agent.send = func(msg tea.Msg) {
		if m, ok := msg.(toolOutputMsg); ok && m.name == "bash" {
			lines <- m.line
		}
	}
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"echo stream-one; sleep 0.25; echo stream-two"}`))
	close(lines)
	var got []string
	for line := range lines {
		got = append(got, line)
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{"stream-one", "stream-two"} {
		if !strings.Contains(joined, want) {
			t.Errorf("streamed lines missing %q: %q", want, joined)
		}
		if !strings.Contains(out, want) {
			t.Errorf("final output missing %q: %q", want, out)
		}
	}
}

func TestBashOutputCap(t *testing.T) {
	capture := newBashOutput(func(string) {})
	payload := strings.Repeat("x", maxBashCapture) + "TAIL"
	if n, err := capture.Write([]byte(payload)); err != nil || n != len(payload) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	snapshot, truncated := capture.Snapshot()
	if !truncated || len(snapshot) > maxBashCapture {
		t.Errorf("snapshot len=%d truncated=%v", len(snapshot), truncated)
	}
	if !strings.HasSuffix(snapshot, "TAIL") || strings.HasPrefix(snapshot, "x") && len(snapshot) != maxBashCapture {
		t.Errorf("snapshot tail unexpected: len=%d", len(snapshot))
	}
	chunk, missed := capture.ReadNew()
	if !missed || !strings.HasSuffix(chunk, "TAIL") || len(chunk) > maxBashCapture {
		t.Errorf("ReadNew len=%d missed=%v", len(chunk), missed)
	}
}

func TestBashLargeOutputIsCapped(t *testing.T) {
	agent := newBashTestAgent(t, 10*time.Second)
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"yes a | head -n 70000"}`))
	if len(out) > 12000 {
		t.Errorf("large bash output should be capped, got %d chars", len(out))
	}
	if !strings.Contains(out, "truncated") {
		t.Errorf("large bash output missing truncation marker: %q", out[:min(len(out), 200)])
	}
}

func TestBashBackgroundJobs(t *testing.T) {
	agent := newBashTestAgent(t, 10*time.Second)

	startOut := agent.call(context.Background(), testToolCall("bash", `{"action":"start","command":"echo one; sleep 0.15; echo two"}`))
	id := extractJobID(t, startOut)
	if !strings.Contains(startOut, "started bash "+id) {
		t.Errorf("start output = %q", startOut)
	}
	first := pollJobUntil(t, agent, id, "one")
	if !strings.Contains(first, "running") {
		t.Errorf("first poll = %q, want running", first)
	}
	finished := pollJobUntil(t, agent, id, "exited code 0")
	if !strings.Contains(finished, "two") {
		t.Errorf("finished poll missing new output: %q", finished)
	}
	again := agent.call(context.Background(), testToolCall("bash", `{"action":"poll","job_id":"`+id+`"}`))
	if !strings.Contains(again, "exited code 0") || !strings.Contains(again, "no new output") {
		t.Errorf("second poll = %q", again)
	}
	list := agent.call(context.Background(), testToolCall("bash", `{"action":"list"}`))
	if !strings.Contains(list, id) || !strings.Contains(list, "exited code 0") {
		t.Errorf("list = %q", list)
	}

	killOut := agent.call(context.Background(), testToolCall("bash", `{"action":"start","command":"sleep 5"}`))
	killID := extractJobID(t, killOut)
	killed := agent.call(context.Background(), testToolCall("bash", `{"action":"kill","job_id":"`+killID+`"}`))
	if !strings.Contains(killed, "killed bash "+killID) {
		t.Errorf("kill output = %q", killed)
	}
	polled := agent.call(context.Background(), testToolCall("bash", `{"action":"poll","job_id":"`+killID+`"}`))
	if !strings.Contains(polled, "killed") {
		t.Errorf("killed job poll = %q", polled)
	}

	unknown := agent.call(context.Background(), testToolCall("bash", `{"action":"poll","job_id":"job-999"}`))
	if !strings.Contains(unknown, "unknown bash job") {
		t.Errorf("unknown job output = %q", unknown)
	}
}

func TestBashBackgroundJobTimeout(t *testing.T) {
	agent := newBashTestAgent(t, 10*time.Second)
	startOut := agent.call(context.Background(), testToolCall("bash", `{"action":"start","command":"sleep 5","timeout_seconds":1}`))
	id := extractJobID(t, startOut)
	polled := pollJobUntil(t, agent, id, "timed out after 1s")
	if !strings.Contains(polled, "timed out") {
		t.Errorf("timed-out job poll = %q", polled)
	}
}

func TestHeadlessStreamsBashOutput(t *testing.T) {
	t.Run("plain stderr", func(t *testing.T) {
		setupHeadlessTest(t)
		fp := newFakeProvider(t,
			sseHandler(
				toolCallChunk(0, "call_1", "bash", `{"command":"echo stream-one; sleep 0.25; echo stream-two"}`),
				finishChunk("tool_calls", 10, 0, 5, 15),
				"[DONE]",
			),
			sseHandler(
				contentChunk("done"),
				finishChunk("stop", 10, 0, 5, 15),
				"[DONE]",
			),
		)
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "run command",
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "done") {
			t.Errorf("stdout = %q", stdout.String())
		}
		for _, want := range []string{"[bash] stream-one", "[bash] stream-two"} {
			if !strings.Contains(stderr.String(), want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr.String())
			}
		}
	})

	t.Run("json event", func(t *testing.T) {
		setupHeadlessTest(t)
		fp := newFakeProvider(t,
			sseHandler(
				toolCallChunk(0, "call_1", "bash", `{"command":"echo stream-one; sleep 0.25; echo stream-two"}`),
				finishChunk("tool_calls", 10, 0, 5, 15),
				"[DONE]",
			),
			sseHandler(
				contentChunk("done"),
				finishChunk("stop", 10, 0, 5, 15),
				"[DONE]",
			),
		)
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "run command",
			jsonOutput: true,
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
		if len(byType["tool_output"]) == 0 {
			t.Fatalf("missing tool_output events: %s", stdout.String())
		}
		found := false
		for _, event := range byType["tool_output"] {
			if event["name"] == "bash" && event["line"] == "stream-two" {
				found = true
			}
		}
		if !found {
			t.Errorf("tool_output events missing stream-two tail: %#v", byType["tool_output"])
		}
		if strings.Contains(stderr.String(), "[bash]") {
			t.Errorf("JSON mode should not write bash stream lines to stderr: %q", stderr.String())
		}
	})
}

func TestTUIStreamsBashTail(t *testing.T) {
	agent := &Agent{model: "test-model", contextLimit: 1000, bashTimeout: 10 * time.Second}
	m := newModel(agent)
	m.width, m.height = 120, 35
	m.cancel = func() {}
	m.started = time.Now()
	m.Update(toolMsg("bash make test"))
	m.Update(toolStartMsg{name: "bash", detail: "make test"})
	base := m.view.Height()
	m.Update(toolOutputMsg{name: "bash", line: "PASS ok"})
	if m.view.Height() != base-1 {
		t.Errorf("stream tail should reserve one line: got %d, want %d", m.view.Height(), base-1)
	}
	view := ansi.Strip(m.waiting())
	if !strings.Contains(view, "$ make test") || !strings.Contains(view, "PASS ok") {
		t.Errorf("waiting status missing command/tail: %q", view)
	}
	m.Update(toolEndMsg{name: "bash"})
	if m.toolTail != "" {
		t.Errorf("toolEnd should clear tail, got %q", m.toolTail)
	}
	if strings.Contains(ansi.Strip(m.waiting()), "PASS ok") {
		t.Errorf("tail still visible after toolEnd: %q", ansi.Strip(m.waiting()))
	}
	m.Update(toolOutputMsg{name: "bash", line: "late"})
	m.Update(phaseMsg{phase: phaseWaiting})
	if m.toolTail != "" {
		t.Errorf("phase change should clear tail, got %q", m.toolTail)
	}
}

func TestBashJobsStoppedWithRuntime(t *testing.T) {
	// stopBashJobs terminates running background jobs.
	agent := newBashTestAgent(t, 10*time.Second)
	startOut := agent.call(context.Background(), testToolCall("bash", `{"action":"start","command":"sleep 30"}`))
	id := extractJobID(t, startOut)
	done := make(chan struct{})
	go func() {
		agent.stopBashJobs()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stopBashJobs did not finish promptly")
	}
	polled := agent.call(context.Background(), testToolCall("bash", `{"action":"poll","job_id":"`+id+`"}`))
	if !strings.Contains(polled, "killed") {
		t.Errorf("job status after stopBashJobs = %q", polled)
	}
}
