package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func compactionHistory() []Message {
	return []Message{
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
		contextLimit: 10000,
		history:      []Message{{Role: "system", Content: "sys"}},
	}
	agent.lastContextTokens = 100
	if got := agent.contextTokens(); got != 100 {
		t.Errorf("contextTokens without baseline = %d, want reported 100", got)
	}
	agent.contextBaselineEstimate = agent.estimateHistoryTokens()
	if got := agent.contextTokens(); got != 100 {
		t.Errorf("contextTokens with reported baseline = %d, want 100", got)
	}
	agent.history = append(agent.history, Message{Role: "tool", Content: strings.Repeat("x", 300)})
	if got := agent.contextTokens(); got <= 100 {
		t.Errorf("contextTokens with trailing message = %d, want reported 100 plus estimate", got)
	}
}

func TestCompactionKeepsToolCallGroupsIntact(t *testing.T) {
	makeCall := func(id, name string) ToolCall {
		tc := makeToolCall(id, name, `{"path":"x"}`)
		return tc
	}
	history := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "first request " + strings.Repeat("a", 400)},
		{Role: "assistant", ToolCalls: []ToolCall{makeCall("c1", "read"), makeCall("c2", "grep")}},
		{Role: "tool", ToolCallID: "c1", Content: strings.Repeat("x", 1600)},
		{Role: "tool", ToolCallID: "c2", Content: strings.Repeat("y", 1600)},
		{Role: "assistant", Content: "first answer"},
		{Role: "user", Content: "second request " + strings.Repeat("b", 400)},
		{Role: "assistant", ToolCalls: []ToolCall{makeCall("c3", "bash")}},
		{Role: "tool", ToolCallID: "c3", Content: strings.Repeat("z", 1600)},
		{Role: "assistant", Content: "second answer"},
		{Role: "user", Content: "recent request"},
		{Role: "assistant", ToolCalls: []ToolCall{makeCall("c4", "read")}},
		{Role: "tool", ToolCallID: "c4", Content: "recent result"},
		{Role: "assistant", Content: "recent answer"},
	}
	agent := &Agent{history: history, contextLimit: 1000}
	res := agent.compactHistory(context.Background())
	if !res.Compacted || res.Source != "fallback" {
		t.Fatalf("compaction result = %+v, want fallback compaction", res)
	}
	// Every remaining tool result must belong to an assistant tool call that
	// immediately precedes it in the compacted history.
	for i, msg := range agent.history {
		if msg.Role != "tool" {
			continue
		}
		owner := -1
		for j := i - 1; j >= 0; j-- {
			if agent.history[j].Role == "assistant" {
				owner = j
				break
			}
			if agent.history[j].Role != "tool" {
				break
			}
		}
		if owner < 0 {
			t.Fatalf("tool result %q at %d has no preceding assistant: %+v", msg.ToolCallID, i, agent.history)
		}
		found := false
		for _, tc := range agent.history[owner].ToolCalls {
			if tc.ID == msg.ToolCallID {
				found = true
			}
		}
		if !found {
			t.Errorf("tool result %q orphaned from its assistant tool call at %d", msg.ToolCallID, i)
		}
	}
	// The most recent user turn stays byte-for-byte intact.
	recent := []Message{
		{Role: "user", Content: "recent request"},
		{Role: "assistant", ToolCalls: []ToolCall{makeCall("c4", "read")}},
		{Role: "tool", ToolCallID: "c4", Content: "recent result"},
		{Role: "assistant", Content: "recent answer"},
	}
	tail := agent.history[len(agent.history)-len(recent):]
	for i := range recent {
		if tail[i].Role != recent[i].Role || tail[i].Content != recent[i].Content || len(tail[i].ToolCalls) != len(recent[i].ToolCalls) || tail[i].ToolCallID != recent[i].ToolCallID {
			t.Errorf("recent message %d changed: got %+v want %+v", i, tail[i], recent[i])
		}
	}
	foundSummary := false
	for _, msg := range agent.history {
		if msg.Role == "user" && strings.Contains(msg.Content, "[Summary of earlier conversation:") {
			foundSummary = true
		}
	}
	if !foundSummary {
		t.Errorf("compacted history missing summary: %+v", agent.history)
	}
}

