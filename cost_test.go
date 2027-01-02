package main

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestCatalogModelSpecLookup(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	spec, ok := store.ModelSpec("openai", "gpt-6.3-astra")
	if !ok || spec == nil {
		t.Fatalf("ModelSpec(openai, gpt-6.3-astra) = %+v, %v", spec, ok)
	}
	if spec.ContextLimit != 1050000 || spec.OutputLimit != 128000 {
		t.Errorf("limits = %d/%d, want 1050000/128000", spec.ContextLimit, spec.OutputLimit)
	}
	wantPricing := ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10}
	if spec.Pricing != wantPricing {
		t.Errorf("pricing = %+v, want %+v", spec.Pricing, wantPricing)
	}
	if spec.Name != "GPT-6.3 Astra" {
		t.Errorf("name = %q", spec.Name)
	}

	if spec, ok := store.ModelSpec("openai", "does-not-exist"); ok || spec != nil {
		t.Errorf("missing model returned %+v, %v", spec, ok)
	}
}

func TestRuntimeResolvesLimitsPricingAndOverrides(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	t.Setenv("OPENAI_API_KEY", "sk-cost")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.ContextLimit != 1050000 || rc.OutputLimit != 128000 {
		t.Errorf("catalog limits = %d/%d, want 1050000/128000", rc.ContextLimit, rc.OutputLimit)
	}
	if rc.ContextLocked || rc.OutputLocked {
		t.Errorf("catalog limits should not be marked locked: context=%v output=%v", rc.ContextLocked, rc.OutputLocked)
	}
	if rc.Pricing != (ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10}) {
		t.Errorf("pricing = %+v", rc.Pricing)
	}

	// CONTEXT env overrides the catalog, and CLI overrides beat CONTEXT.
	t.Setenv("CONTEXT", "50000")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig CONTEXT: %v", err)
	}
	if rc.ContextLimit != 50000 || !rc.ContextLocked {
		t.Errorf("CONTEXT limit = %d (locked=%v), want 50000/locked", rc.ContextLimit, rc.ContextLocked)
	}
	rc, err = store.ResolveConfigWithOverrides(RuntimeOverrides{ContextLimit: 40000})
	if err != nil {
		t.Fatalf("ResolveConfig context override: %v", err)
	}
	if rc.ContextLimit != 40000 || !rc.ContextLocked {
		t.Errorf("override limit = %d (locked=%v), want 40000/locked", rc.ContextLimit, rc.ContextLocked)
	}
	t.Setenv("CONTEXT", "")

	// Output limit env and CLI override.
	t.Setenv("JOKOD_OUTPUT_LIMIT", "4096")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig output env: %v", err)
	}
	if rc.OutputLimit != 4096 || !rc.OutputLocked {
		t.Errorf("output env limit = %d (locked=%v), want 4096/locked", rc.OutputLimit, rc.OutputLocked)
	}
	rc, err = store.ResolveConfigWithOverrides(RuntimeOverrides{OutputLimit: 2048})
	if err != nil {
		t.Fatalf("ResolveConfig output override: %v", err)
	}
	if rc.OutputLimit != 2048 || !rc.OutputLocked {
		t.Errorf("output override limit = %d (locked=%v), want 2048/locked", rc.OutputLimit, rc.OutputLocked)
	}
	t.Setenv("JOKOD_OUTPUT_LIMIT", "")

	// Config limits override catalog and env, and budgets come from config/env/CLI.
	store.cfgMu.Lock()
	store.cfg.ContextLimit = 64000
	store.cfg.OutputLimit = 8192
	store.cfg.TokenBudget = 5000
	store.cfg.CostBudget = 1.25
	store.cfgMu.Unlock()
	t.Setenv("CONTEXT", "99999")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config limits: %v", err)
	}
	if rc.ContextLimit != 99999 {
		t.Errorf("CONTEXT should override config: got %d", rc.ContextLimit)
	}
	if rc.OutputLimit != 8192 || rc.TokenBudget != 5000 || !approxEqual(rc.CostBudget, 1.25) {
		t.Errorf("config limits/budgets = output %d token %d cost %v", rc.OutputLimit, rc.TokenBudget, rc.CostBudget)
	}
	t.Setenv("CONTEXT", "")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig config context: %v", err)
	}
	if rc.ContextLimit != 64000 || !rc.ContextLocked {
		t.Errorf("config context = %d (locked=%v), want 64000/locked", rc.ContextLimit, rc.ContextLocked)
	}
	rc, err = store.ResolveConfigWithOverrides(RuntimeOverrides{TokenBudget: 300, CostBudget: 0.25})
	if err != nil {
		t.Fatalf("ResolveConfig budget overrides: %v", err)
	}
	if rc.TokenBudget != 300 || !approxEqual(rc.CostBudget, 0.25) {
		t.Errorf("budget overrides = token %d cost %v", rc.TokenBudget, rc.CostBudget)
	}

	// Env budget fallbacks when config leaves them unset.
	store.cfgMu.Lock()
	store.cfg.TokenBudget = 0
	store.cfg.CostBudget = 0
	store.cfgMu.Unlock()
	t.Setenv("JOKOD_TOKEN_BUDGET", "2000")
	t.Setenv("JOKOD_COST_BUDGET", "0.5")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env budgets: %v", err)
	}
	if rc.TokenBudget != 2000 || !approxEqual(rc.CostBudget, 0.5) {
		t.Errorf("env budgets = token %d cost %v", rc.TokenBudget, rc.CostBudget)
	}
}

