package app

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
		BaseURL: server.URL,
		Key:     "test",
		Model:   "test-model",
		Send: func(msg tea.Msg) {
			switch v := msg.(type) {
			case DeltaMsg:
				sendMu.Lock()
				first := visible.Len() == 0
				visible.WriteString(string(v))
				sendMu.Unlock()
				if first {
					agent.Steer("[Build mode]\nsecond prompt")
				}
			case SteerAppliedMsg:
				sendMu.Lock()
				steerApplied += v.Count
				sendMu.Unlock()
			case DoneMsg:
				done <- v.Err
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
