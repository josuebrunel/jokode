package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupHeadlessTest(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-automation")
	t.Chdir(t.TempDir())
}

func parseNDJSONEvents(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for i, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("stdout line %d is not JSON (%v): %q", i+1, err, line)
		}
		events = append(events, event)
	}
	return events
}

func eventsByType(events []map[string]any) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, event := range events {
		typ, _ := event["type"].(string)
		out[typ] = append(out[typ], event)
	}
	return out
}

func TestParseHeadlessAutomationFlags(t *testing.T) {
	opts, err := parseArgs([]string{
		"run", "--json", "--mode", "plan", "--max-turns", "4", "--timeout", "30s", "--prompt-file", "prompt.txt",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.command != cmdRun || !opts.jsonOutput || opts.runMode != "plan" || opts.maxTurns != 4 || opts.timeout != 30*time.Second || opts.promptFile != "prompt.txt" {
		t.Errorf("opts = %+v", opts)
	}
	if opts.runMessage != "" {
		t.Errorf("runMessage = %q, want empty with prompt-file", opts.runMessage)
	}

	opts, err = parseArgs([]string{"--run", "hello", "--json", "--mode", "build"})
	if err != nil {
		t.Fatalf("parseArgs top-level: %v", err)
	}
	if opts.command != cmdRun || opts.runMessage != "hello" || !opts.jsonOutput || opts.runMode != "build" {
		t.Errorf("top-level opts = %+v", opts)
	}

	opts, err = parseArgs([]string{"run", "--stdin", "--timeout", "1m"})
	if err != nil || opts.command != cmdRun || !opts.stdinPrompt || opts.timeout != time.Minute {
		t.Errorf("stdin opts = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"run", "-f", "prompt.txt"})
	if err != nil || opts.promptFile != "prompt.txt" {
		t.Errorf("short prompt-file opts = %+v, %v", opts, err)
	}

	bad := [][]string{
		{"run", "--json"},
		{"run", "--prompt-file", "p", "--stdin"},
		{"run", "--prompt-file", "p", "hello"},
		{"run", "--stdin", "hello"},
		{"run", "--mode", "weird", "hi"},
		{"run", "--max-turns", "-1", "hi"},
		{"run", "--timeout", "nope", "hi"},
		{"run", "--timeout", "-1s", "hi"},
	}
	for _, args := range bad {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) should fail", args)
		}
	}

	var usage bytes.Buffer
	printUsage(&usage)
	for _, want := range []string{"--json", "--mode plan|build", "--max-turns", "--timeout", "--prompt-file", "--stdin"} {
		if !strings.Contains(usage.String(), want) {
			t.Errorf("usage missing %q:\n%s", want, usage.String())
		}
	}
}

func TestHeadlessJSONEventsAndApprovals(t *testing.T) {
	setupHeadlessTest(t)
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "bash", `{"command":"printf json-ok"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("done"),
			finishChunk("stop", 20, 2, 3, 23),
			"[DONE]",
		),
	)

	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:     cmdRun,
		runMessage:  "run a tool",
		jsonOutput:  true,
		permissions: map[string]string{"bash": "ask"},
		overrides:   RuntimeOverrides{BaseURL: fp.server.URL},
	}, &stdout, &stderr, strings.NewReader("1\n"))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}

	events := parseNDJSONEvents(t, stdout.String())
	byType := eventsByType(events)
	for _, typ := range []string{"run_start", "delta", "tool_call", "tool_start", "tool_end", "approval", "approval_result", "usage", "result"} {
		if len(byType[typ]) == 0 {
			t.Errorf("missing %q event; events=%v", typ, byType)
		}
	}
	runStart := byType["run_start"][0]
	if runStart["mode"] != "build" || runStart["provider"] != "openai" || runStart["auto"] != false {
		t.Errorf("run_start = %#v", runStart)
	}
	if len(byType["delta"]) == 0 || byType["delta"][0]["text"] != "done" {
		t.Errorf("delta events = %#v", byType["delta"])
	}
	if len(byType["usage"]) != 2 {
		t.Errorf("usage events = %d, want 2", len(byType["usage"]))
	}
	approval := byType["approval"][0]
	if approval["tool"] != "bash" || approval["target"] != "printf json-ok" || !strings.Contains(fmt.Sprint(approval["prompt"]), "Warning") {
		t.Errorf("approval event = %#v", approval)
	}
	approvalResult := byType["approval_result"][0]
	if approvalResult["approved"] != true || approvalResult["tool"] != "bash" {
		t.Errorf("approval_result = %#v", approvalResult)
	}
	toolStart := byType["tool_start"][0]
	if toolStart["name"] != "bash" || toolStart["detail"] != "printf json-ok" {
		t.Errorf("tool_start = %#v", toolStart)
	}
	toolEnd := byType["tool_end"][0]
	if toolEnd["name"] != "bash" || toolEnd["target"] != "printf json-ok" || toolEnd["status"] != "ok" || toolEnd["output_chars"] != float64(len("json-ok")) {
		t.Errorf("tool_end = %#v", toolEnd)
	}
	result := byType["result"][0]
	if result["status"] != "ok" || result["content"] != "done" {
		t.Errorf("result = %#v", result)
	}
	if result["prompt_tokens"] != float64(30) || result["cached_tokens"] != float64(2) ||
		result["output_tokens"] != float64(8) || result["total_tokens"] != float64(38) {
		t.Errorf("result usage = %#v", result)
	}
	sessionID, _ := result["session_id"].(string)
	if sessionID == "" {
		t.Errorf("result session_id missing: %#v", result)
	}
	if strings.Contains(stderr.String(), "[tool]") || strings.Contains(stderr.String(), "[thinking]") {
		t.Errorf("JSON mode should suppress plain tool status on stderr:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "Permission required: bash") {
		t.Errorf("approval prompt missing from stderr:\n%s", stderr.String())
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	loaded, err := store.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession(%s): %v", sessionID, err)
	}
	if len(loaded.Messages) != 5 || loaded.Title != "run a tool" {
		t.Errorf("saved session = title %q messages %d", loaded.Title, len(loaded.Messages))
	}
}

func TestHeadlessPromptFromFileAndStdin(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, opts *cliOptions) string
		want  string
	}{
		{
			name: "file",
			setup: func(t *testing.T, opts *cliOptions) string {
				path := filepath.Join(t.TempDir(), "prompt.txt")
				if err := os.WriteFile(path, []byte("prompt from file\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				opts.promptFile = path
				return ""
			},
			want: "prompt from file",
		},
		{
			name: "stdin",
			setup: func(t *testing.T, opts *cliOptions) string {
				opts.stdinPrompt = true
				return "prompt from stdin\n"
			},
			want: "prompt from stdin",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupHeadlessTest(t)
			fp := newFakeProvider(t, sseHandler(
				contentChunk("ok"),
				finishChunk("stop", 3, 0, 1, 4),
				"[DONE]",
			))
			opts := cliOptions{
				command:   cmdRun,
				overrides: RuntimeOverrides{BaseURL: fp.server.URL},
			}
			input := tc.setup(t, &opts)
			var stdout, stderr bytes.Buffer
			if err := runHeadless(opts, &stdout, &stderr, strings.NewReader(input)); err != nil {
				t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
			}
			if got := strings.TrimSpace(stdout.String()); got != "ok" {
				t.Errorf("stdout = %q, want ok", got)
			}
			requests := fp.Requests()
			if len(requests) != 1 {
				t.Fatalf("requests = %d, want 1", len(requests))
			}
			if len(requests[0].Messages) != 2 || messageContent(requests[0].Messages[1]) != tc.want {
				t.Errorf("provider messages = %#v, want user prompt %q", requests[0].Messages, tc.want)
			}
			store, err := NewSessionStore()
			if err != nil {
				t.Fatalf("NewSessionStore: %v", err)
			}
			defer store.Close()
			sessions, err := store.ListSessions(5)
			if err != nil || len(sessions) != 1 {
				t.Fatalf("ListSessions = %v, %v", sessions, err)
			}
			if sessions[0].Title != tc.want {
				t.Errorf("session title = %q, want %q", sessions[0].Title, tc.want)
			}
		})
	}

	t.Run("errors", func(t *testing.T) {
		setupHeadlessTest(t)
		emptyFile := filepath.Join(t.TempDir(), "empty.txt")
		if err := os.WriteFile(emptyFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			opts cliOptions
			in   string
			want string
		}{
			{cliOptions{promptFile: filepath.Join(t.TempDir(), "missing.txt")}, "", "read prompt file"},
			{cliOptions{promptFile: emptyFile}, "", "is empty"},
			{cliOptions{stdinPrompt: true}, "  \n", "stdin prompt is empty"},
		}
		for _, tc := range cases {
			var stdout, stderr bytes.Buffer
			err := runHeadlessWithContext(context.Background(), tc.opts, &stdout, &stderr, strings.NewReader(tc.in))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("opts=%+v err=%v, want %q", tc.opts, err, tc.want)
			}
		}
	})
}

func TestHeadlessModePlanRefusesWrites(t *testing.T) {
	setupHeadlessTest(t)
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "write", `{"path":"plan-created.txt","content":"nope"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("plan handled"),
			finishChunk("stop", 12, 0, 2, 14),
			"[DONE]",
		),
	)
	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "make a plan",
		runMode:    "plan",
		jsonOutput: true,
		overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
	}, &stdout, &stderr, strings.NewReader(""))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if _, err := os.Stat("plan-created.txt"); !os.IsNotExist(err) {
		t.Errorf("plan mode created file: err=%v", err)
	}
	requests := fp.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	if len(requests[1].Messages) != 4 {
		t.Fatalf("second request messages = %d, want 4", len(requests[1].Messages))
	}
	if got := messageContent(requests[1].Messages[3]); got != "error: write not allowed in plan mode" {
		t.Errorf("tool result = %q, want plan mode refusal", got)
	}
	byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
	if len(byType["approval"]) != 0 {
		t.Errorf("plan mode write should not ask approval: %#v", byType["approval"])
	}
	if len(byType["result"]) != 1 || byType["result"][0]["status"] != "ok" || byType["result"][0]["content"] != "plan handled" {
		t.Errorf("result = %#v", byType["result"])
	}
}

