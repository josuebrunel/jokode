package main

import (
	"strings"
	"testing"
)

func TestSelectPickerModelPromptsForAPIKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &Agent{store: store, provider: "openai", model: "gpt-4o"}
	m := newModel(agent)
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
	cfg := readConfigJSON(t, store.ConfigPath())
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
	cfg = readConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "google" || cfg.Model != "gemini-4-neon" || cfg.Variant != "high" {
		t.Errorf("saved selection = provider %q model %q variant %q", cfg.Provider, cfg.Model, cfg.Variant)
	}
	if cfg.Providers["google"].APIKey != "gemini-secret" {
		t.Errorf("saved google key = %q", cfg.Providers["google"].APIKey)
	}
	if agent.provider != "google" || agent.model != "gemini-4-neon" || agent.effort != "high" || agent.key != "gemini-secret" {
		t.Errorf("agent state = provider %q model %q effort %q key %q",
			agent.provider, agent.model, agent.effort, agent.key)
	}
	if !strings.HasPrefix(agent.baseURL, "https://generativelanguage.googleapis.com") {
		t.Errorf("agent baseURL = %q", agent.baseURL)
	}
}

func TestKeyPromptCancelDoesNotPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	agent := &Agent{store: store, provider: "openai", model: "gpt-4o"}
	m := newModel(agent)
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
	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "openai" || cfg.Model != "gpt-6.3-astra" || cfg.Providers["deepseek"].APIKey != "" {
		t.Errorf("cancelled prompt should not change config: provider=%q model=%q key=%q",
			cfg.Provider, cfg.Model, cfg.Providers["deepseek"].APIKey)
	}
	if agent.provider != "openai" || agent.model != "gpt-4o" {
		t.Errorf("cancelled prompt should not change agent: provider=%q model=%q", agent.provider, agent.model)
	}
}

func TestSetProviderAPIKeyErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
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
