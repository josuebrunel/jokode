package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeedProvidersAndResolveConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, key := range []string{
		"PROVIDER", "MODEL", "JOKOD_BASE_URL", "OPENAI_BASE_URL",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"DEEPSEEK_API_KEY", "OPENCODE_API_KEY", "NVIDIA_API_KEY",
	} {
		t.Setenv(key, "")
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	providers, err := store.ListProviders()
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	wantNames := []string{"claude", "deepseek", "google", "nvidia", "openai", "opencode"}
	if len(providers) != len(wantNames) {
		t.Fatalf("got %d providers, want %d", len(providers), len(wantNames))
	}
	for i, want := range wantNames {
		if providers[i].Name != want {
			t.Errorf("provider[%d] = %q, want %q", i, providers[i].Name, want)
		}
	}

	models, err := store.ListModels("openai")
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("expected models for openai")
	}

	t.Setenv("OPENAI_API_KEY", "sk-test")
	cfg, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if cfg.Provider.Name != "openai" {
		t.Errorf("provider = %q, want openai", cfg.Provider.Name)
	}
	if cfg.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("baseURL = %q", cfg.BaseURL)
	}
	if cfg.Model != "gpt-4o" {
		t.Errorf("model = %q, want gpt-4o", cfg.Model)
	}
	if cfg.APIKey != "sk-test" {
		t.Errorf("api key = %q, want sk-test", cfg.APIKey)
	}

	if err := store.SetPref("active_provider", "claude"); err != nil {
		t.Fatalf("SetPref: %v", err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	cfg, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig claude: %v", err)
	}
	if cfg.Provider.Name != "claude" || cfg.Model != "claude-sonnet-4-5" {
		t.Errorf("got provider=%q model=%q", cfg.Provider.Name, cfg.Model)
	}
	if !strings.HasPrefix(cfg.BaseURL, "https://api.anthropic.com/v1") {
		t.Errorf("baseURL = %q", cfg.BaseURL)
	}

	t.Setenv("MODEL", "claude-opus-4-1")
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("expected missing key error, got %v", err)
	}

	t.Setenv("PROVIDER", "google")
	t.Setenv("GOOGLE_API_KEY", "google-test")
	cfg, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig google: %v", err)
	}
	if cfg.Provider.Name != "google" || cfg.APIKey != "google-test" {
		t.Errorf("got provider=%q key=%q", cfg.Provider.Name, cfg.APIKey)
	}
}

func TestLoadDotEnvFile(t *testing.T) {
	const keepKey = "JOKOD_TEST_DOTENV_KEEP"
	const newKey = "JOKOD_TEST_DOTENV_NEW"
	t.Setenv(keepKey, "existing")
	t.Setenv(newKey, "")
	os.Unsetenv(newKey)
	t.Cleanup(func() { os.Unsetenv(newKey) })

	path := filepath.Join(t.TempDir(), ".env")
	content := "# comment\n" +
		"export " + keepKey + "=from-file\n" +
		newKey + "=\"from-file\"\n" +
		"JOKOD_TEST_DOTENV_EMPTY=\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadDotEnvFile(path); err != nil {
		t.Fatalf("loadDotEnvFile: %v", err)
	}
	if got := os.Getenv(keepKey); got != "existing" {
		t.Errorf("%s = %q, want existing env to win", keepKey, got)
	}
	if got := os.Getenv(newKey); got != "from-file" {
		t.Errorf("%s = %q, want from-file", newKey, got)
	}
	if _, ok := os.LookupEnv("JOKOD_TEST_DOTENV_EMPTY"); ok {
		t.Error("empty .env values should be skipped")
	}
}

func TestMigrateLegacyMCPConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".jokod")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := `{
		"servers": {
			"filesystem": {
				"command": "npx",
				"args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
				"env": {"FOO": "bar"},
				"allowed_tools": ["read_file", "write_file"],
				"safe_tools": ["read_file"]
			}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	if _, err := os.Stat(filepath.Join(dir, "config.json")); !os.IsNotExist(err) {
		t.Errorf("legacy config.json should be moved, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json.migrated")); err != nil {
		t.Errorf("expected migrated backup: %v", err)
	}

	cfg, err := LoadMCPConfig(store)
	if err != nil {
		t.Fatalf("LoadMCPConfig: %v", err)
	}
	sc, ok := cfg.Servers["filesystem"]
	if !ok {
		t.Fatal("filesystem server not migrated")
	}
	if sc.Command != "npx" {
		t.Errorf("command = %q", sc.Command)
	}
	if len(sc.Args) != 3 || len(sc.AllowedTools) != 2 || len(sc.SafeTools) != 1 || sc.Env["FOO"] != "bar" {
		t.Errorf("migrated fields wrong: %+v", sc)
	}
	mgr, err := NewMCPManager(store)
	if err != nil {
		t.Fatalf("NewMCPManager: %v", err)
	}
	if _, ok := mgr.config.Servers["filesystem"]; !ok {
		t.Error("MCPManager missing migrated server")
	}
}

func TestEnsureEnvTemplate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, created, err := ensureEnvTemplate()
	if err != nil {
		t.Fatalf("ensureEnvTemplate: %v", err)
	}
	if !created {
		t.Fatal("expected env template to be created")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("permissions = %o, want 600", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "OPENAI_API_KEY") {
		t.Error("template missing OPENAI_API_KEY hint")
	}
	_, created, err = ensureEnvTemplate()
	if err != nil || created {
		t.Errorf("second call: created=%v err=%v, want created=false", created, err)
	}
}
