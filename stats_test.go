package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func sseServer(t *testing.T, events string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, events)
	}))
}

func TestAgentRunTracksUsageOnce(t *testing.T) {
	server := sseServer(t, strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"hi"}}]}`,
		"",
		`data: {"choices":[{"finish_reason":"stop","delta":{}}],"usage":{"total_tokens":15,"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":2}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()

	messages := make(chan tea.Msg, 20)
	agent := &Agent{
		baseURL: server.URL,
		key:     "test",
		model:   "test-model",
		send:    func(msg tea.Msg) { messages <- msg },
	}
	agent.Run(context.Background(), "hello", false)

	usageCount := 0
	var gotUsage usageMsg
	var gotErr error
	finished := false
	for !finished {
		select {
		case msg := <-messages:
			switch v := msg.(type) {
			case usageMsg:
				usageCount++
				gotUsage = v
			case doneMsg:
				gotErr = v.err
				finished = true
			}
		default:
			finished = true
		}
	}
	if gotErr != nil {
		t.Fatalf("Run error: %v", gotErr)
	}
	if usageCount != 1 {
		t.Errorf("usageMsg sent %d times, want 1", usageCount)
	}
	if gotUsage.prompt != 10 || gotUsage.cached != 2 || gotUsage.output != 5 || gotUsage.total != 15 {
		t.Errorf("usageMsg = %+v", gotUsage)
	}
	if agent.sessionPromptTokens != 10 || agent.sessionCachedTokens != 2 || agent.sessionOutputTokens != 5 {
		t.Errorf("agent totals = prompt %d cached %d output %d",
			agent.sessionPromptTokens, agent.sessionCachedTokens, agent.sessionOutputTokens)
	}

	var assistant *Message
	for i := range agent.history {
		if agent.history[i].Role == "assistant" {
			assistant = &agent.history[i]
			break
		}
	}
	if assistant == nil {
		t.Fatal("missing assistant message")
	}
	if assistant.PromptTokens != 10 || assistant.CachedTokens != 2 || assistant.OutputTokens != 5 {
		t.Errorf("assistant message tokens = %d/%d/%d",
			assistant.PromptTokens, assistant.CachedTokens, assistant.OutputTokens)
	}
}

func TestStreamUsageFallsBackToTotalAndCacheHit(t *testing.T) {
	server := sseServer(t, strings.Join([]string{
		`data: {"choices":[{"finish_reason":"stop","delta":{}}],"usage":{"total_tokens":12,"prompt_tokens":7,"prompt_cache_hit_tokens":4}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()

	messages := make(chan tea.Msg, 5)
	agent := &Agent{
		baseURL: server.URL,
		model:   "test-model",
		send:    func(msg tea.Msg) { messages <- msg },
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if msg.PromptTokens != 7 || msg.CachedTokens != 4 || msg.OutputTokens != 5 {
		t.Errorf("message tokens = %d/%d/%d, want 7/4/5",
			msg.PromptTokens, msg.CachedTokens, msg.OutputTokens)
	}
	if agent.sessionPromptTokens != 7 || agent.sessionCachedTokens != 4 || agent.sessionOutputTokens != 5 {
		t.Errorf("agent totals = %d/%d/%d",
			agent.sessionPromptTokens, agent.sessionCachedTokens, agent.sessionOutputTokens)
	}
}

func TestResumeRestoresTokenStats(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	session := &Session{
		ID:           "sess-stats",
		Title:        "stats",
		Model:        "gpt-4o",
		Messages:     []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		PromptTokens: 100,
		CachedTokens: 20,
		OutputTokens: 30,
	}
	if err := store.SaveSession(session); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	agent := &Agent{store: store, history: []Message{{Role: "system", Content: "sys"}}}
	m := newModel(agent)
	m.width, m.height = 120, 35
	m.resumeSession("sess-stats")

	if agent.sessionPromptTokens != 100 || agent.sessionCachedTokens != 20 || agent.sessionOutputTokens != 30 {
		t.Errorf("agent restored totals = %d/%d/%d",
			agent.sessionPromptTokens, agent.sessionCachedTokens, agent.sessionOutputTokens)
	}
	if m.sessionUsage.prompt != 100 || m.sessionUsage.cached != 20 || m.sessionUsage.output != 30 || m.sessionUsage.total != 130 {
		t.Errorf("UI restored usage = %+v", m.sessionUsage)
	}
}
