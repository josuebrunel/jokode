package app

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestAgentEnforcesTokenBudget(t *testing.T) {
	t.Run("after response", func(t *testing.T) {
		fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
			testutil.ContentChunk("answer"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		))
		var done DoneMsg
		finished := false
		agent := &Agent{
			Provider:    "openai",
			BaseURL:     fp.Server.URL,
			Key:         "test",
			Model:       "test-model",
			TokenBudget: 10,
			History:     []domain.Message{{Role: "system", Content: "sys"}},
			Send: func(msg tea.Msg) {
				if d, ok := msg.(DoneMsg); ok {
					done, finished = d, true
				}
			},
		}
		agent.Run(context.Background(), "hello", false)
		if !finished || done.Err == nil {
			t.Fatalf("DoneMsg = %+v (finished=%v), want budget error", done, finished)
		}
		if !strings.Contains(done.Err.Error(), "budget exceeded") || !strings.Contains(done.Err.Error(), "token budget") {
			t.Errorf("err = %v, want clear token budget error", done.Err)
		}
		if len(fp.Requests()) != 1 {
			t.Errorf("requests = %d, want 1", len(fp.Requests()))
		}
	})

	t.Run("before tool calls", func(t *testing.T) {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatalf("OpenRoot: %v", err)
		}
		defer root.Close()
		fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"touch budget-created.txt"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		))
		var done DoneMsg
		agent := &Agent{
			Provider:    "openai",
			BaseURL:     fp.Server.URL,
			Key:         "test",
			Model:       "test-model",
			Root:        root,
			TokenBudget: 5,
			History:     []domain.Message{{Role: "system", Content: "sys"}},
			Send: func(msg tea.Msg) {
				if d, ok := msg.(DoneMsg); ok {
					done = d
				}
			},
		}
		agent.Run(context.Background(), "run tool", false)
		if done.Err == nil || !strings.Contains(done.Err.Error(), "token budget") {
			t.Fatalf("done.Err = %v, want token budget error", done.Err)
		}
		if _, err := os.Stat(filepath.Join(dir, "budget-created.txt")); !os.IsNotExist(err) {
			t.Errorf("tool ran after budget stop: stat err = %v", err)
		}
		foundSkipped := false
		for _, msg := range agent.History {
			if msg.Role == "tool" && strings.Contains(msg.Content, "not executed: budget exceeded") {
				foundSkipped = true
			}
		}
		if !foundSkipped {
			t.Errorf("history missing skipped tool result: %+v", agent.History)
		}
	})
}

func TestAgentEnforcesCostBudget(t *testing.T) {
	server := testutil.NewSSEServer(t, strings.Join([]string{
		`data: {"choices":[{"finish_reason":"stop","delta":{"content":"hi"}}],"usage":{"total_tokens":5,"prompt_tokens":0,"completion_tokens":5}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()
	var done DoneMsg
	agent := &Agent{
		Provider:   "openai",
		BaseURL:    server.URL,
		Key:        "test",
		Model:      "test-model",
		CostBudget: 1.0,
		Pricing:    domain.ModelPricing{Output: 1_000_000}, // $1 per token
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		Send: func(msg tea.Msg) {
			if d, ok := msg.(DoneMsg); ok {
				done = d
			}
		},
	}
	agent.Run(context.Background(), "hello", false)
	if done.Err == nil || !strings.Contains(done.Err.Error(), "cost budget") {
		t.Fatalf("done.Err = %v, want cost budget error", done.Err)
	}
	if !strings.Contains(done.Err.Error(), "$5.00") {
		t.Errorf("err missing estimated cost: %v", done.Err)
	}
}

func TestStreamCostUsageAndOutputLimit(t *testing.T) {
	fp := testutil.NewFakeProvider(t, testutil.SSEHandler(
		testutil.ContentChunk("ok"),
		`{"choices":[{"finish_reason":"stop","delta":{}}],"usage":{"total_tokens":120,"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10,"cache_write_tokens":30}}}`,
		"[DONE]",
	))
	var gotUsage *UsageMsg
	agent := &Agent{
		Provider:    "openai",
		BaseURL:     fp.Server.URL,
		Key:         "test",
		Model:       "test-model",
		OutputLimit: 4096,
		Pricing:     domain.ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10},
		History:     []domain.Message{{Role: "system", Content: "sys"}},
		Send: func(msg tea.Msg) {
			if u, ok := msg.(UsageMsg); ok {
				cp := u
				gotUsage = &cp
			}
		},
	}
	if _, err := agent.stream(context.Background()); err != nil {
		t.Fatalf("stream: %v", err)
	}
	requests := fp.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	if got := requests[0].Body["max_tokens"]; got != float64(4096) {
		t.Errorf("request max_tokens = %v, want 4096", got)
	}
	if gotUsage == nil {
		t.Fatal("missing UsageMsg")
	}
	if gotUsage.CacheWrite != 30 || gotUsage.Prompt != 100 || gotUsage.Output != 20 {
		t.Errorf("usage = %+v", *gotUsage)
	}
	wantCost := 0.001584 // 60*8 + 10*0.4 + 30*10 + 20*40, all / 1M
	if !approxEqual(gotUsage.Cost, wantCost) {
		t.Errorf("usage cost = %v, want %v", gotUsage.Cost, wantCost)
	}
	if agent.SessionCacheWriteTokens != 30 || agent.LastContextTokens != 120 {
		t.Errorf("agent state = cache_write %d context %d", agent.SessionCacheWriteTokens, agent.LastContextTokens)
	}
	if !approxEqual(agent.SessionCostEstimate().Total, wantCost) {
		t.Errorf("session cost = %v, want %v", agent.SessionCostEstimate().Total, wantCost)
	}
}

func TestApplyCatalogSpecRespectsLocks(t *testing.T) {
	agent := &Agent{ContextLimit: 1234, ContextLocked: true, OutputLimit: 111, Pricing: domain.ModelPricing{}}
	agent.ApplyCatalogSpec(&domain.ModelSpec{
		ContextLimit: 5000,
		OutputLimit:  222,
		Pricing:      domain.ModelPricing{Input: 8, Output: 40},
	})
	if agent.ContextLimit != 1234 {
		t.Errorf("locked context changed to %d", agent.ContextLimit)
	}
	if agent.OutputLimit != 222 {
		t.Errorf("unlocked output = %d, want 222", agent.OutputLimit)
	}
	if agent.Pricing.Input != 8 || agent.Pricing.Output != 40 {
		t.Errorf("pricing = %+v", agent.Pricing)
	}
	// Switching to a model without catalog metadata resets unlocked fields.
	agent.ApplyCatalogSpec(nil)
	if agent.ContextLimit != 1234 || agent.OutputLimit != 0 || agent.Pricing != (domain.ModelPricing{}) {
		t.Errorf("after nil spec: context=%d output=%d pricing=%+v", agent.ContextLimit, agent.OutputLimit, agent.Pricing)
	}
	unlocked := &Agent{ContextLimit: 5000, OutputLimit: 200}
	unlocked.ApplyCatalogSpec(nil)
	if unlocked.ContextLimit != domain.DefaultContextLimit || unlocked.OutputLimit != 0 {
		t.Errorf("unlocked defaults = %d/%d", unlocked.ContextLimit, unlocked.OutputLimit)
	}
}
