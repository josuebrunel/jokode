package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func compactionHistory() []domain.Message {
	return []domain.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "old goal " + strings.Repeat("u", 2000)},
		{Role: "assistant", Content: "old answer " + strings.Repeat("a", 2000)},
		{Role: "user", Content: "old goal 2 " + strings.Repeat("b", 2000)},
		{Role: "assistant", Content: "old answer 2 " + strings.Repeat("c", 2000)},
		{Role: "user", Content: "recent goal"},
		{Role: "assistant", Content: "recent answer"},
	}
}

func TestEstimateTokensAndReportedContext(t *testing.T) {
	if got := estimateTextTokens(strings.Repeat("a", 120)); got <= 30 {
		t.Errorf("ASCII estimator = %d, want conservative > chars/4 (30)", got)
	}
	if got := estimateTextTokens("你好世界"); got < 8 {
		t.Errorf("non-ASCII estimator = %d, want at least 8", got)
	}
	if estimateTextTokens("") != 0 {
		t.Error("empty text should estimate 0 tokens")
	}

	agent := &Agent{
		ContextLimit: 10000,
		History:      []domain.Message{{Role: "system", Content: "sys"}},
	}
	agent.LastContextTokens = 100
	if got := agent.ContextTokens(); got != 100 {
		t.Errorf("contextTokens without baseline = %d, want reported 100", got)
	}
	agent.ContextBaselineEstimate = agent.EstimateHistoryTokens()
	if got := agent.ContextTokens(); got != 100 {
		t.Errorf("contextTokens with reported baseline = %d, want 100", got)
	}
	agent.History = append(agent.History, domain.Message{Role: "tool", Content: strings.Repeat("x", 300)})
	if got := agent.ContextTokens(); got <= 100 {
		t.Errorf("contextTokens with trailing message = %d, want reported 100 plus estimate", got)
	}
}

func TestCompactionKeepsToolCallGroupsIntact(t *testing.T) {
	makeCall := func(id, name string) domain.ToolCall {
		tc := makeToolCall(id, name, `{"path":"x"}`)
		return tc
	}
	history := []domain.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "first request " + strings.Repeat("a", 400)},
		{Role: "assistant", ToolCalls: []domain.ToolCall{makeCall("c1", "read"), makeCall("c2", "grep")}},
		{Role: "tool", ToolCallID: "c1", Content: strings.Repeat("x", 1600)},
		{Role: "tool", ToolCallID: "c2", Content: strings.Repeat("y", 1600)},
		{Role: "assistant", Content: "first answer"},
		{Role: "user", Content: "second request " + strings.Repeat("b", 400)},
		{Role: "assistant", ToolCalls: []domain.ToolCall{makeCall("c3", "bash")}},
		{Role: "tool", ToolCallID: "c3", Content: strings.Repeat("z", 1600)},
		{Role: "assistant", Content: "second answer"},
		{Role: "user", Content: "recent request"},
		{Role: "assistant", ToolCalls: []domain.ToolCall{makeCall("c4", "read")}},
		{Role: "tool", ToolCallID: "c4", Content: "recent result"},
		{Role: "assistant", Content: "recent answer"},
	}
	agent := &Agent{History: history, ContextLimit: 1000}
	res := agent.CompactHistory(context.Background())
	if !res.Compacted || res.Source != "fallback" {
		t.Fatalf("compaction result = %+v, want fallback compaction", res)
	}
	// Every remaining tool result must belong to an assistant tool call that
	// immediately precedes it in the compacted history.
	for i, msg := range agent.History {
		if msg.Role != "tool" {
			continue
		}
		owner := -1
		for j := i - 1; j >= 0; j-- {
			if agent.History[j].Role == "assistant" {
				owner = j
				break
			}
			if agent.History[j].Role != "tool" {
				break
			}
		}
		if owner < 0 {
			t.Fatalf("tool result %q at %d has no preceding assistant: %+v", msg.ToolCallID, i, agent.History)
		}
		found := false
		for _, tc := range agent.History[owner].ToolCalls {
			if tc.ID == msg.ToolCallID {
				found = true
			}
		}
		if !found {
			t.Errorf("tool result %q orphaned from its assistant tool call at %d", msg.ToolCallID, i)
		}
	}
	// The most recent user turn stays byte-for-byte intact.
	recent := []domain.Message{
		{Role: "user", Content: "recent request"},
		{Role: "assistant", ToolCalls: []domain.ToolCall{makeCall("c4", "read")}},
		{Role: "tool", ToolCallID: "c4", Content: "recent result"},
		{Role: "assistant", Content: "recent answer"},
	}
	tail := agent.History[len(agent.History)-len(recent):]
	for i := range recent {
		if tail[i].Role != recent[i].Role || tail[i].Content != recent[i].Content || len(tail[i].ToolCalls) != len(recent[i].ToolCalls) || tail[i].ToolCallID != recent[i].ToolCallID {
			t.Errorf("recent message %d changed: got %+v want %+v", i, tail[i], recent[i])
		}
	}
	foundSummary := false
	for _, msg := range agent.History {
		if msg.Role == "user" && strings.Contains(msg.Content, "[Summary of earlier conversation:") {
			foundSummary = true
		}
	}
	if !foundSummary {
		t.Errorf("compacted history missing summary: %+v", agent.History)
	}
}

