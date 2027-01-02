package ui

import (
	"strings"
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func newListPickerTestModel(t *testing.T) (*model, *jstore.SessionStore) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := newUITestModel(120, 35)
	m.store = store
	m.agent.Store = store
	m.agent.Provider = "openai"
	m.agent.Model = "gpt-6.3-astra"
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
	if m.agent.Provider != "google" {
		t.Errorf("agent provider = %q, want google", m.agent.Provider)
	}
	wantProvider, err := store.GetProvider("google")
	if err != nil {
		t.Fatalf("GetProvider google: %v", err)
	}
	if m.agent.Model != wantProvider.DefaultModel {
		t.Errorf("agent model = %q, want %q", m.agent.Model, wantProvider.DefaultModel)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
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
	if m.agent.Provider != "google" {
		t.Errorf("provider changed after escape: %q", m.agent.Provider)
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
	if err := store.SaveSession(&domain.Session{
		ID: "sess-older-0001", Title: "Older session", Model: "gpt-6.3-astra",
		Messages: []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "older prompt"}, {Role: "assistant", Content: "older answer"}},
	}); err != nil {
		t.Fatalf("SaveSession older: %v", err)
	}
	if err := store.SaveSession(&domain.Session{
		ID: "sess-newer-0002", Title: "Newer session", Model: "gpt-6.3-astra",
		Messages: []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "newer prompt"}, {Role: "assistant", Content: "newer answer"}},
	}); err != nil {
		t.Fatalf("SaveSession newer: %v", err)
	}
	if _, err := store.DB().Exec("UPDATE sessions SET updated_at = 100 WHERE id = ?", "sess-older-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec("UPDATE sessions SET updated_at = 200 WHERE id = ?", "sess-newer-0002"); err != nil {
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
	if m.agent.SessionID != "sess-older-0001" {
		t.Errorf("resumed session = %q, want sess-older-0001", m.agent.SessionID)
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

func TestSessionPickerDeletesWithConfirmation(t *testing.T) {
	m, store := newListPickerTestModel(t)
	for _, s := range []struct{ id, title string }{
		{"sess-older-0001", "Older session"},
		{"sess-newer-0002", "Newer session"},
	} {
		if err := store.SaveSession(&domain.Session{
			ID: s.id, Title: s.title, Model: "gpt-6.3-astra",
			Messages: []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: s.title}},
		}); err != nil {
			t.Fatalf("SaveSession %s: %v", s.id, err)
		}
	}
	if _, err := store.DB().Exec("UPDATE sessions SET updated_at = 100 WHERE id = ?", "sess-older-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec("UPDATE sessions SET updated_at = 200 WHERE id = ?", "sess-newer-0002"); err != nil {
		t.Fatal(err)
	}

	m.handleCommand("/sessions")
	view := ansi.Strip(m.listPickerView())
	if !strings.Contains(view, "ctrl+d delete") {
		t.Fatalf("session popup missing delete hint:\n%s", view)
	}
	m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if m.listPicker.confirmDelete != "sess-newer-0002" {
		t.Fatalf("confirmDelete = %q, want sess-newer-0002", m.listPicker.confirmDelete)
	}
	view = ansi.Strip(m.listPickerView())
	for _, want := range []string{"Delete Newer session?", "y delete", "n/esc cancel"} {
		if !strings.Contains(view, want) {
			t.Errorf("delete confirmation missing %q:\n%s", want, view)
		}
	}
	// Typing while confirming must not filter the list.
	m.Update(tea.PasteMsg{Content: "zzz"})
	m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.listPicker.query != "" {
		t.Errorf("query changed during confirmation: %q", m.listPicker.query)
	}
	// Escape cancels without deleting or closing the picker.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.listPicker == nil || m.listPicker.confirmDelete != "" {
		t.Fatalf("escape should cancel confirmation: %+v", m.listPicker)
	}
	if sessions, _ := store.ListSessions(10); len(sessions) != 2 {
		t.Fatalf("escape deleted a session: %+v", sessions)
	}

	m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m.listPicker == nil || m.listPicker.confirmDelete != "" {
		t.Fatalf("picker should stay open after delete: %+v", m.listPicker)
	}
	sessions, err := store.ListSessions(10)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(sessions) != 1 || sessions[0].ID != "sess-older-0001" {
		t.Errorf("sessions after delete = %+v, want only sess-older-0001", sessions)
	}
	if len(m.listPicker.items) != 1 || m.listPicker.items[0].id != "sess-older-0001" {
		t.Errorf("picker items after delete = %+v", m.listPicker.items)
	}
	foundMeta := false
	for _, b := range m.blocks {
		if b.kind == "meta" && strings.Contains(b.text, "Deleted session") {
			foundMeta = true
		}
	}
	if !foundMeta {
		t.Errorf("delete message missing: %+v", m.blocks)
	}
}

func TestSessionDeleteCurrentSessionStartsFresh(t *testing.T) {
	m, store := newListPickerTestModel(t)
	if err := store.SaveSession(&domain.Session{
		ID: "sess-current-0001", Title: "Current work", Model: "gpt-6.3-astra",
		Messages: []domain.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	m.handleCommand("/resume sess-current-0001")
	if m.agent.SessionID != "sess-current-0001" {
		t.Fatalf("setup resume failed: %q", m.agent.SessionID)
	}

	m.handleCommand("/sessions")
	m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})

	if sessions, _ := store.ListSessions(10); len(sessions) != 0 {
		t.Errorf("deleted current session still saved: %+v", sessions)
	}
	if m.agent.SessionID == "sess-current-0001" || m.agent.SessionID == "" {
		t.Errorf("current session id not rotated: %q", m.agent.SessionID)
	}
	if len(m.blocks) != 1 || m.blocks[0].kind != "meta" {
		t.Errorf("transcript not reset after deleting current session: %+v", m.blocks)
	}
	if m.title != "New session" {
		t.Errorf("title = %q, want New session", m.title)
	}
}

func TestSearchResultsOpenPopupAndResume(t *testing.T) {
	m, store := newListPickerTestModel(t)
	if err := store.SaveSession(&domain.Session{
		ID: "sess-search-0001", Title: "Searchable session", Model: "gpt-6.3-astra",
		Messages: []domain.Message{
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
	if m.agent.SessionID != "sess-search-0001" {
		t.Errorf("resumed search session = %q", m.agent.SessionID)
	}
}
