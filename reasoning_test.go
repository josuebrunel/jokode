package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/reasoning"
)

func TestStreamSplitsInlineThoughts(t *testing.T) {
	server := sseServer(t, strings.Join([]string{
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
		baseURL: server.URL,
		key:     "test",
		model:   "test-model",
		send:    func(msg tea.Msg) { messages <- msg },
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
		case deltaMsg:
			visible.WriteString(string(v))
		case thoughtMsg:
			thoughtStarts++
		case thoughtDeltaMsg:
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
		t.Errorf("thoughtMsg count = %d, want 1", thoughtStarts)
	}
	if msg.Reasoning != "" {
		t.Errorf("inline thought should not be duplicated into reasoning_content: %q", msg.Reasoning)
	}
}

func TestTranscriptFoldsThoughtAndHidesModeNote(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(thoughtMsg{})
	m.Update(thoughtDeltaMsg("secret plan"))
	m.Update(deltaMsg("Hey! Ready when you are."))

	content := ansi.Strip(m.view.GetContent())
	if !strings.Contains(content, "+ 1 thought") {
		t.Errorf("transcript missing '+ 1 thought':\n%s", content)
	}
	if strings.Contains(content, "thoughts") {
		t.Errorf("singular thought should not be pluralized:\n%s", content)
	}
	if strings.Contains(content, "secret plan") {
		t.Errorf("raw thought text should be hidden:\n%s", content)
	}
	if !strings.Contains(content, "Hey! Ready when you are.") {
		t.Errorf("assistant answer missing:\n%s", content)
	}
	if len(m.blocks) == 0 || m.blocks[0].duration <= 0 {
		t.Errorf("thought duration was not finalized: %+v", m.blocks)
	}
	m.blocks[0].duration = 343 * time.Millisecond
	m.expanded = true
	m.render()
	expanded := ansi.Strip(m.view.GetContent())
	if !strings.Contains(expanded, "Thought: 343ms") {
		t.Errorf("expanded thought missing header:\n%s", expanded)
	}
	if !strings.Contains(expanded, "secret plan") {
		t.Errorf("expanded thought missing text:\n%s", expanded)
	}

	m.planMode = true
	m.input.SetValue("Hi buddy")
	m.submit()
	var userBlock *block
	for i := range m.blocks {
		if m.blocks[i].kind == "user" {
			userBlock = &m.blocks[i]
		}
	}
	if userBlock == nil {
		t.Fatal("missing user block after submit")
	}
	if userBlock.text != "Hi buddy" {
		t.Errorf("user block = %q, want Hi buddy without mode note", userBlock.text)
	}
}

func TestRunMetaUsesModeDisplayModelAndStats(t *testing.T) {
	if got := formatRunStats(1500*time.Millisecond, 400); got != "1.5s · 266.7 tok/s" {
		t.Fatalf("formatRunStats = %q", got)
	}

	for _, plan := range []bool{false, true} {
		m := newUITestModel(120, 35)
		m.modelName = "DeepSeek V4.1 Flash 1214"
		m.planMode = plan
		m.cancel = func() {}
		m.started = time.Now().Add(-1500 * time.Millisecond)
		m.runOutput = 400
		m.Update(doneMsg{})

		var meta *block
		for i := range m.blocks {
			if m.blocks[i].kind == "runmeta" {
				meta = &m.blocks[i]
			}
		}
		if meta == nil {
			t.Fatal("missing runmeta block")
		}
		wantMode := "Build"
		if plan {
			wantMode = "Plan"
		}
		if meta.mode != wantMode {
			t.Errorf("runmeta mode = %q, want %q", meta.mode, wantMode)
		}
		if !strings.HasPrefix(meta.text, "DeepSeek V4.1 Flash 1214 · ") || !strings.HasSuffix(meta.text, " tok/s") {
			t.Errorf("runmeta text = %q", meta.text)
		}
		rendered := ansi.Strip(m.view.GetContent())
		if !strings.Contains(rendered, wantMode+" · DeepSeek V4.1 Flash 1214 · ") {
			t.Errorf("rendered run meta missing formatted line:\n%s", rendered)
		}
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
		baseURL: server.URL,
		key:     "test",
		model:   "test-model",
		send:    func(msg tea.Msg) { messages <- msg },
		history: []Message{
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
	if agent.history[2].Reasoning != "provider secret reasoning" {
		t.Errorf("local reasoning was modified: %q", agent.history[2].Reasoning)
	}
	if !strings.Contains(agent.history[2].Content, "inline secret") {
		t.Errorf("local content lost inline thought: %q", agent.history[2].Content)
	}
}
