package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
)

func TestTUIDisplaysContextCostAndBudget(t *testing.T) {
	agent := &app.Agent{
		Model:        "test-model",
		ContextLimit: 1000,
		TokenBudget:  500,
		CostBudget:   1.0,
		Pricing:      domain.ModelPricing{Input: 8, Output: 40, CacheRead: 0.4, CacheWrite: 10},
	}
	m := NewModel(agent, nil)
	if m.limit != 1000 {
		t.Fatalf("newModel limit = %d, want 1000", m.limit)
	}
	m.width, m.height = 120, 35
	m.Update(app.UsageMsg{Total: 250, Prompt: 200, Cached: 50, Output: 50})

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
	m.Update(app.UsageMsg{Total: 250, Prompt: 200, Cached: 50, Output: 50})
	if m.sessionUsage.Prompt != 400 || m.sessionUsage.Output != 100 {
		t.Errorf("session usage = %+v", m.sessionUsage)
	}
	if !strings.Contains(ansi.Strip(m.status()), "ctx: 25%") {
		t.Errorf("status after second turn = %q, want latest context 25%%", ansi.Strip(m.status()))
	}
}