func TestCompactionThresholdBehavior(t *testing.T) {
	ctx := context.Background()
	agent := &Agent{history: compactionHistory(), contextLimit: 1000, compactionThreshold: 50}
	agent.lastContextTokens = 400
	agent.contextBaselineEstimate = agent.estimateHistoryTokens()
	res := agent.compactHistory(ctx)
	if res.Compacted || res.Reason != "context below threshold" {
		t.Errorf("below threshold result = %+v", res)
	}
	if res.ThresholdPercent != 50 || res.ThresholdTokens != 500 {
		t.Errorf("threshold = %d%% / %d tokens, want 50 / 500", res.ThresholdPercent, res.ThresholdTokens)
	}
	beforeLen := len(agent.history)
	agent.lastContextTokens = 600
	res = agent.compactHistory(ctx)
	if !res.Compacted || len(agent.history) == beforeLen || res.AfterTokens >= res.BeforeTokens {
		t.Errorf("above threshold result = %+v (len %d -> %d)", res, beforeLen, len(agent.history))
	}

	// Raising the configured threshold keeps the same reported usage below
	// the trigger point.
	other := &Agent{history: compactionHistory(), contextLimit: 1000, compactionThreshold: 80}
	other.lastContextTokens = 600
	other.contextBaselineEstimate = other.estimateHistoryTokens()
	if res := other.compactHistory(ctx); res.Compacted {
		t.Errorf("80%% threshold should not compact at 600/1000: %+v", res)
	}
}

func TestCompactionPrefersModelSummary(t *testing.T) {
	fp := newFakeProvider(t, sseHandler(
		contentChunk("MODEL SUMMARY: keep tests passing"),
		finishChunk("stop", 10, 0, 5, 15),
		"[DONE]",
	))
	agent := &Agent{
		provider:     "openai",
		baseURL:      fp.server.URL,
		key:          "test-key",
		model:        "test-model",
		history:      compactionHistory(),
		contextLimit: 1000,
	}
	agent.lastContextTokens = 900
	agent.contextBaselineEstimate = agent.estimateHistoryTokens()
	res := agent.compactHistory(context.Background())
	if !res.Compacted || res.Source != "model" {
		t.Fatalf("compaction result = %+v, want model summary", res)
	}
	joined := ""
	for _, msg := range agent.history {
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
	if len(requests[0].Messages) != 2 || messageRole(requests[0].Messages[0]) != "system" || messageRole(requests[0].Messages[1]) != "user" {
		t.Errorf("summary request messages = %#v", requests[0].Messages)
	}
}

func TestCompactionSummaryFallbackOnProviderFailure(t *testing.T) {
	fp := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "summary unavailable", http.StatusInternalServerError)
	})
	agent := &Agent{
		provider:     "openai",
		baseURL:      fp.server.URL,
		key:          "sk-secret",
		model:        "test-model",
		history:      compactionHistory(),
		contextLimit: 1000,
	}
	agent.lastContextTokens = 900
	agent.contextBaselineEstimate = agent.estimateHistoryTokens()
	res := agent.compactHistory(context.Background())
	if !res.Compacted || res.Source != "fallback" {
		t.Fatalf("compaction result = %+v, want fallback summary", res)
	}
	found := false
	for _, msg := range agent.history {
		if msg.Role == "user" && strings.Contains(msg.Content, "[Summary of earlier conversation:") && strings.Contains(msg.Content, "U: old goal") {
			found = true
		}
	}
	if !found {
		t.Errorf("history missing deterministic fallback summary: %+v", agent.history)
	}
	if got := len(fp.Requests()); got != 1 {
		t.Errorf("summary attempts = %d, want 1", got)
	}
}

func TestCompactCommandReportsResult(t *testing.T) {
	m := newUITestModel(120, 35)
	m.agent.contextLimit = 100000
	m.agent.history = compactionHistory()
	m.agent.lastContextTokens = 10
	m.agent.contextBaselineEstimate = m.agent.estimateHistoryTokens()
	m.handleCommand("/compact")
	last := m.blocks[len(m.blocks)-1]
	if last.kind != "meta" || !strings.Contains(last.text, "Nothing to compact") || !strings.Contains(last.text, "below threshold") {
		t.Errorf("no-op /compact message = %+v", last)
	}

	m.agent.contextLimit = 1000
	m.agent.lastContextTokens = 900
	m.agent.contextBaselineEstimate = m.agent.estimateHistoryTokens()
	m.handleCommand("/compact")
	last = m.blocks[len(m.blocks)-1]
	if last.kind != "meta" || !strings.Contains(last.text, "History compacted:") || !strings.Contains(last.text, "->") {
		t.Errorf("compacted /compact message = %+v", last)
	}
}

