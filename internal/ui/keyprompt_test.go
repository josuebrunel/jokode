package ui

import (
	"strings"
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestSelectPickerModelPromptsForAPIKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &app.Agent{Store: store, Provider: "openai", Model: "gpt-4o"}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	picker, err := newModelPicker(store, "google", "high")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	picker.appendText("neon")
	m.picker = picker
	m.selectPickerModel()

	if m.picker != nil {
		t.Errorf("picker should close after selection")
	}
	if m.keyPrompt == nil {
		t.Fatal("expected API key prompt for provider without key")
	}
	if m.keyPrompt.choice.Provider != "google" || m.keyPrompt.variant != "high" {
		t.Errorf("key prompt choice = %+v variant %q", m.keyPrompt.choice, m.keyPrompt.variant)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "openai" || cfg.Model != "gpt-6.3-astra" || cfg.Providers["google"].APIKey != "" {
		t.Errorf("selection should wait for key before saving: provider=%q model=%q key=%q",
			cfg.Provider, cfg.Model, cfg.Providers["google"].APIKey)
	}

	view := m.keyPromptView()
	for _, want := range []string{"API key required", "Google", "providers.google.api_key", "enter save", "esc cancel"} {
		if !strings.Contains(view, want) {
			t.Errorf("key prompt view missing %q\n%s", want, view)
		}
	}

	m.handleKeyPromptKey("enter", "")
	if m.keyPrompt == nil || m.keyPrompt.err == "" {
		t.Error("empty API key should keep prompt open with an error")
	}

	m.handleKeyPromptKey("", "gemini-secret")
	if strings.Contains(m.keyPromptView(), "gemini-secret") {
		t.Error("API key should be masked in the prompt")
	}
	m.handleKeyPromptKey("enter", "")

	if m.keyPrompt != nil {
		t.Fatalf("key prompt should close after save, err=%q", m.keyPrompt.err)
	}
	cfg = testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "google" || cfg.Model != "gemini-4-neon" || cfg.Variant != "high" {
		t.Errorf("saved selection = provider %q model %q variant %q", cfg.Provider, cfg.Model, cfg.Variant)
	}
	if cfg.Providers["google"].APIKey != "gemini-secret" {
		t.Errorf("saved google key = %q", cfg.Providers["google"].APIKey)
	}
	if agent.Provider != "google" || agent.Model != "gemini-4-neon" || agent.Effort != "high" || agent.Key != "gemini-secret" {
		t.Errorf("agent state = provider %q model %q effort %q key %q",
			agent.Provider, agent.Model, agent.Effort, agent.Key)
	}
	if !strings.HasPrefix(agent.BaseURL, "https://generativelanguage.googleapis.com") {
		t.Errorf("agent baseURL = %q", agent.BaseURL)
	}
}

func TestKeyPromptCancelDoesNotPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &app.Agent{Store: store, Provider: "openai", Model: "gpt-4o"}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	picker, err := newModelPicker(store, "deepseek", "")
	if err != nil {
		t.Fatalf("newModelPicker: %v", err)
	}
	m.picker = picker
	m.selectPickerModel()
	if m.keyPrompt == nil {
		t.Fatal("expected API key prompt")
	}
	m.handleKeyPromptKey("", "sk-ds")
	m.handleKeyPromptKey("esc", "")
	if m.keyPrompt != nil {
		t.Error("esc should close key prompt")
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "openai" || cfg.Model != "gpt-6.3-astra" || cfg.Providers["deepseek"].APIKey != "" {
		t.Errorf("cancelled prompt should not change config: provider=%q model=%q key=%q",
			cfg.Provider, cfg.Model, cfg.Providers["deepseek"].APIKey)
	}
	if agent.Provider != "openai" || agent.Model != "gpt-4o" {
		t.Errorf("cancelled prompt should not change agent: provider=%q model=%q", agent.Provider, agent.Model)
	}
}

func TestSetProviderAPIKeyErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	if err := store.SetProviderAPIKey("openai", "   "); err == nil {
		t.Error("expected error for empty key")
	}
	if err := store.SetProviderAPIKey("missing", "sk-test"); err == nil {
		t.Error("expected error for unknown provider")
	}
}

func TestKeyPromptAcceptsBracketedPaste(t *testing.T) {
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
	m.keyPrompt = &apiKeyPrompt{
		choice: modelChoice{Provider: "deepseek", ProviderLabel: "DeepSeek", Model: "deepseek-flash"},
	}
	m.Update(tea.PasteMsg{Content: " sk-pasted-key\n"})
	if m.keyPrompt.input != "sk-pasted-key" {
		t.Fatalf("pasted input = %q, want sk-pasted-key", m.keyPrompt.input)
	}
	m.handleKeyPromptKey("enter", "")
	if m.keyPrompt != nil {
		t.Fatalf("key prompt should close after paste + enter, err=%q", m.keyPrompt.err)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if cfg.Providers["deepseek"].APIKey != "sk-pasted-key" {
		t.Errorf("saved key = %q, want sk-pasted-key", cfg.Providers["deepseek"].APIKey)
	}
}

func TestKeyPromptCtrlVPastesClipboard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	oldRead := clipboardRead
	clipboardRead = func() (string, error) { return " sk-clipboard-key\n", nil }
	t.Cleanup(func() { clipboardRead = oldRead })

	agent := &app.Agent{Store: store, Provider: "openai", Model: "gpt-6.3-astra"}
	m := NewModel(agent, store)
	m.width, m.height = 120, 35
	m.keyPrompt = &apiKeyPrompt{
		choice: modelChoice{Provider: "deepseek", ProviderLabel: "DeepSeek", Model: "deepseek-flash"},
	}
	cmd := m.handleKeyPromptKey("ctrl+v", "")
	if cmd == nil {
		t.Fatal("ctrl+v should schedule clipboard read")
	}
	msg := cmd()
	paste, ok := msg.(tea.PasteMsg)
	if !ok {
		t.Fatalf("clipboard command returned %T, want tea.PasteMsg", msg)
	}
	m.Update(paste)
	if m.keyPrompt.input != "sk-clipboard-key" {
		t.Fatalf("pasted input = %q, want sk-clipboard-key", m.keyPrompt.input)
	}
}

func TestPasteStillReachesMainInput(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(tea.PasteMsg{Content: "hello world"})
	if got := m.input.Value(); got != "hello world" {
		t.Fatalf("main input after paste = %q, want hello world", got)
	}
}