func TestHeadlessMaxTurnsAndTimeout(t *testing.T) {
	t.Run("max-turns", func(t *testing.T) {
		setupHeadlessTest(t)
		handler := sseHandler(
			toolCallChunk(0, "call_1", "ls", `{}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		)
		fp := newFakeProvider(t, handler, handler, handler)
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "loop forever",
			maxTurns:   2,
			jsonOutput: true,
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err == nil || !strings.Contains(err.Error(), "stopped after 2 turns") {
			t.Fatalf("err = %v, want stopped after 2 turns", err)
		}
		if exitCodeForError(err) != 1 {
			t.Errorf("exit code = %d, want 1", exitCodeForError(err))
		}
		if requests := fp.Requests(); len(requests) != 2 {
			t.Errorf("requests = %d, want 2", len(requests))
		}
		byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
		if len(byType["result"]) != 1 || byType["result"][0]["status"] != "error" ||
			!strings.Contains(fmt.Sprint(byType["result"][0]["error"]), "stopped after 2 turns") {
			t.Errorf("result = %#v", byType["result"])
		}
		store, storeErr := NewSessionStore()
		if storeErr != nil {
			t.Fatalf("NewSessionStore: %v", storeErr)
		}
		defer store.Close()
		sessions, listErr := store.ListSessions(5)
		if listErr != nil || len(sessions) != 1 {
			t.Errorf("incremental session not saved: sessions=%v err=%v", sessions, listErr)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		setupHeadlessTest(t)
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		fp := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		})
		var stdout, stderr bytes.Buffer
		start := time.Now()
		err := runHeadlessWithContext(context.Background(), cliOptions{
			command:    cmdRun,
			runMessage: "slow",
			timeout:    50 * time.Millisecond,
			jsonOutput: true,
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "run timed out after 50ms") {
			t.Fatalf("err = %v, want run timeout", err)
		}
		if time.Since(start) > 2*time.Second {
			t.Errorf("timeout took too long: %v", time.Since(start))
		}
		if exitCodeForError(err) != 124 {
			t.Errorf("exit code = %d, want 124", exitCodeForError(err))
		}
		byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
		if len(byType["result"]) != 1 || byType["result"][0]["status"] != "timeout" ||
			!strings.Contains(fmt.Sprint(byType["result"][0]["error"]), "run timed out") {
			t.Errorf("result = %#v", byType["result"])
		}
	})
}

func TestHeadlessCancellationSavesProgressAndExitCode(t *testing.T) {
	setupHeadlessTest(t)
	secondStarted := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var secondOnce bool
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "ls", `{}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", contentChunk("partial"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if !secondOnce {
				secondOnce = true
				close(secondStarted)
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
		},
	)

	ctx, cancel := context.WithCancel(context.Background())
	var stdout, stderr bytes.Buffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- runHeadlessWithContext(ctx, cliOptions{
			command:    cmdRun,
			runMessage: "cancel me",
			jsonOutput: true,
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
	}()

	select {
	case <-secondStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second provider request")
	}
	cancel()
	var err error
	select {
	case err = <-errCh:
	case <-time.After(3 * time.Second):
		t.Fatal("runHeadless did not return after cancellation")
	}
	if err == nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "run cancelled") {
		t.Fatalf("err = %v, want cancellation", err)
	}
	if exitCodeForError(err) != 130 {
		t.Errorf("exit code = %d, want 130", exitCodeForError(err))
	}
	byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
	if len(byType["result"]) != 1 || byType["result"][0]["status"] != "cancelled" ||
		!strings.Contains(fmt.Sprint(byType["result"][0]["error"]), "run cancelled") {
		t.Errorf("result = %#v", byType["result"])
	}
	if len(fp.Requests()) != 2 {
		t.Errorf("provider requests = %d, want 2", len(fp.Requests()))
	}

	store, storeErr := NewSessionStore()
	if storeErr != nil {
		t.Fatalf("NewSessionStore: %v", storeErr)
	}
	defer store.Close()
	sessions, listErr := store.ListSessions(5)
	if listErr != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v; want 1 saved session", sessions, listErr)
	}
	if sessions[0].Title != "cancel me" {
		t.Errorf("session title = %q", sessions[0].Title)
	}
	loaded, loadErr := store.LoadSession(sessions[0].ID)
	if loadErr != nil {
		t.Fatalf("LoadSession: %v", loadErr)
	}
	if len(loaded.Messages) < 4 {
		t.Errorf("saved messages = %d, want completed tool turn preserved", len(loaded.Messages))
	}
	if loaded.PromptTokens != 10 || loaded.OutputTokens != 5 {
		t.Errorf("saved usage = %d/%d, want 10/5", loaded.PromptTokens, loaded.OutputTokens)
	}
}

func TestExitCodeForError(t *testing.T) {
	if got := exitCodeForError(nil); got != 0 {
		t.Errorf("nil exit = %d, want 0", got)
	}
	if got := exitCodeForError(fmt.Errorf("wrap: %w", context.Canceled)); got != 130 {
		t.Errorf("cancel exit = %d, want 130", got)
	}
	if got := exitCodeForError(fmt.Errorf("wrap: %w", context.DeadlineExceeded)); got != 124 {
		t.Errorf("timeout exit = %d, want 124", got)
	}
	if got := exitCodeForError(errors.New("boom")); got != 1 {
		t.Errorf("error exit = %d, want 1", got)
	}
}
