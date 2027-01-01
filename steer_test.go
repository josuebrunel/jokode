package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestAgentSteersQueuedPromptIntoContext(t *testing.T) {
	var mu sync.Mutex
	requests := 0
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests++
		n := requests
		bodies = append(bodies, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"},\"finish_reason\":\"stop\"}]}\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"second\"},\"finish_reason\":\"stop\"}]}\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var agent *Agent
	var sendMu sync.Mutex
	var visible strings.Builder
	steerApplied := 0
	done := make(chan error, 1)
	agent = &Agent{
		baseURL: server.URL,
		key:     "test",
		model:   "test-model",
		send: func(msg tea.Msg) {
			switch v := msg.(type) {
			case deltaMsg:
				sendMu.Lock()
				first := visible.Len() == 0
				visible.WriteString(string(v))
				sendMu.Unlock()
				if first {
					agent.Steer("[Build mode]\nsecond prompt")
				}
			case steerAppliedMsg:
				sendMu.Lock()
				steerApplied += v.count
				sendMu.Unlock()
			case doneMsg:
				done <- v.err
			}
		},
	}
	agent.Run(context.Background(), "first prompt", false)
	if err := <-done; err != nil {
		t.Fatalf("Run error: %v", err)
	}

	mu.Lock()
	gotRequests := requests
	gotBodies := append([]string(nil), bodies...)
	mu.Unlock()
	if gotRequests != 2 {
		t.Fatalf("requests = %d, want 2", gotRequests)
	}
	if len(gotBodies) != 2 {
		t.Fatalf("bodies = %d, want 2", len(gotBodies))
	}
	if !strings.Contains(gotBodies[1], "second prompt") || !strings.Contains(gotBodies[1], "first") {
		t.Errorf("second request missing steered prompt or first answer: %s", gotBodies[1])
	}
	if got := visible.String(); got != "firstsecond" {
		t.Errorf("visible stream = %q", got)
	}
	if steerApplied != 1 {
		t.Errorf("steerApplied count = %d, want 1", steerApplied)
	}
}

func TestQueuedPromptOrderingInTranscript(t *testing.T) {
	m := newUITestModel(120, 35)
	m.cancel = func() {}
	m.blocks = []block{{kind: "assistant", text: "part one"}}
	m.input.SetValue("steer now")

	if cmd := m.submit(); cmd != nil {
		t.Fatalf("steering submit should not start a new run, got cmd")
	}
	if m.input.Value() != "" {
		t.Errorf("input should reset after queuing, got %q", m.input.Value())
	}
	if len(m.blocks) != 2 || m.blocks[1].kind != "user" || !m.blocks[1].queued || m.blocks[1].text != "steer now" {
		t.Fatalf("blocks after queue = %+v", m.blocks)
	}
	if len(m.inputHistory) != 1 || m.inputHistory[0] != "steer now" {
		t.Errorf("input history = %+v", m.inputHistory)
	}
	steered := m.agent.takeSteering()
	if len(steered) != 1 || steered[0].Role != "user" || !strings.Contains(steered[0].Content, "steer now") || !strings.HasPrefix(steered[0].Content, "[Build mode]\n") {
		t.Errorf("steered messages = %+v", steered)
	}

	// Output from the in-flight turn must stay before the queued prompt.
	m.Update(deltaMsg(" plus"))
	if m.blocks[0].text != "part one plus" {
		t.Errorf("assistant in-flight content = %q, want part one plus", m.blocks[0].text)
	}
	if m.blocks[1].kind != "user" || !m.blocks[1].queued {
		t.Errorf("queued prompt should stay after in-flight output: %+v", m.blocks)
	}

	m.Update(steerAppliedMsg{count: 1})
	if m.blocks[1].queued {
		t.Errorf("queued prompt should be applied")
	}
	m.Update(deltaMsg("new answer"))
	if len(m.blocks) != 3 || m.blocks[2].kind != "assistant" || m.blocks[2].text != "new answer" {
		t.Errorf("blocks after steered turn = %+v", m.blocks)
	}
}
