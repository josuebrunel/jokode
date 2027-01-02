package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PROVIDER", "MODEL", "VARIANT", "EFFORT", "JOKOD_BASE_URL", "OPENAI_BASE_URL",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"DEEPSEEK_API_KEY", "OPENCODE_API_KEY", "NVIDIA_API_KEY",
		"JOKOD_DEBUG", "JOKOD_LOG", "JOKOD_LOG_FILE",
		"JOKOD_REQUEST_TIMEOUT", "JOKOD_TURN_TIMEOUT", "JOKOD_BASH_TIMEOUT", "JOKOD_MAX_RETRIES",
		"CONTEXT", "JOKOD_OUTPUT_LIMIT", "JOKOD_TOKEN_BUDGET", "JOKOD_COST_BUDGET",
		"JOKOD_COMPACTION_THRESHOLD", "JOKOD_MAX_TURNS",
	} {
		t.Setenv(key, "")
	}
}

func readConfigJSON(t *testing.T, path string) Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse config: %v", err)
	}
	return cfg
}

func TestConfigSeedsProvidersAndResolves(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	path := store.ConfigPath()
	if path != filepath.Join(home, ".jokod", "config.json") {
		t.Fatalf("config path = %q", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config permissions = %o, want 600", info.Mode().Perm())
	}
	if !store.configCreated {
		t.Error("expected configCreated on first run")
	}

	cfg := readConfigJSON(t, path)
	for _, name := range []string{"google", "openai", "claude", "nvidia", "deepseek", "opencode", "openrouter", "groq", "mistral", "xai"} {
		p, ok := cfg.Providers[name]
		if !ok || p == nil {
			t.Errorf("default provider %q missing from config.json", name)
			continue
		}
		if p.BaseURL == "" || p.DefaultModel == "" || p.APIKeyEnv == "" {
			t.Errorf("provider %q has incomplete metadata: %+v", name, *p)
		}
		if len(p.Models) != 0 {
			t.Errorf("provider %q model list should live in the database, got %v", name, p.Models)
		}
		if !p.Enabled {
			t.Errorf("provider %q should be enabled by default", name)
		}
	}
	if cfg.Provider != "openai" || cfg.Model != "gpt-6.3-astra" {
		t.Errorf("defaults = provider %q model %q", cfg.Provider, cfg.Model)
	}
	if cfg.DefaultProvider != "openai" || cfg.DefaultModel != "gpt-6.3-astra" {
		t.Errorf("default fields = %q %q", cfg.DefaultProvider, cfg.DefaultModel)
	}

	providers, err := store.ListProviders()
	if err != nil {
		t.Fatalf("ListProviders: %v", err)
	}
	wantNames := []string{"claude", "deepseek", "google", "groq", "mistral", "nvidia", "openai", "opencode", "openrouter", "xai"}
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
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("expected missing key error, got %v", err)
	}

	t.Setenv("OPENAI_API_KEY", "sk-test")
	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.Provider.Name != "openai" || rc.Model != "gpt-6.3-astra" || rc.APIKey != "sk-test" {
		t.Errorf("resolved wrong config: %+v", rc)
	}
	if rc.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("baseURL = %q", rc.BaseURL)
	}

	if err := store.SetActiveProvider("claude"); err != nil {
		t.Fatalf("SetActiveProvider: %v", err)
	}
	if err := store.SetModel("claude-opus-5-5"); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if err := store.SetVariant("high"); err != nil {
		t.Fatalf("SetVariant: %v", err)
	}
	cfg = readConfigJSON(t, path)
	if cfg.Provider != "claude" || cfg.Model != "claude-opus-5-5" || cfg.Variant != "high" {
		t.Errorf("persisted config = provider %q model %q variant %q", cfg.Provider, cfg.Model, cfg.Variant)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("permissions after save: info=%v err=%v", info, err)
	}

	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig claude: %v", err)
	}
	if rc.Provider.Name != "claude" || rc.Model != "claude-opus-5-5" || rc.Variant != "high" {
		t.Errorf("got provider=%q model=%q variant=%q", rc.Provider.Name, rc.Model, rc.Variant)
	}
	if !strings.HasPrefix(rc.BaseURL, "https://api.anthropic.com/v1") {
		t.Errorf("baseURL = %q", rc.BaseURL)
	}

	t.Setenv("MODEL", "claude-haiku-5-5")
	t.Setenv("VARIANT", "low")
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, err := store.ResolveConfig(); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("expected missing key error, got %v", err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig with env fallbacks: %v", err)
	}
	if rc.Model != "claude-opus-5-5" || rc.Variant != "high" {
		t.Errorf("config should win over env: model=%q variant=%q", rc.Model, rc.Variant)
	}

	t.Setenv("PROVIDER", "google")
	t.Setenv("MODEL", "gemini-2.5-flash")
	t.Setenv("VARIANT", "low")
	t.Setenv("GOOGLE_API_KEY", "google-test")
	t.Setenv("JOKOD_BASE_URL", "https://env.example/v1")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig precedence: %v", err)
	}
	if rc.Provider.Name != "claude" || rc.Model != "claude-opus-5-5" || rc.Variant != "high" {
		t.Errorf("env should not override config: provider=%q model=%q variant=%q", rc.Provider.Name, rc.Model, rc.Variant)
	}
	if !strings.HasPrefix(rc.BaseURL, "https://api.anthropic.com/v1") {
		t.Errorf("env base URL should not override config: %q", rc.BaseURL)
	}
}

