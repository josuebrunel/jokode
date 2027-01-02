package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/reasoning"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestStreamSplitsInlineThoughts(t *testing.T) {
	server := testutil.NewSSEServer(t, strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"<thought>secret"}}]}`,
		"",
		`data: {"choices":[{"delta":{"content":" plan</thought>Hello"}}]}`,
		"",
		`data: {"choices":[{"delta":{"content":"!"},"finish_reason":"stop"}],"usage":{"total_tokens":10,"prompt_tokens":4,"completion_tokens":6}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()

	messages := make(chan tea.Msg, 20)
	agent := &Agent{
		BaseURL: server.URL,
		Key:     "test",
		Model:   "test-model",
		Send:    func(msg tea.Msg) { messages <- msg },
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	close(messages)

	var visible, thought strings.Builder
	thoughtStarts := 0
	for m := range messages {
		switch v := m.(type) {
		case DeltaMsg:
			visible.WriteString(string(v))
		case ThoughtMsg:
			thoughtStarts++
		case ThoughtDeltaMsg:
			thought.WriteString(string(v))
		}
	}
	if visible.String() != "Hello!" {
		t.Errorf("visible stream = %q, want Hello!", visible.String())
	}
	if thought.String() != "secret plan" {
		t.Errorf("thought stream = %q, want secret plan", thought.String())
	}
	if thoughtStarts != 1 {
		t.Errorf("ThoughtMsg count = %d, want 1", thoughtStarts)
	}
	if msg.Reasoning != "" {
		t.Errorf("inline thought should not be duplicated into reasoning_content: %q", msg.Reasoning)
	}
}

func TestStripThoughts(t *testing.T) {
	cases := map[string]string{
		"":                            "",
		"plain text":                  "plain text",
		"<thought>hidden</thought>ok": "ok",
		"a<thought>1</thought>b<thought>2</thought>c": "abc",
		"before<thought>unclosed":                     "before",
		"<thought>only</thought>":                     "",
	}
	for in, want := range cases {
		if got := reasoning.StripThoughts(in); got != want {
			t.Errorf("StripThoughts(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStreamOmitsPriorReasoningFromRequests(t *testing.T) {
	requests := make(chan []map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		requests <- payload.Messages
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"stop\",\"delta\":{\"content\":\"next answer\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	messages := make(chan tea.Msg, 20)
	agent := &Agent{
		BaseURL: server.URL,
		Key:     "test",
		Model:   "test-model",
		Send:    func(msg tea.Msg) { messages <- msg },
		History: []domain.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "visible <thought>inline secret</thought>answer", Reasoning: "provider secret reasoning"},
			{Role: "user", Content: "next"},
		},
	}
	if _, err := agent.stream(context.Background()); err != nil {
		t.Fatalf("stream: %v", err)
	}

	sent := <-requests
	if len(sent) != 4 {
		t.Fatalf("sent %d messages, want 4", len(sent))
	}
	assistant := sent[2]
	if got, ok := assistant["reasoning_content"]; ok && got != "" {
		t.Errorf("request resent reasoning_content: %v", got)
	}
	if got := assistant["content"]; got != "visible answer" {
		t.Errorf("request assistant content = %q, want stripped visible answer", got)
	}

	// Local history keeps the reasoning and raw content for display/persistence.
	if agent.History[2].Reasoning != "provider secret reasoning" {
		t.Errorf("local reasoning was modified: %q", agent.History[2].Reasoning)
	}
	if !strings.Contains(agent.History[2].Content, "inline secret") {
		t.Errorf("local content lost inline thought: %q", agent.History[2].Content)
	}
}
