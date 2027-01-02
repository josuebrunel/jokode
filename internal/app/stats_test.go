package app

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestAgentRunTracksUsageOnce(t *testing.T) {
	server := testutil.NewSSEServer(t, strings.Join([]string{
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
		BaseURL: server.URL,
		Key:     "test",
		Model:   "test-model",
		Send:    func(msg tea.Msg) { messages <- msg },
	}
	agent.Run(context.Background(), "hello", false)

	usageCount := 0
	var gotUsage UsageMsg
	var gotErr error
	finished := false
	for !finished {
		select {
		case msg := <-messages:
			switch v := msg.(type) {
			case UsageMsg:
				usageCount++
				gotUsage = v
			case DoneMsg:
				gotErr = v.Err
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
		t.Errorf("UsageMsg sent %d times, want 1", usageCount)
	}
	if gotUsage.Prompt != 10 || gotUsage.Cached != 2 || gotUsage.Output != 5 || gotUsage.Total != 15 {
		t.Errorf("UsageMsg = %+v", gotUsage)
	}
	if agent.SessionPromptTokens != 10 || agent.SessionCachedTokens != 2 || agent.SessionOutputTokens != 5 {
		t.Errorf("agent totals = prompt %d cached %d output %d",
			agent.SessionPromptTokens, agent.SessionCachedTokens, agent.SessionOutputTokens)
	}

	var assistant *domain.Message
	for i := range agent.History {
		if agent.History[i].Role == "assistant" {
			assistant = &agent.History[i]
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
	server := testutil.NewSSEServer(t, strings.Join([]string{
		`data: {"choices":[{"finish_reason":"stop","delta":{}}],"usage":{"total_tokens":12,"prompt_tokens":7,"prompt_cache_hit_tokens":4}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()

	messages := make(chan tea.Msg, 5)
	agent := &Agent{
		BaseURL: server.URL,
		Model:   "test-model",
		Send:    func(msg tea.Msg) { messages <- msg },
	}
	msg, err := agent.stream(context.Background())
	if err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if msg.PromptTokens != 7 || msg.CachedTokens != 4 || msg.OutputTokens != 5 {
		t.Errorf("message tokens = %d/%d/%d, want 7/4/5",
			msg.PromptTokens, msg.CachedTokens, msg.OutputTokens)
	}
	if agent.SessionPromptTokens != 7 || agent.SessionCachedTokens != 4 || agent.SessionOutputTokens != 5 {
		t.Errorf("agent totals = %d/%d/%d",
			agent.SessionPromptTokens, agent.SessionCachedTokens, agent.SessionOutputTokens)
	}
}