func TestEnvVarsAreFallbacks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	store.cfgMu.Lock()
	store.cfg.Provider = "openai"
	store.cfg.Model = "gpt-4o"
	store.cfg.Variant = "high"
	store.cfg.Providers["openai"].APIKey = "sk-config"
	store.cfgMu.Unlock()

	t.Setenv("PROVIDER", "claude")
	t.Setenv("MODEL", "claude-haiku-4-5")
	t.Setenv("VARIANT", "low")
	t.Setenv("OPENAI_API_KEY", "sk-env")
	t.Setenv("JOKOD_BASE_URL", "https://env.example/v1")

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.Provider.Name != "openai" || rc.Model != "gpt-4o" || rc.Variant != "high" {
		t.Errorf("config values should win: provider=%q model=%q variant=%q", rc.Provider.Name, rc.Model, rc.Variant)
	}
	if rc.APIKey != "sk-config" {
		t.Errorf("config API key should win over env: %q", rc.APIKey)
	}
	if rc.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("config base URL should win over env: %q", rc.BaseURL)
	}

	store.cfgMu.Lock()
	store.cfg.Provider = ""
	store.cfg.DefaultProvider = ""
	store.cfg.Model = ""
	store.cfg.DefaultModel = ""
	store.cfg.Variant = ""
	store.cfg.Providers["openai"].APIKey = ""
	store.cfg.Providers["google"].DefaultModel = ""
	store.cfgMu.Unlock()

	t.Setenv("PROVIDER", "google")
	t.Setenv("MODEL", "gemini-2.5-flash")
	t.Setenv("VARIANT", "low")
	t.Setenv("GOOGLE_API_KEY", "google-test")

	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig env fallback: %v", err)
	}
	if rc.Provider.Name != "google" || rc.Model != "gemini-2.5-flash" || rc.Variant != "low" || rc.APIKey != "google-test" {
		t.Errorf("expected env fallbacks, got provider=%q model=%q variant=%q key=%q", rc.Provider.Name, rc.Model, rc.Variant, rc.APIKey)
	}
	if !strings.HasPrefix(rc.BaseURL, "https://generativelanguage.googleapis.com") {
		t.Errorf("baseURL = %q", rc.BaseURL)
	}

	t.Setenv("VARIANT", "")
	t.Setenv("EFFORT", "medium")
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig EFFORT fallback: %v", err)
	}
	if rc.Variant != "medium" {
		t.Errorf("EFFORT fallback = %q, want medium", rc.Variant)
	}

	store.cfgMu.Lock()
	store.cfg.Providers["google"].BaseURL = ""
	store.cfgMu.Unlock()
	rc, err = store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig base URL fallback: %v", err)
	}
	if rc.BaseURL != "https://env.example/v1" {
		t.Errorf("env base URL fallback = %q", rc.BaseURL)
	}
}

