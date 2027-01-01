package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWriteModelsUsesCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	var buf bytes.Buffer
	if err := writeModels(&buf, store, "google"); err != nil {
		t.Fatalf("writeModels: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) == 0 {
		t.Fatal("expected model output")
	}
	foundNeon := false
	for _, line := range lines {
		if !strings.HasPrefix(line, "google/") {
			t.Errorf("unexpected line for google filter: %q", line)
		}
		if line == "google/gemini-4-neon" {
			foundNeon = true
		}
	}
	if !foundNeon {
		t.Errorf("google/gemini-4-neon missing from output:\n%s", buf.String())
	}

	if err := writeModels(&bytes.Buffer{}, store, "missing"); err == nil {
		t.Error("expected error for unknown provider filter")
	}
}

func TestPrintSessions(t *testing.T) {
	var empty bytes.Buffer
	printSessions(&empty, nil)
	if !strings.Contains(empty.String(), "No sessions found") {
		t.Errorf("empty output = %q", empty.String())
	}

	var buf bytes.Buffer
	printSessions(&buf, []SessionSummary{{
		ID:           "sess-123",
		Title:        "Fix tests",
		Model:        "gpt-6.3-astra",
		UpdatedAt:    time.Now().Unix(),
		PromptTokens: 1200,
		OutputTokens: 300,
	}})
	out := buf.String()
	for _, want := range []string{"ID", "sess-123", "Fix tests", "gpt-6.3-astra", "1.2K/300"} {
		if !strings.Contains(out, want) {
			t.Errorf("sessions output missing %q:\n%s", want, out)
		}
	}
}

func TestRunHeadlessStreamsAndSavesSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2,\"total_tokens\":6}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "say hi",
		overrides:  RuntimeOverrides{BaseURL: server.URL},
	}, &stdout, &stderr, strings.NewReader(""))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}
	if requests != 1 {
		t.Errorf("requests = %d, want 1", requests)
	}
	if got := strings.TrimSpace(stdout.String()); got != "Hello world" {
		t.Errorf("stdout = %q, want Hello world", got)
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	sessions, err := store.ListSessions(5)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(sessions))
	}
	if sessions[0].Title != "say hi" {
		t.Errorf("session title = %q", sessions[0].Title)
	}
	if sessions[0].PromptTokens != 4 || sessions[0].OutputTokens != 2 {
		t.Errorf("session tokens = %d/%d, want 4/2", sessions[0].PromptTokens, sessions[0].OutputTokens)
	}
	loaded, err := store.LoadSession(sessions[0].ID)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(loaded.Messages) != 3 {
		t.Errorf("messages = %d, want system+user+assistant", len(loaded.Messages))
	}
	if loaded.Messages[len(loaded.Messages)-1].Content != "Hello world" {
		t.Errorf("assistant content = %q", loaded.Messages[len(loaded.Messages)-1].Content)
	}
}

func TestHelpListsCommands(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
		opts, err := parseArgs(args)
		if err != nil || opts.command != cmdHelp {
			t.Errorf("parseArgs(%v) = %+v, %v; want cmdHelp", args, opts, err)
		}
	}
	opts, err := parseArgs([]string{"run", "--help"})
	if err != nil || opts.command != cmdHelp {
		t.Errorf("parseArgs(run --help) = %+v, %v; want cmdHelp", opts, err)
	}

	var buf bytes.Buffer
	printUsage(&buf)
	out := buf.String()
	for _, want := range []string{
		"Usage: jokod",
		"Commands:",
		"init",
		"sessions",
		"resume <id>",
		"continue",
		"models [provider]",
		"run [flags] <message>",
		"sync [source]",
		"permissions",
		"help",
		"--allow",
		"--auto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("usage output missing %q:\n%s", want, out)
		}
	}
}

func TestSaveAgentSessionRequiresExchange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	cases := []struct {
		name      string
		history   []Message
		wantSaved bool
	}{
		{"system only", []Message{{Role: "system", Content: "sys"}}, false},
		{"user only", []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}}, false},
		{"user and assistant", []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}}, true},
	}
	for i, tc := range cases {
		agent := &Agent{
			history:   tc.history,
			sessionID: fmt.Sprintf("sess-exchange-%d", i),
			title:     tc.name,
			model:     "test-model",
		}
		if err := saveAgentSession(store, agent, 0); err != nil {
			t.Fatalf("%s: saveAgentSession: %v", tc.name, err)
		}
		if _, err := store.LoadSession(agent.sessionID); tc.wantSaved && err != nil {
			t.Errorf("%s: session should be saved: %v", tc.name, err)
		} else if !tc.wantSaved && err == nil {
			t.Errorf("%s: session should not be saved", tc.name)
		}
	}
}
