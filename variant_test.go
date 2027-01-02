package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestVariantPickerSelectsAndPersists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &Agent{store: store, provider: "openai", model: "gpt-6.3-astra", effort: "low"}
	m := newModel(agent)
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
	if agent.effort != "medium" {
		t.Errorf("agent effort = %q, want medium", agent.effort)
	}
	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Variant != "medium" {
		t.Errorf("saved variant = %q, want medium", cfg.Variant)
	}
}

func TestVariantPickerFromModelPickerKeepsPendingChoice(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &Agent{store: store, provider: "openai", model: "gpt-6.3-astra"}
	m := newModel(agent)
	m.width, m.height = 120, 35
	p, err := newModelPicker(store, "", "high")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	m.picker = p
	before := readConfigJSON(t, store.ConfigPath()).Variant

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
	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Variant != before {
		t.Errorf("variant should not persist until model selection: before=%q after=%q", before, cfg.Variant)
	}
}

func TestVariantCommandDirectValue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &Agent{store: store, provider: "openai", model: "gpt-6.3-astra"}
	m := newModel(agent)
	m.width, m.height = 120, 35
	if cmd := m.handleCommand("/variant high"); cmd != nil {
		t.Fatalf("unexpected cmd: %v", cmd)
	}
	if m.variantPicker != nil {
		t.Error("direct /variant high should not open picker")
	}
	if agent.effort != "high" || readConfigJSON(t, store.ConfigPath()).Variant != "high" {
		t.Errorf("variant = %q config=%q", agent.effort, readConfigJSON(t, store.ConfigPath()).Variant)
	}
	m.handleCommand("/variant default")
	if agent.effort != "" || readConfigJSON(t, store.ConfigPath()).Variant != "" {
		t.Errorf("default should clear variant: agent=%q config=%q", agent.effort, readConfigJSON(t, store.ConfigPath()).Variant)
	}
}
