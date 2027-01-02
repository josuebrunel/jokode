package store

import (
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
)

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
		t.Fatalf("domain.ModelSpec(openai, gpt-6.3-astra) = %+v, %v", spec, ok)
	}
	if spec.ContextLimit != 1050000 || spec.OutputLimit != 128000 {
		t.Errorf("limits = %d/%d, want 1050000/128000", spec.ContextLimit, spec.OutputLimit)
	}
	wantPricing := domain.ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10}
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
	if rc.Pricing != (domain.ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10}) {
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
	rc, err = store.ResolveConfigWithOverrides(domain.RuntimeOverrides{ContextLimit: 40000})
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
	rc, err = store.ResolveConfigWithOverrides(domain.RuntimeOverrides{OutputLimit: 2048})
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
	rc, err = store.ResolveConfigWithOverrides(domain.RuntimeOverrides{TokenBudget: 300, CostBudget: 0.25})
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