func TestCompactionThresholdBehavior(t *testing.T) {
	ctx := context.Background()
	agent := &Agent{History: compactionHistory(), ContextLimit: 1000, CompactionThreshold: 50}
	agent.LastContextTokens = 400
	agent.ContextBaselineEstimate = agent.EstimateHistoryTokens()
	res := agent.CompactHistory(ctx)
	if res.Compacted || res.Reason != "context below threshold" {
		t.Errorf("below threshold result = %+v", res)
	}
	if res.ThresholdPercent != 50 || res.ThresholdTokens != 500 {
		t.Errorf("threshold = %d%% / %d tokens, want 50 / 500", res.ThresholdPercent, res.ThresholdTokens)
	}
	beforeLen := len(agent.History)
	agent.LastContextTokens = 600
	res = agent.CompactHistory(ctx)
	if !res.Compacted || len(agent.History) == beforeLen || res.AfterTokens >= res.BeforeTokens {
		t.Errorf("above threshold result = %+v (len %d -> %d)", res, beforeLen, len(agent.History))
	}

	// Raising the configured threshold keeps the same reported usage below
	// the trigger point.
	other := &Agent{History: compactionHistory(), ContextLimit: 1000, CompactionThreshold: 80}
	other.LastContextTokens = 600
	other.ContextBaselineEstimate = other.EstimateHistoryTokens()
	if res := other.CompactHistory(ctx); res.Compacted {
		t.Errorf("80%% threshold should not compact at 600/1000: %+v", res)
	}
}

func TestCompactionPrefersModelSummary(t *testing.T) {
	fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
		testutil.ContentChunk("MODEL SUMMARY: keep tests passing"),
		testutil.FinishChunk("stop", 10, 0, 5, 15),
		"[DONE]",
	))
	agent := &Agent{
		Provider:     "openai",
		BaseURL:      fp.Server.URL,
		Key:          "test-key",
		Model:        "test-model",
		History:      compactionHistory(),
		ContextLimit: 1000,
	}
	agent.LastContextTokens = 900
	agent.ContextBaselineEstimate = agent.EstimateHistoryTokens()
	res := agent.CompactHistory(context.Background())
	if !res.Compacted || res.Source != "model" {
		t.Fatalf("compaction result = %+v, want model summary", res)
	}
	joined := ""
	for _, msg := range agent.History {
		joined += msg.Content + "\n"
	}
	if !strings.Contains(joined, "MODEL SUMMARY: keep tests passing") {
		t.Errorf("history missing model summary:\n%s", joined)
	}
	requests := fp.Requests()
	if len(requests) != 1 {
		t.Fatalf("summary requests = %d, want 1", len(requests))
	}
	if requests[0].Authorization != "Bearer test-key" {
		t.Errorf("summary authorization = %q", requests[0].Authorization)
	}
	if len(requests[0].Messages) != 2 || testutil.MessageRole(requests[0].Messages[0]) != "system" || testutil.MessageRole(requests[0].Messages[1]) != "user" {
		t.Errorf("summary request messages = %#v", requests[0].Messages)
	}
}

func TestCompactionSummaryFallbackOnProviderFailure(t *testing.T) {
	fp := testutil.NewFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "summary unavailable", http.StatusInternalServerError)
	})
	agent := &Agent{
		Provider:     "openai",
		BaseURL:      fp.Server.URL,
		Key:          "sk-secret",
		Model:        "test-model",
		History:      compactionHistory(),
		ContextLimit: 1000,
	}
	agent.LastContextTokens = 900
	agent.ContextBaselineEstimate = agent.EstimateHistoryTokens()
	res := agent.CompactHistory(context.Background())
	if !res.Compacted || res.Source != "fallback" {
		t.Fatalf("compaction result = %+v, want fallback summary", res)
	}
	found := false
	for _, msg := range agent.History {
		if msg.Role == "user" && strings.Contains(msg.Content, "[Summary of earlier conversation:") && strings.Contains(msg.Content, "U: old goal") {
			found = true
		}
	}
	if !found {
		t.Errorf("history missing deterministic fallback summary: %+v", agent.History)
	}
	if got := len(fp.Requests()); got != 1 {
		t.Errorf("summary attempts = %d, want 1", got)
	}
}
