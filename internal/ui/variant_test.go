package ui

import (
	"strings"
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestVariantPickerSelectsAndPersists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &app.Agent{Store: store, Provider: "openai", Model: "gpt-6.3-astra", Effort: "low"}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	if cmd := m.handleCommand("/variant"); cmd != nil {
		t.Fatalf("unexpected cmd: %v", cmd)
	}
	if m.variantPicker == nil {
		t.Fatal("/variant without args should open the variant picker")
	}
	if m.variantPicker.selected != variantIndex("low") {
		t.Errorf("selected = %d, want low", m.variantPicker.selected)
	}
	view := ansi.Strip(m.variantPickerView())
	for _, want := range []string{"Reasoning variant", "default", "low", "medium", "high", "enter confirm"} {
		if !strings.Contains(view, want) {
			t.Errorf("variant picker missing %q:\n%s", want, view)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := m.variantPicker.current(); got != "medium" {
		t.Fatalf("after down current = %q, want medium", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.variantPicker != nil {
		t.Fatal("variant picker should close after enter")
	}
	if agent.Effort != "medium" {
		t.Errorf("agent effort = %q, want medium", agent.Effort)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Variant != "medium" {
		t.Errorf("saved variant = %q, want medium", cfg.Variant)
	}
}

func TestVariantPickerFromModelPickerKeepsPendingChoice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &app.Agent{Store: store, Provider: "openai", Model: "gpt-6.3-astra"}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	p, err := newModelPicker(store, "", "high")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	m.picker = p
	before := testutil.ReadConfigJSON(t, store.ConfigPath()).Variant

	m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	if m.variantPicker == nil || !m.variantPicker.fromModelPicker {
		t.Fatal("ctrl+v in model picker should open variant picker")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.variantPicker != nil {
		t.Fatal("variant picker should close after selection")
	}
	if m.picker != p || p.variant != "medium" {
		t.Errorf("picker variant = %q, picker preserved=%v; want medium and open", p.variant, m.picker == p)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Variant != before {
		t.Errorf("variant should not persist until model selection: before=%q after=%q", before, cfg.Variant)
	}
}

func TestVariantCommandDirectValue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &app.Agent{Store: store, Provider: "openai", Model: "gpt-6.3-astra"}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	if cmd := m.handleCommand("/variant high"); cmd != nil {
		t.Fatalf("unexpected cmd: %v", cmd)
	}
	if m.variantPicker != nil {
		t.Error("direct /variant high should not open picker")
	}
	if agent.Effort != "high" || testutil.ReadConfigJSON(t, store.ConfigPath()).Variant != "high" {
		t.Errorf("variant = %q config=%q", agent.Effort, testutil.ReadConfigJSON(t, store.ConfigPath()).Variant)
	}
	m.handleCommand("/variant default")
	if agent.Effort != "" || testutil.ReadConfigJSON(t, store.ConfigPath()).Variant != "" {
		t.Errorf("default should clear variant: agent=%q config=%q", agent.Effort, testutil.ReadConfigJSON(t, store.ConfigPath()).Variant)
	}
}
