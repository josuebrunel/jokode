package main

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func newListPickerTestModel(t *testing.T) (*model, *SessionStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := newUITestModel(120, 35)
	m.store = store
	m.agent.store = store
	m.agent.provider = "openai"
	m.agent.model = "gpt-6.3-astra"
	m.blocks = []block{{kind: "assistant", text: "keep transcript"}}
	return m, store
}

func TestProviderPickerOpensFiltersAndSwitches(t *testing.T) {
	m, store := newListPickerTestModel(t)

	if cmd := m.handleCommand("/provider"); cmd != nil {
		t.Fatalf("/provider returned unexpected cmd")
	}
	if m.listPicker == nil || m.listPicker.kind != "providers" {
		t.Fatalf("provider picker not open: %+v", m.listPicker)
	}
	if len(m.blocks) != 1 || m.blocks[0].text != "keep transcript" {
		t.Errorf("popup should preserve transcript: %+v", m.blocks)
	}
	current, ok := m.listPicker.current()
	if !ok || current.id != "openai" {
		t.Errorf("picker should start on active provider, got %+v ok=%v", current, ok)
	}
	view := ansi.Strip(m.listPickerView())
	for _, want := range []string{"Providers", "Search providers", "OpenAI", "active", "enter switch", "esc close"} {
		if !strings.Contains(view, want) {
			t.Errorf("provider popup missing %q:\n%s", want, view)
		}
	}

	m.Update(tea.PasteMsg{Content: "google"})
	if len(m.listPicker.items) != 1 || m.listPicker.items[0].id != "google" {
		t.Fatalf("provider filter = %+v", m.listPicker.items)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.listPicker != nil {
		t.Error("list picker should close after selection")
	}
	if m.agent.provider != "google" {
		t.Errorf("agent provider = %q, want google", m.agent.provider)
	}
	wantProvider, err := store.GetProvider("google")
	if err != nil {
		t.Fatalf("GetProvider google: %v", err)
	}
	if m.agent.model != wantProvider.DefaultModel {
		t.Errorf("agent model = %q, want %q", m.agent.model, wantProvider.DefaultModel)
	}
	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "google" {
		t.Errorf("saved provider = %q, want google", cfg.Provider)
	}

	// Escape closes the popup without touching the transcript or provider.
	m.blocks = []block{{kind: "assistant", text: "still here"}}
	m.handleCommand("/provider")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.listPicker != nil {
		t.Error("escape should close provider popup")
	}
	if len(m.blocks) != 1 || m.blocks[0].text != "still here" {
		t.Errorf("transcript changed after closing popup: %+v", m.blocks)
	}
	if m.agent.provider != "google" {
		t.Errorf("provider changed after escape: %q", m.agent.provider)
	}
}

func TestProviderPickerFiltersOnTyping(t *testing.T) {
	m, _ := newListPickerTestModel(t)
	m.handleCommand("/provider")
	for _, r := range "xai" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if len(m.listPicker.items) != 1 || m.listPicker.items[0].id != "xai" {
		t.Fatalf("typed filter = %+v", m.listPicker.items)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if len(m.listPicker.items) == 0 || m.listPicker.query != "xa" {
		t.Errorf("backspace query = %q items=%d", m.listPicker.query, len(m.listPicker.items))
	}
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if m.listPicker.query != "" || len(m.listPicker.items) != len(m.listPicker.all) {
		t.Errorf("ctrl+u should clear filter: query=%q items=%d/%d", m.listPicker.query, len(m.listPicker.items), len(m.listPicker.all))
	}
}

func TestSessionPickerResumesSelectedSession(t *testing.T) {
	m, store := newListPickerTestModel(t)
	if err := store.SaveSession(&Session{
		ID: "sess-older-0001", Title: "Older session", Model: "gpt-6.3-astra",
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "older prompt"}, {Role: "assistant", Content: "older answer"}},
	}); err != nil {
		t.Fatalf("SaveSession older: %v", err)
	}
	if err := store.SaveSession(&Session{
		ID: "sess-newer-0002", Title: "Newer session", Model: "gpt-6.3-astra",
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "newer prompt"}, {Role: "assistant", Content: "newer answer"}},
	}); err != nil {
		t.Fatalf("SaveSession newer: %v", err)
	}
	if _, err := store.db.Exec("UPDATE sessions SET updated_at = 100 WHERE id = ?", "sess-older-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec("UPDATE sessions SET updated_at = 200 WHERE id = ?", "sess-newer-0002"); err != nil {
		t.Fatal(err)
	}

	m.handleCommand("/sessions")
	if m.listPicker == nil || m.listPicker.kind != "sessions" {
		t.Fatalf("session picker not open: %+v", m.listPicker)
	}
	if len(m.blocks) != 1 || m.blocks[0].text != "keep transcript" {
		t.Errorf("session popup should preserve transcript: %+v", m.blocks)
	}
	view := ansi.Strip(m.listPickerView())
	for _, want := range []string{"Sessions", "Search sessions", "Newer session", "enter resume"} {
		if !strings.Contains(view, want) {
			t.Errorf("session popup missing %q:\n%s", want, view)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.listPicker != nil {
		t.Error("session picker should close after selection")
	}
	if m.agent.sessionID != "sess-older-0001" {
		t.Errorf("resumed session = %q, want sess-older-0001", m.agent.sessionID)
	}
	if len(m.blocks) == 0 || !strings.Contains(m.blocks[len(m.blocks)-1].text, "Resumed session sess-older-0001") {
		t.Errorf("resume message missing: %+v", m.blocks)
	}

	// /resume without an id opens the same picker.
	m.handleCommand("/resume")
	if m.listPicker == nil || m.listPicker.kind != "sessions" {
		t.Error("/resume should open session picker")
	}
}

func TestSearchResultsOpenPopupAndResume(t *testing.T) {
	m, store := newListPickerTestModel(t)
	if err := store.SaveSession(&Session{
		ID: "sess-search-0001", Title: "Searchable session", Model: "gpt-6.3-astra",
		Messages: []Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "please remember the needle in this prompt"},
			{Role: "assistant", Content: "I found the needle"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	m.handleCommand("/search needle")
	if m.listPicker == nil || m.listPicker.kind != "search" {
		t.Fatalf("search picker not open: %+v", m.listPicker)
	}
	if len(m.blocks) != 1 || m.blocks[0].text != "keep transcript" {
		t.Errorf("search popup should preserve transcript: %+v", m.blocks)
	}
	view := ansi.Strip(m.listPickerView())
	for _, want := range []string{"Search results: needle", "Filter results", "Searchable session", "needle", "enter resume session"} {
		if !strings.Contains(view, want) {
			t.Errorf("search popup missing %q:\n%s", want, view)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.listPicker != nil {
		t.Error("search picker should close after selection")
	}
	if m.agent.sessionID != "sess-search-0001" {
		t.Errorf("resumed search session = %q", m.agent.sessionID)
	}
}