func TestEstimateCostWithCachePricing(t *testing.T) {
	pricing := ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10}
	est := pricing.EstimateCost(1_000_000, 200_000, 100_000, 500_000)
	if est.InputTokens != 700_000 || est.CachedTokens != 200_000 || est.CacheWriteTokens != 100_000 || est.OutputTokens != 500_000 {
		t.Errorf("token breakdown = %+v", est)
	}
	if !approxEqual(est.InputCost, 5.6) || !approxEqual(est.CachedCost, 0.08) ||
		!approxEqual(est.CacheWriteCost, 1.0) || !approxEqual(est.OutputCost, 20.0) {
		t.Errorf("cost breakdown = %+v", est)
	}
	if !approxEqual(est.Total, 26.68) {
		t.Errorf("total = %v, want 26.68", est.Total)
	}

	// Unset cache prices fall back to the regular input price.
	fallback := ModelPricing{Input: 6}.EstimateCost(1_000_000, 500_000, 100_000, 0)
	if !approxEqual(fallback.CachedCost, 3.0) || !approxEqual(fallback.CacheWriteCost, 0.6) || !approxEqual(fallback.Total, 6.0) {
		t.Errorf("fallback pricing = %+v", fallback)
	}

	// Negative and oversized cache counts are clamped safely.
	clamped := pricing.EstimateCost(-10, 50, 0, -5)
	if clamped.Total != 0 || clamped.InputTokens != 0 {
		t.Errorf("clamped estimate = %+v", clamped)
	}
	over := ModelPricing{Input: 1_000_000}.EstimateCost(10, 20, 20, 0)
	if over.CachedTokens != 10 || over.InputTokens != 0 || over.CacheWriteTokens != 0 || !approxEqual(over.Total, 10) {
		t.Errorf("oversized cache estimate = %+v", over)
	}
}

func TestBudgetCapsCheckErrors(t *testing.T) {
	if !(BudgetCaps{TokenBudget: 10}).Enabled() || (BudgetCaps{}).Enabled() {
		t.Error("Enabled returned wrong value")
	}
	if err := (BudgetCaps{TokenBudget: 100}).Check(100, 0); err != nil {
		t.Errorf("exact token budget should pass: %v", err)
	}
	err := (BudgetCaps{TokenBudget: 100}).Check(101, 0)
	if err == nil || !strings.Contains(err.Error(), "token budget") || !strings.Contains(err.Error(), "101") {
		t.Errorf("token budget err = %v", err)
	}
	err = (BudgetCaps{CostBudget: 0.01}).Check(0, 0.02)
	if err == nil || !strings.Contains(err.Error(), "cost budget") || !strings.Contains(err.Error(), "$0.0200") {
		t.Errorf("cost budget err = %v", err)
	}
	if err := (BudgetCaps{CostBudget: 0.01}).Check(0, 0.01); err != nil {
		t.Errorf("exact cost budget should pass: %v", err)
	}
}

