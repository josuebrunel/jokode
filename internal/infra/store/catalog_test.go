package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
)

func cloneEmbeddedCatalog(t *testing.T) domain.CatalogFile {
	t.Helper()
	data, err := json.Marshal(embeddedCatalog)
	if err != nil {
		t.Fatalf("marshal catalog: %v", err)
	}
	var cp domain.CatalogFile
	if err := json.Unmarshal(data, &cp); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	return cp
}

func TestEmbeddedCatalogIsValid(t *testing.T) {
	if err := domain.ValidateCatalog(embeddedCatalog); err != nil {
		t.Fatalf("embedded catalog invalid: %v", err)
	}
	want := []string{"openai", "claude", "google", "deepseek", "opencode", "nvidia", "openrouter", "groq", "mistral", "xai"}
	seen := make(map[string]bool)
	for _, p := range embeddedCatalog.Providers {
		seen[p.ID] = true
		if len(p.Models) == 0 {
			t.Errorf("provider %s has no models", p.ID)
		}
		foundDefault := false
		for _, m := range p.Models {
			if m.ID == p.DefaultModel {
				foundDefault = true
				break
			}
		}
		if !foundDefault {
			t.Errorf("provider %s default model %q not in catalog", p.ID, p.DefaultModel)
		}
	}
	for _, name := range want {
		if !seen[name] {
			t.Errorf("embedded catalog missing provider %q", name)
		}
	}
}

func TestSyncCatalogFromSourcePreservesCustomAndUpdatesConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	if err := store.SetProviderAPIKey("openai", "sk-keep-me"); err != nil {
		store.Close()
		t.Fatalf("SetProviderAPIKey: %v", err)
	}
	custom := &domain.Provider{Name: "local", BaseURL: "http://localhost:11434/v1", Protocol: "openai", DefaultModel: "my-model", Enabled: true}
	if err := insertCatalogProvider(store.db, custom, "custom"); err != nil {
		store.Close()
		t.Fatalf("insertCatalogProvider: %v", err)
	}
	if err := insertCustomModel(store.db, "local", "my-model"); err != nil {
		store.Close()
		t.Fatalf("insertCustomModel: %v", err)
	}

	updated := cloneEmbeddedCatalog(t)
	updated.Version = "2099-01-01"
	for i := range updated.Providers {
		if updated.Providers[i].ID == "openai" {
			updated.Providers[i].BaseURL = "https://new.example/v1"
			updated.Providers[i].DefaultModel = "gpt-test"
			updated.Providers[i].Models = append(updated.Providers[i].Models, domain.CatalogModel{ID: "gpt-test", Name: "GPT Test", ToolCall: true})
		}
	}
	data, err := json.Marshal(updated)
	if err != nil {
		t.Fatalf("marshal updated catalog: %v", err)
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write catalog: %v", err)
	}

	applied, err := syncCatalogFromSource(store.db, path)
	if err != nil {
		store.Close()
		t.Fatalf("syncCatalogFromSource: %v", err)
	}
	if applied.Version != "2099-01-01" {
		t.Errorf("version = %q", applied.Version)
	}
	var source string
	if err := store.db.QueryRow(`SELECT value FROM catalog_meta WHERE key = 'catalog_source'`).Scan(&source); err != nil {
		store.Close()
		t.Fatalf("catalog_source: %v", err)
	}
	if source != "remote" {
		t.Errorf("catalog source = %q, want remote", source)
	}
	models, err := catalogModelIDs(store.db, "openai")
	if err != nil {
		store.Close()
		t.Fatalf("catalogModelIDs: %v", err)
	}
	if !containsString(models, "gpt-test") {
		t.Errorf("synced model missing: %v", models)
	}
	if ok, err := catalogProviderExists(store.db, "local"); err != nil || !ok {
		t.Errorf("custom provider should survive sync: ok=%v err=%v", ok, err)
	}
	customModels, err := catalogModelIDs(store.db, "local")
	if err != nil {
		store.Close()
		t.Fatalf("catalogModelIDs local: %v", err)
	}
	if !containsString(customModels, "my-model") {
		t.Errorf("custom model should survive sync: %v", customModels)
	}
	store.Close()

	// A new store keeps the newer synced catalog (not reverted to embedded)
	// and refreshes built-in provider metadata while preserving secrets.
	store, err = NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore after sync: %v", err)
	}
	defer store.Close()
	if defaultPath := store.cfgPath; !strings.HasSuffix(defaultPath, filepath.Join(".jokod", "config.json")) {
		t.Errorf("unexpected config path: %s", defaultPath)
	}
	cfg := readConfigJSON(t, store.ConfigPath())
	openai := cfg.Providers["openai"]
	if openai == nil {
		t.Fatal("openai provider missing")
	}
	if openai.APIKey != "sk-keep-me" {
		t.Errorf("API key lost during catalog update: %q", openai.APIKey)
	}
	if openai.BaseURL != "https://new.example/v1" || openai.DefaultModel != "gpt-test" {
		t.Errorf("builtin metadata not refreshed: base=%q default=%q", openai.BaseURL, openai.DefaultModel)
	}
	if cfg.Providers["local"] == nil {
		t.Error("custom provider missing from config after sync")
	}
	models, err = store.ListModels("openai")
	if err != nil {
		t.Fatalf("ListModels after sync: %v", err)
	}
	if !containsString(models, "gpt-test") {
		t.Errorf("synced catalog not kept across restart: %v", models)
	}
}

func TestParseCatalogRejectsInvalid(t *testing.T) {
	cases := []string{
		`{`,
		`{"providers": []}`,
		`{"version": "1", "providers": []}`,
		`{"version": "1", "providers": [{"id": "a", "default_model": "m", "models": [{"id": "m"}]}, {"id": "a", "default_model": "m", "models": [{"id": "m"}]}]}`,
		`{"version": "1", "providers": [{"id": "a", "default_model": "m", "models": [{"id": "m"}, {"id": "m"}]}]}`,
	}
	for _, data := range cases {
		if _, err := domain.ParseCatalog([]byte(data)); err == nil {
			t.Errorf("domain.ParseCatalog(%s) should fail", data)
		}
	}
}

func TestEmbeddedCatalogDoesNotOverrideNewerSyncOnRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}

	newer := cloneEmbeddedCatalog(t)
	newer.Version = "2099-02-02"
	if err := applyCatalog(store.db, &newer, "remote"); err != nil {
		store.Close()
		t.Fatalf("applyCatalog: %v", err)
	}
	store.Close()

	store, err = NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore restart: %v", err)
	}
	defer store.Close()
	var version, source string
	if err := store.db.QueryRow(`SELECT value FROM catalog_meta WHERE key = 'catalog_version'`).Scan(&version); err != nil {
		t.Fatalf("version: %v", err)
	}
	if err := store.db.QueryRow(`SELECT value FROM catalog_meta WHERE key = 'catalog_source'`).Scan(&source); err != nil {
		t.Fatalf("source: %v", err)
	}
	if version != "2099-02-02" || source != "remote" {
		t.Errorf("restart reverted catalog: version=%q source=%q", version, source)
	}
}
