package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestSaveAgentSessionPreservesCreatedAtAndRestoresOnResume(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &Agent{
		store:     store,
		sessionID: "sess-created",
		title:     "created",
		model:     "test-model",
		createdAt: 12345,
		history: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hello"},
		},
	}
	if err := saveAgentSession(store, agent); err != nil {
		t.Fatalf("saveAgentSession: %v", err)
	}
	loaded, err := store.LoadSession("sess-created")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.CreatedAt != 12345 {
		t.Errorf("created_at = %d, want 12345", loaded.CreatedAt)
	}

	restored := &Agent{store: store}
	applySessionToAgent(restored, loaded)
	if restored.createdAt != 12345 {
		t.Errorf("restored createdAt = %d, want 12345", restored.createdAt)
	}
	if restored.title != "created" || restored.sessionID != "sess-created" {
		t.Errorf("restored session metadata = id %q title %q", restored.sessionID, restored.title)
	}
}

func TestAgentRunPersistsProgressBeforeCompletion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	secondRequest := make(chan struct{}, 1)
	releaseSecond := make(chan struct{})
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo hi\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"finish_reason":"tool_calls","delta":{}}],"usage":{"total_tokens":15,"prompt_tokens":10,"completion_tokens":5}}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		secondRequest <- struct{}{}
		<-releaseSecond
		fmt.Fprint(w, `data: {"choices":[{"finish_reason":"stop","delta":{"content":"done"}}],"usage":{"total_tokens":20,"prompt_tokens":12,"completion_tokens":8}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	agent := &Agent{
		provider:  "openai",
		baseURL:   server.URL,
		key:       "test",
		model:     "test-model",
		root:      root,
		store:     store,
		sessionID: "sess-progress",
		title:     "progress",
		history:   []Message{{Role: "system", Content: "sys"}},
		send:      func(tea.Msg) {},
	}
	done := make(chan struct{})
	go func() {
		agent.Run(context.Background(), "do work", false)
		close(done)
	}()

	select {
	case <-secondRequest:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second model request")
	}

	partial, err := store.LoadSession("sess-progress")
	if err != nil {
		t.Fatalf("partial session not persisted before run completion: %v", err)
	}
	if partial.Title != "progress" {
		t.Errorf("partial title = %q, want progress", partial.Title)
	}
	if len(partial.Messages) != 4 {
		t.Fatalf("partial messages = %d, want system+user+assistant+tool", len(partial.Messages))
	}
	if partial.Messages[2].Role != "assistant" || len(partial.Messages[2].ToolCalls) != 1 {
		t.Errorf("partial assistant message = %+v", partial.Messages[2])
	}
	if partial.Messages[3].Role != "tool" || !strings.Contains(partial.Messages[3].Content, "hi") {
		t.Errorf("partial tool result = %+v", partial.Messages[3])
	}
	if partial.PromptTokens != 10 || partial.OutputTokens != 5 {
		t.Errorf("partial usage = %d/%d, want 10/5", partial.PromptTokens, partial.OutputTokens)
	}

	close(releaseSecond)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for run completion")
	}

	final, err := store.LoadSession("sess-progress")
	if err != nil {
		t.Fatalf("final LoadSession: %v", err)
	}
	if len(final.Messages) != 5 {
		t.Errorf("final messages = %d, want 5", len(final.Messages))
	}
	if final.PromptTokens != 22 || final.OutputTokens != 13 {
		t.Errorf("final usage = %d/%d, want 22/13", final.PromptTokens, final.OutputTokens)
	}
}

func TestSaveProgressFailureWarnsWithoutCrashing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var sent []tea.Msg
	agent := &Agent{
		store:     store,
		sessionID: "sess-fail",
		title:     "fail",
		model:     "test-model",
		history: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "hello"},
		},
		send: func(msg tea.Msg) { sent = append(sent, msg) },
	}
	agent.saveProgress()
	if len(sent) != 1 {
		t.Fatalf("sent %d messages, want 1 warning", len(sent))
	}
	warn, ok := sent[0].(warnMsg)
	if !ok || !strings.Contains(string(warn), "Failed to save session progress") {
		t.Errorf("warning = %#v", sent[0])
	}
}

func TestRunHeadlessResumedSessionSavesIncrementally(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-test")

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	if err := store.SaveSession(&Session{
		ID:           "sess-resume",
		Title:        "Original title",
		Model:        "gpt-6.3-astra",
		CreatedAt:    777,
		Messages:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "old"}, {Role: "assistant", Content: "old answer"}},
		PromptTokens: 4,
		CachedTokens: 1,
		OutputTokens: 2,
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"finish_reason":"stop","delta":{"content":"again"}}],"usage":{"total_tokens":15,"prompt_tokens":10,"completion_tokens":5}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var stdout, stderr strings.Builder
	err = runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "next",
		sessionID:  "sess-resume",
		overrides:  RuntimeOverrides{BaseURL: server.URL},
	}, &stdout, &stderr, strings.NewReader(""))
	if err != nil {
		t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
	}

	store, err = NewSessionStore()
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer store.Close()
	loaded, err := store.LoadSession("sess-resume")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if loaded.CreatedAt != 777 {
		t.Errorf("created_at = %d, want 777", loaded.CreatedAt)
	}
	if loaded.Title != "Original title" {
		t.Errorf("title = %q, want preserved title", loaded.Title)
	}
	if len(loaded.Messages) != 5 {
		t.Errorf("messages = %d, want 5", len(loaded.Messages))
	}
	if loaded.PromptTokens != 14 || loaded.CachedTokens != 1 || loaded.OutputTokens != 7 {
		t.Errorf("usage = %d/%d/%d, want 14/1/7", loaded.PromptTokens, loaded.CachedTokens, loaded.OutputTokens)
	}
}