func TestAgentEnforcesTokenBudget(t *testing.T) {
	t.Run("after response", func(t *testing.T) {
		fp := newFakeProvider(t, sseHandler(
			contentChunk("answer"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		))
		var done doneMsg
		finished := false
		agent := &Agent{
			provider:    "openai",
			baseURL:     fp.server.URL,
			key:         "test",
			model:       "test-model",
			tokenBudget: 10,
			history:     []Message{{Role: "system", Content: "sys"}},
			send: func(msg tea.Msg) {
				if d, ok := msg.(doneMsg); ok {
					done, finished = d, true
				}
			},
		}
		agent.Run(context.Background(), "hello", false)
		if !finished || done.err == nil {
			t.Fatalf("doneMsg = %+v (finished=%v), want budget error", done, finished)
		}
		if !strings.Contains(done.err.Error(), "budget exceeded") || !strings.Contains(done.err.Error(), "token budget") {
			t.Errorf("err = %v, want clear token budget error", done.err)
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
		fp := newFakeProvider(t, sseHandler(
			toolCallChunk(0, "call_1", "bash", `{"command":"touch budget-created.txt"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		))
		var done doneMsg
		agent := &Agent{
			provider:    "openai",
			baseURL:     fp.server.URL,
			key:         "test",
			model:       "test-model",
			root:        root,
			tokenBudget: 5,
			history:     []Message{{Role: "system", Content: "sys"}},
			send: func(msg tea.Msg) {
				if d, ok := msg.(doneMsg); ok {
					done = d
				}
			},
		}
		agent.Run(context.Background(), "run tool", false)
		if done.err == nil || !strings.Contains(done.err.Error(), "token budget") {
			t.Fatalf("done.err = %v, want token budget error", done.err)
		}
		if _, err := os.Stat(filepath.Join(dir, "budget-created.txt")); !os.IsNotExist(err) {
			t.Errorf("tool ran after budget stop: stat err = %v", err)
		}
		foundSkipped := false
		for _, msg := range agent.history {
			if msg.Role == "tool" && strings.Contains(msg.Content, "not executed: budget exceeded") {
				foundSkipped = true
			}
		}
		if !foundSkipped {
			t.Errorf("history missing skipped tool result: %+v", agent.history)
		}
	})
}

func TestAgentEnforcesCostBudget(t *testing.T) {
	server := sseServer(t, strings.Join([]string{
		`data: {"choices":[{"finish_reason":"stop","delta":{"content":"hi"}}],"usage":{"total_tokens":5,"prompt_tokens":0,"completion_tokens":5}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n"))
	defer server.Close()
	var done doneMsg
	agent := &Agent{
		provider:   "openai",
		baseURL:    server.URL,
		key:        "test",
		model:      "test-model",
		costBudget: 1.0,
		pricing:    ModelPricing{Output: 1_000_000}, // $1 per token
		history:    []Message{{Role: "system", Content: "sys"}},
		send: func(msg tea.Msg) {
			if d, ok := msg.(doneMsg); ok {
				done = d
			}
		},
	}
	agent.Run(context.Background(), "hello", false)
	if done.err == nil || !strings.Contains(done.err.Error(), "cost budget") {
		t.Fatalf("done.err = %v, want cost budget error", done.err)
	}
	if !strings.Contains(done.err.Error(), "$5.00") {
		t.Errorf("err missing estimated cost: %v", done.err)
	}
}

func TestStreamCostUsageAndOutputLimit(t *testing.T) {
	fp := newFakeProvider(t, sseHandler(
		contentChunk("ok"),
		`{"choices":[{"finish_reason":"stop","delta":{}}],"usage":{"total_tokens":120,"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":10,"cache_write_tokens":30}}}`,
		"[DONE]",
	))
	var gotUsage *usageMsg
	agent := &Agent{
		provider:    "openai",
		baseURL:     fp.server.URL,
		key:         "test",
		model:       "test-model",
		outputLimit: 4096,
		pricing:     ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10},
		history:     []Message{{Role: "system", Content: "sys"}},
		send: func(msg tea.Msg) {
			if u, ok := msg.(usageMsg); ok {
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
		t.Fatal("missing usageMsg")
	}
	if gotUsage.cacheWrite != 30 || gotUsage.prompt != 100 || gotUsage.output != 20 {
		t.Errorf("usage = %+v", *gotUsage)
	}
	wantCost := 0.001584 // 60*8 + 10*0.4 + 30*10 + 20*40, all / 1M
	if !approxEqual(gotUsage.cost, wantCost) {
		t.Errorf("usage cost = %v, want %v", gotUsage.cost, wantCost)
	}
	if agent.sessionCacheWriteTokens != 30 || agent.lastContextTokens != 120 {
		t.Errorf("agent state = cache_write %d context %d", agent.sessionCacheWriteTokens, agent.lastContextTokens)
	}
	if !approxEqual(agent.sessionCostEstimate().Total, wantCost) {
		t.Errorf("session cost = %v, want %v", agent.sessionCostEstimate().Total, wantCost)
	}
}

func TestApplyCatalogSpecRespectsLocks(t *testing.T) {
	agent := &Agent{contextLimit: 1234, contextLocked: true, outputLimit: 111, pricing: ModelPricing{}}
	agent.applyCatalogSpec(&ModelSpec{
		ContextLimit: 5000,
		OutputLimit:  222,
		Pricing:      ModelPricing{Input: 8, Output: 40},
	})
	if agent.contextLimit != 1234 {
		t.Errorf("locked context changed to %d", agent.contextLimit)
	}
	if agent.outputLimit != 222 {
		t.Errorf("unlocked output = %d, want 222", agent.outputLimit)
	}
	if agent.pricing.Input != 8 || agent.pricing.Output != 40 {
		t.Errorf("pricing = %+v", agent.pricing)
	}
	// Switching to a model without catalog metadata resets unlocked fields.
	agent.applyCatalogSpec(nil)
	if agent.contextLimit != 1234 || agent.outputLimit != 0 || agent.pricing != (ModelPricing{}) {
		t.Errorf("after nil spec: context=%d output=%d pricing=%+v", agent.contextLimit, agent.outputLimit, agent.pricing)
	}
	unlocked := &Agent{contextLimit: 5000, outputLimit: 200}
	unlocked.applyCatalogSpec(nil)
	if unlocked.contextLimit != defaultContextLimit || unlocked.outputLimit != 0 {
		t.Errorf("unlocked defaults = %d/%d", unlocked.contextLimit, unlocked.outputLimit)
	}
}

func TestHeadlessSummaryIncludesContextAndCost(t *testing.T) {
	t.Run("plain summary", func(t *testing.T) {
		setupHeadlessTest(t)
		fp := newFakeProvider(t, sseHandler(
			contentChunk("ok"),
			finishChunk("stop", 10, 2, 5, 15),
			"[DONE]",
		))
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "hello",
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		if got := strings.TrimSpace(stdout.String()); got != "ok" {
			t.Errorf("stdout = %q", got)
		}
		want := "[usage] context 0% (15/1050.0K) · 10 in / 5 out · $0.0003"
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr summary = %q, want substring %q", stderr.String(), want)
		}
	})

	t.Run("json result and usage", func(t *testing.T) {
		setupHeadlessTest(t)
		fp := newFakeProvider(t, sseHandler(
			contentChunk("ok"),
			finishChunk("stop", 10, 2, 5, 15),
			"[DONE]",
		))
		var stdout, stderr bytes.Buffer
		err := runHeadless(cliOptions{
			command:    cmdRun,
			runMessage: "hello",
			jsonOutput: true,
			overrides:  RuntimeOverrides{BaseURL: fp.server.URL},
		}, &stdout, &stderr, strings.NewReader(""))
		if err != nil {
			t.Fatalf("runHeadless: %v (stderr=%s)", err, stderr.String())
		}
		byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
		start := byType["run_start"][0]
		if start["context_limit"] != float64(1050000) || start["output_limit"] != float64(128000) {
			t.Errorf("run_start limits = %#v", start)
		}
		usage := byType["usage"][0]
		wantCost := 0.0002648
		if !approxEqual(usage["cost_usd"].(float64), wantCost) {
			t.Errorf("usage cost_usd = %v, want %v", usage["cost_usd"], wantCost)
		}
		if usage["context_used"] != float64(15) || usage["context_limit"] != float64(1050000) {
			t.Errorf("usage context = %#v", usage)
		}
		result := byType["result"][0]
		if result["context_used"] != float64(15) || result["context_limit"] != float64(1050000) ||
			result["context_percent"] != float64(0) || result["output_limit"] != float64(128000) {
			t.Errorf("result context fields = %#v", result)
		}
		if !approxEqual(result["cost_usd"].(float64), wantCost) {
			t.Errorf("result cost_usd = %v, want %v", result["cost_usd"], wantCost)
		}
	})
}

func TestHeadlessBudgetStopsRun(t *testing.T) {
	setupHeadlessTest(t)
	fp := newFakeProvider(t, sseHandler(
		contentChunk("ok"),
		finishChunk("stop", 10, 0, 5, 15),
		"[DONE]",
	))
	var stdout, stderr bytes.Buffer
	err := runHeadless(cliOptions{
		command:    cmdRun,
		runMessage: "hello",
		jsonOutput: true,
		overrides:  RuntimeOverrides{BaseURL: fp.server.URL, TokenBudget: 10},
	}, &stdout, &stderr, strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), "budget exceeded") {
		t.Fatalf("err = %v, want budget exceeded", err)
	}
	if exitCodeForError(err) != 1 {
		t.Errorf("exit code = %d, want 1", exitCodeForError(err))
	}
	if requests := fp.Requests(); len(requests) != 1 {
		t.Errorf("requests = %d, want 1", len(requests))
	}
	byType := eventsByType(parseNDJSONEvents(t, stdout.String()))
	if byType["run_start"][0]["token_budget"] != float64(10) {
		t.Errorf("run_start token_budget = %#v", byType["run_start"][0])
	}
	result := byType["result"][0]
	if result["status"] != "error" || !strings.Contains(fmt.Sprint(result["error"]), "budget exceeded") ||
		result["token_budget"] != float64(10) {
		t.Errorf("result = %#v", result)
	}
}

func TestParseLimitBudgetFlags(t *testing.T) {
	opts, err := parseArgs([]string{
		"run", "--context-limit", "64000", "--output-limit", "4096",
		"--token-budget", "5000", "--cost-budget", "0.50", "hello",
	})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	want := RuntimeOverrides{
		ContextLimit: 64000,
		OutputLimit:  4096,
		TokenBudget:  5000,
		CostBudget:   0.50,
	}
	if opts.overrides != want {
		t.Errorf("overrides = %+v, want %+v", opts.overrides, want)
	}
	opts, err = parseArgs([]string{"run", "--context", "32000", "hello"})
	if err != nil || opts.overrides.ContextLimit != 32000 {
		t.Errorf("--context opts = %+v, %v", opts, err)
	}
	for _, args := range [][]string{
		{"run", "--context-limit", "-1", "hello"},
		{"run", "--output-limit", "-1", "hello"},
		{"run", "--token-budget", "-1", "hello"},
		{"run", "--cost-budget", "-0.5", "hello"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) should fail", args)
		}
	}
	var usage bytes.Buffer
	printUsage(&usage)
	for _, wantFlag := range []string{"--context-limit", "--output-limit", "--token-budget", "--cost-budget"} {
		if !strings.Contains(usage.String(), wantFlag) {
			t.Errorf("usage missing %q", wantFlag)
		}
	}
}

func TestTUIDisplaysContextCostAndBudget(t *testing.T) {
	agent := &Agent{
		model:        "test-model",
		contextLimit: 1000,
		tokenBudget:  500,
		costBudget:   1.0,
		pricing:      ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10},
	}
	m := newModel(agent)
	if m.limit != 1000 {
		t.Fatalf("newModel limit = %d, want 1000", m.limit)
	}
	m.width, m.height = 120, 35
	m.Update(usageMsg{total: 250, prompt: 200, cached: 50, output: 50})

	status := ansi.Strip(m.status())
	if !strings.Contains(status, "ctx: 25%") {
		t.Errorf("status = %q, want ctx percent", status)
	}
	side := ansi.Strip(m.sidebar())
	for _, want := range []string{
		"Turn: 200/50 · $0.0032",
		"Session: 200/50 · $0.0032",
		"Context: 25% used (250/1.0K)",
		"Cache: 25% hit",
		"Budget: 500 tok / $1.00",
	} {
		if !strings.Contains(side, want) {
			t.Errorf("sidebar missing %q:\n%s", want, side)
		}
	}
	// Usage is accumulated in the session, and budget checks use session totals.
	m.Update(usageMsg{total: 250, prompt: 200, cached: 50, output: 50})
	if m.sessionUsage.prompt != 400 || m.sessionUsage.output != 100 {
		t.Errorf("session usage = %+v", m.sessionUsage)
	}
	if !strings.Contains(ansi.Strip(m.status()), "ctx: 25%") {
		t.Errorf("status after second turn = %q, want latest context 25%%", ansi.Strip(m.status()))
	}
}