func TestRuntimeOverridesAreNotPersisted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	t.Setenv("DEEPSEEK_API_KEY", "sk-ds")
	t.Setenv("OPENAI_API_KEY", "sk-openai")
	overrides := RuntimeOverrides{
		Provider: "deepseek",
		Model:    "deepseek-reasoner",
		Variant:  "low",
		BaseURL:  "https://override.example/v1",
	}
	rc, err := store.ResolveConfigWithOverrides(overrides)
	if err != nil {
		t.Fatalf("ResolveConfigWithOverrides: %v", err)
	}
	if rc.Provider.Name != "deepseek" || rc.Model != "deepseek-reasoner" || rc.Variant != "low" || rc.APIKey != "sk-ds" {
		t.Errorf("override result = provider %q model %q variant %q key %q", rc.Provider.Name, rc.Model, rc.Variant, rc.APIKey)
	}
	if rc.BaseURL != "https://override.example/v1" {
		t.Errorf("override base URL = %q", rc.BaseURL)
	}

	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "openai" || cfg.Model != "gpt-6.3-astra" || cfg.Variant != "" {
		t.Errorf("overrides were persisted: provider %q model %q variant %q", cfg.Provider, cfg.Model, cfg.Variant)
	}
	if cfg.Providers["openai"].APIKey != "" {
		t.Errorf("overrides should not alter keys: %+v", cfg.Providers["openai"])
	}

	rc, err = store.ResolveConfigWithOverrides(RuntimeOverrides{})
	if err != nil {
		t.Fatalf("ResolveConfig after overrides: %v", err)
	}
	if rc.Provider.Name != "openai" || rc.Model != "gpt-6.3-astra" {
		t.Errorf("config changed after overrides: provider=%q model=%q", rc.Provider.Name, rc.Model)
	}
}