func TestCompactionMsgNotifiesTUI(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(compactionMsg{result: CompactionResult{
		Compacted: true, BeforeTokens: 900, AfterTokens: 400,
		SummarizedMessages: 4, KeptMessages: 2, Source: "model",
	}})
	last := m.blocks[len(m.blocks)-1]
	if last.kind != "meta" || !strings.Contains(last.text, "Auto-compacted") || !strings.Contains(last.text, "900 -> 400") {
		t.Errorf("auto-compaction TUI notice = %+v", last)
	}
}

func TestCompactionConfigAndFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	t.Setenv("OPENAI_API_KEY", "sk-compact")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.CompactionThreshold != defaultCompactionThreshold || rc.MaxTurns != defaultMaxTurns {
		t.Errorf("defaults = threshold %d max_turns %d", rc.CompactionThreshold, rc.MaxTurns)
	}

	t.Setenv("JOKOD_COMPACTION_THRESHOLD", "60")
	t.Setenv("JOKOD_MAX_TURNS", "9")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env: %v", err)
	}
	if rc.CompactionThreshold != 60 || rc.MaxTurns != 9 {
		t.Errorf("env settings = threshold %d max_turns %d, want 60/9", rc.CompactionThreshold, rc.MaxTurns)
	}

	store.cfgMu.Lock()
	store.cfg.CompactionThreshold = 55
	store.cfg.MaxTurns = 7
	store.cfgMu.Unlock()
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config: %v", err)
	}
	if rc.CompactionThreshold != 55 || rc.MaxTurns != 7 {
		t.Errorf("config settings = threshold %d max_turns %d, want 55/7", rc.CompactionThreshold, rc.MaxTurns)
	}
	rc, err = store.ResolveConfigWithOverrides(RuntimeOverrides{CompactionThreshold: 40})
	if err != nil || rc.CompactionThreshold != 40 {
		t.Errorf("threshold override = %+v, %v", rc, err)
	}

	dir := t.TempDir()
	t.Chdir(dir)
	agent, root, _, err := prepareRuntime(store, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime: %v", err)
	}
	defer root.Close()
	if agent.compactionThreshold != 55 || agent.effectiveMaxTurns() != 7 {
		t.Errorf("agent compaction=%d maxTurns=%d, want 55/7", agent.compactionThreshold, agent.effectiveMaxTurns())
	}

	opts, err := parseArgs([]string{"run", "--compact-threshold", "50", "--max-turns", "3", "hi"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.overrides.CompactionThreshold != 50 || opts.maxTurns != 3 {
		t.Errorf("parsed flags = %+v", opts)
	}
	if _, err := parseArgs([]string{"run", "--compact-threshold", "101", "hi"}); err == nil {
		t.Error("compact-threshold > 100 should fail")
	}
	if _, err := parseArgs([]string{"run", "--compact-threshold", "-1", "hi"}); err == nil {
		t.Error("negative compact-threshold should fail")
	}
	var usage strings.Builder
	printUsage(&usage)
	for _, want := range []string{"--compact-threshold", "--max-turns <n>"} {
		if !strings.Contains(usage.String(), want) {
			t.Errorf("usage missing %q", want)
		}
	}

	store.cfgMu.Lock()
	store.cfg.CompactionThreshold = 101
	store.cfgMu.Unlock()
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "compaction_threshold") {
		t.Errorf("invalid threshold err = %v", err)
	}
	store.cfgMu.Lock()
	store.cfg.CompactionThreshold = 70
	store.cfg.MaxTurns = -1
	store.cfgMu.Unlock()
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "max_turns") {
		t.Errorf("invalid max_turns err = %v", err)
	}
	store.cfgMu.Lock()
	store.cfg.MaxTurns = 0
	store.cfg.CompactionThreshold = 0
	store.cfgMu.Unlock()
	t.Setenv("JOKOD_COMPACTION_THRESHOLD", "bogus")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "JOKOD_COMPACTION_THRESHOLD") {
		t.Errorf("invalid env threshold err = %v", err)
	}
	t.Setenv("JOKOD_COMPACTION_THRESHOLD", "")
	t.Setenv("JOKOD_MAX_TURNS", "0")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "JOKOD_MAX_TURNS") {
		t.Errorf("invalid env max_turns err = %v", err)
	}
}