func TestParseArgs(t *testing.T) {
	opts, err := parseArgs(nil)
	if err != nil || opts.command != cmdTUI || opts.overrides != (RuntimeOverrides{}) {
		t.Errorf("parseArgs(nil) = %+v, %v", opts, err)
	}

	for _, args := range [][]string{{"init"}, {"--init"}} {
		opts, err = parseArgs(args)
		if err != nil || opts.command != cmdInit {
			t.Errorf("parseArgs(%v) = %+v, %v", args, opts, err)
		}
	}

	opts, err = parseArgs([]string{"sessions", "-n", "5"})
	if err != nil || opts.command != cmdSessions || opts.limit != 5 {
		t.Errorf("parseArgs(sessions) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--sessions"})
	if err != nil || opts.command != cmdSessions {
		t.Errorf("parseArgs(--sessions) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"models", "google"})
	if err != nil || opts.command != cmdModels || opts.modelsProvider != "google" {
		t.Errorf("parseArgs(models google) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--models"})
	if err != nil || opts.command != cmdModels {
		t.Errorf("parseArgs(--models) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"sync", "/tmp/catalog.json"})
	if err != nil || opts.command != cmdSync || opts.syncSource != "/tmp/catalog.json" {
		t.Errorf("parseArgs(sync path) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"sync", "--source", "https://example.test/catalog.json"})
	if err != nil || opts.command != cmdSync || opts.syncSource != "https://example.test/catalog.json" {
		t.Errorf("parseArgs(sync --source) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--sync"})
	if err != nil || opts.command != cmdSync {
		t.Errorf("parseArgs(--sync) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"resume", "sess-1"})
	if err != nil || opts.command != cmdTUI || opts.sessionID != "sess-1" {
		t.Errorf("parseArgs(resume) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--resume", "sess-2"})
	if err != nil || opts.command != cmdTUI || opts.sessionID != "sess-2" {
		t.Errorf("parseArgs(--resume) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"continue"})
	if err != nil || opts.command != cmdTUI || !opts.continueLast {
		t.Errorf("parseArgs(continue) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--continue"})
	if err != nil || opts.command != cmdTUI || !opts.continueLast {
		t.Errorf("parseArgs(--continue) = %+v, %v", opts, err)
	}

	opts, err = parseArgs([]string{"run", "fix", "the", "tests"})
	if err != nil || opts.command != cmdRun || opts.runMessage != "fix the tests" {
		t.Errorf("parseArgs(run) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"--run", "hello", "--auto"})
	if err != nil || opts.command != cmdRun || opts.runMessage != "hello" || !opts.autoApprove {
		t.Errorf("parseArgs(--run) = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"run", "--session", "sess-3", "--continue", "next"})
	if err == nil {
		t.Errorf("expected continue+session error, got %+v", opts)
	}

	opts, err = parseArgs([]string{
		"--provider", "deepseek",
		"--model", "deepseek-chat",
		"--variant", "high",
		"--base-url", "https://example.test/v1",
	})
	if err != nil {
		t.Fatalf("parseArgs flags: %v", err)
	}
	want := RuntimeOverrides{
		Provider: "deepseek",
		Model:    "deepseek-chat",
		Variant:  "high",
		BaseURL:  "https://example.test/v1",
	}
	if opts.overrides != want {
		t.Errorf("overrides = %+v, want %+v", opts.overrides, want)
	}

	bad := [][]string{
		{"--unknown"},
		{"extra"},
		{"resume"},
		{"run"},
		{"run", "--run", "one", "two"},
		{"sync", "one", "two"},
		{"resume", "one", "--continue"},
		{"sessions", "--run", "hello"},
		{"init", "--sync"},
	}
	for _, args := range bad {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) should fail", args)
		}
	}
}

func TestConfigJSONHoldsSecretsModelsVariantAndMCP(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)
	dir := filepath.Join(home, ".jokod")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	seed := `{
	  "provider": "openai",
	  "model": "gpt-4.1",
	  "variant": "medium",
	  "default_provider": "openai",
	  "default_model": "gpt-4o",
	  "providers": {
	    "openai": {
	      "base_url": "https://api.openai.com/v1",
	      "api_key_env": "OPENAI_API_KEY",
	      "api_key": "sk-from-config",
	      "protocol": "openai",
	      "default_model": "gpt-4o",
	      "models": ["gpt-4o", "gpt-4.1"],
	      "enabled": true
	    }
	  },
	  "mcp_servers": {
	    "filesystem": {
	      "command": "npx",
	      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
	      "allowed_tools": ["read_file"],
	      "safe_tools": ["read_file"]
	    }
	  },
	  "favorites": [
	    {"provider": "openai", "model": "gpt-4.1"}
	  ]
	}`
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("existing config permissions = %o, want 600", info.Mode().Perm())
	}

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.Model != "gpt-4.1" || rc.Variant != "medium" || rc.APIKey != "sk-from-config" {
		t.Errorf("resolved = %+v", rc)
	}

	cfg := readConfigJSON(t, path)
	if len(cfg.Favorites) != 1 || cfg.Favorites[0].Provider != "openai" || cfg.Favorites[0].Model != "gpt-4.1" {
		t.Errorf("favorites not preserved: %+v", cfg.Favorites)
	}
	if p := cfg.Providers["openai"]; p == nil || len(p.Models) != 0 {
		t.Errorf("legacy model list should move to the database: %+v", p)
	}
	models, err := store.ListModels("openai")
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	for _, want := range []string{"gpt-4o", "gpt-4.1"} {
		found := false
		for _, model := range models {
			if model == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("migrated model %q missing from database list", want)
		}
	}
	for _, name := range []string{"claude", "deepseek", "google", "nvidia", "opencode", "openrouter", "groq", "mistral", "xai"} {
		if _, ok := cfg.Providers[name]; !ok {
			t.Errorf("missing seeded provider %q after loading existing config", name)
		}
	}

	mcpCfg, err := LoadMCPConfig(store)
	if err != nil {
		t.Fatalf("LoadMCPConfig: %v", err)
	}
	sc, ok := mcpCfg.Servers["filesystem"]
	if !ok || sc.Command != "npx" || len(sc.Args) != 3 || len(sc.AllowedTools) != 1 || len(sc.SafeTools) != 1 {
		t.Errorf("mcp config wrong: %+v", sc)
	}
	mgr, err := NewMCPManager(store)
	if err != nil {
		t.Fatalf("NewMCPManager: %v", err)
	}
	if _, ok := mgr.config.Servers["filesystem"]; !ok {
		t.Error("MCPManager missing configured server")
	}
}

func TestMigrateLegacyMCPConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)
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

	if _, err := os.Stat(filepath.Join(dir, "config.json.migrated")); err != nil {
		t.Errorf("expected legacy backup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Errorf("expected new config.json: %v", err)
	}

	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "openai" || cfg.Provider == "" {
		t.Errorf("providers not seeded during legacy migration: %+v", cfg)
	}
	if len(cfg.Providers) < len(embeddedCatalog.Providers) {
		t.Errorf("expected default providers seeded, got %d", len(cfg.Providers))
	}

	mcpCfg, err := LoadMCPConfig(store)
	if err != nil {
		t.Fatalf("LoadMCPConfig: %v", err)
	}
	sc, ok := mcpCfg.Servers["filesystem"]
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

func TestMigrateLegacySQLiteAndDotEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)
	dir := filepath.Join(home, ".jokod")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(dir, "jokod.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	schema := `
	CREATE TABLE providers (
		name TEXT PRIMARY KEY,
		base_url TEXT NOT NULL,
		api_key_env TEXT NOT NULL,
		protocol TEXT NOT NULL DEFAULT 'openai',
		default_model TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1
	);
	CREATE TABLE models (
		provider TEXT NOT NULL,
		model_id TEXT NOT NULL,
		display_name TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (provider, model_id)
	);
	CREATE TABLE prefs (key TEXT PRIMARY KEY, value TEXT NOT NULL);
	CREATE TABLE mcp_servers (
		name TEXT PRIMARY KEY,
		command TEXT NOT NULL,
		args TEXT NOT NULL DEFAULT '[]',
		env TEXT NOT NULL DEFAULT '{}',
		allowed_tools TEXT NOT NULL DEFAULT '[]',
		safe_tools TEXT NOT NULL DEFAULT '[]',
		enabled INTEGER NOT NULL DEFAULT 1
	);
	INSERT INTO providers VALUES ('deepseek', 'https://api.deepseek.com/v1', 'DEEPSEEK_API_KEY', 'openai', 'deepseek-chat', 1);
	INSERT INTO models VALUES ('deepseek', 'deepseek-chat', 'deepseek-chat');
	INSERT INTO models VALUES ('deepseek', 'deepseek-reasoner', 'deepseek-reasoner');
	INSERT INTO prefs VALUES ('active_provider', 'deepseek');
	INSERT INTO mcp_servers VALUES ('demo', 'echo', '["hi"]', '{}', '["run"]', '["run"]', 1);
	`
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DEEPSEEK_API_KEY=sk-ds\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Provider != "deepseek" || cfg.Model != "deepseek-flash" {
		t.Errorf("active provider/model = %q %q, want deepseek/deepseek-flash", cfg.Provider, cfg.Model)
	}
	dsp := cfg.Providers["deepseek"]
	if dsp == nil || dsp.APIKey != "sk-ds" {
		t.Errorf("deepseek key not migrated: %+v", dsp)
	}
	if dsp == nil || len(dsp.Models) != 0 {
		t.Errorf("legacy models should be moved to catalog tables: %+v", dsp)
	}
	models, err := store.ListModels("deepseek")
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if !containsString(models, "deepseek-chat") || !containsString(models, "deepseek-reasoner") {
		t.Errorf("legacy models not migrated to catalog: %v", models)
	}
	if _, ok := cfg.MCPServers["demo"]; !ok {
		t.Errorf("mcp server not migrated: %+v", cfg.MCPServers)
	}

	rc, err := store.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}
	if rc.Provider.Name != "deepseek" || rc.APIKey != "sk-ds" {
		t.Errorf("resolved = %+v", rc)
	}

	if _, err := os.Stat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
		t.Errorf(".env should be moved after migration, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".env.migrated")); err != nil {
		t.Errorf("expected .env.migrated: %v", err)
	}

	db2, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	for _, table := range []string{"providers", "models", "prefs", "mcp_servers"} {
		var name string
		err := db2.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
		if err == nil {
			t.Errorf("legacy table %q should be dropped after migration", table)
		}
	}
}
