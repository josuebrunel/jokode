package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const defaultProviderName = "openai"

type Provider struct {
	Name         string
	BaseURL      string
	APIKeyEnv    string
	Protocol     string
	DefaultModel string
	Enabled      bool
}

type RuntimeConfig struct {
	Provider Provider
	BaseURL  string
	APIKey   string
	Model    string
}

type providerSeed struct {
	provider Provider
	models   []string
}

var defaultProviders = []providerSeed{
	{
		provider: Provider{
			Name:         "openai",
			BaseURL:      "https://api.openai.com/v1",
			APIKeyEnv:    "OPENAI_API_KEY",
			Protocol:     "openai",
			DefaultModel: "gpt-4o",
		},
		models: []string{"gpt-4o", "gpt-4o-mini", "gpt-4.1", "o3-mini"},
	},
	{
		provider: Provider{
			Name:         "claude",
			BaseURL:      "https://api.anthropic.com/v1",
			APIKeyEnv:    "ANTHROPIC_API_KEY",
			Protocol:     "openai",
			DefaultModel: "claude-sonnet-4-5",
		},
		models: []string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"},
	},
	{
		provider: Provider{
			Name:         "google",
			BaseURL:      "https://generativelanguage.googleapis.com/v1beta/openai",
			APIKeyEnv:    "GEMINI_API_KEY",
			Protocol:     "openai",
			DefaultModel: "gemini-2.5-pro",
		},
		models: []string{"gemini-2.5-pro", "gemini-2.5-flash"},
	},
	{
		provider: Provider{
			Name:         "deepseek",
			BaseURL:      "https://api.deepseek.com/v1",
			APIKeyEnv:    "DEEPSEEK_API_KEY",
			Protocol:     "openai",
			DefaultModel: "deepseek-chat",
		},
		models: []string{"deepseek-chat", "deepseek-reasoner"},
	},
	{
		provider: Provider{
			Name:         "opencode",
			BaseURL:      "https://opencode.ai/zen/v1",
			APIKeyEnv:    "OPENCODE_API_KEY",
			Protocol:     "openai",
			DefaultModel: "qwen3-coder",
		},
		models: []string{"qwen3-coder", "kimi-k2", "grok-code"},
	},
	{
		provider: Provider{
			Name:         "nvidia",
			BaseURL:      "https://integrate.api.nvidia.com/v1",
			APIKeyEnv:    "NVIDIA_API_KEY",
			Protocol:     "openai",
			DefaultModel: "meta/llama-3.3-70b-instruct",
		},
		models: []string{
			"meta/llama-3.3-70b-instruct",
			"deepseek-ai/deepseek-r1",
			"qwen/qwen2.5-coder-32b-instruct",
		},
	},
}

func initConfigSchema(db *sql.DB) error {
	const schema = `
	CREATE TABLE IF NOT EXISTS providers (
		name TEXT PRIMARY KEY,
		base_url TEXT NOT NULL,
		api_key_env TEXT NOT NULL,
		protocol TEXT NOT NULL DEFAULT 'openai',
		default_model TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1
	);

	CREATE TABLE IF NOT EXISTS models (
		provider TEXT NOT NULL REFERENCES providers(name) ON DELETE CASCADE,
		model_id TEXT NOT NULL,
		display_name TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (provider, model_id)
	);

	CREATE TABLE IF NOT EXISTS mcp_servers (
		name TEXT PRIMARY KEY,
		command TEXT NOT NULL,
		args TEXT NOT NULL DEFAULT '[]',
		env TEXT NOT NULL DEFAULT '{}',
		allowed_tools TEXT NOT NULL DEFAULT '[]',
		safe_tools TEXT NOT NULL DEFAULT '[]',
		enabled INTEGER NOT NULL DEFAULT 1
	);

	CREATE TABLE IF NOT EXISTS prefs (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	`
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	return seedConfig(db)
}

func seedConfig(db *sql.DB) error {
	for _, seed := range defaultProviders {
		p := seed.provider
		if _, err := db.Exec(`
			INSERT OR IGNORE INTO providers (name, base_url, api_key_env, protocol, default_model, enabled)
			VALUES (?, ?, ?, ?, ?, 1)
		`, p.Name, p.BaseURL, p.APIKeyEnv, p.Protocol, p.DefaultModel); err != nil {
			return err
		}
		for _, model := range seed.models {
			if _, err := db.Exec(`
				INSERT OR IGNORE INTO models (provider, model_id, display_name)
				VALUES (?, ?, ?)
			`, p.Name, model, model); err != nil {
				return err
			}
		}
	}
	_, err := db.Exec(`INSERT OR IGNORE INTO prefs (key, value) VALUES ('active_provider', ?)`, defaultProviderName)
	return err
}

func (s *SessionStore) GetProvider(name string) (*Provider, error) {
	row := s.db.QueryRow(`
		SELECT name, base_url, api_key_env, protocol, default_model, enabled
		FROM providers WHERE name = ?
	`, name)
	p := &Provider{}
	var enabled int
	if err := row.Scan(&p.Name, &p.BaseURL, &p.APIKeyEnv, &p.Protocol, &p.DefaultModel, &enabled); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("unknown provider: %s", name)
		}
		return nil, err
	}
	p.Enabled = enabled != 0
	return p, nil
}

func (s *SessionStore) ListProviders() ([]Provider, error) {
	rows, err := s.db.Query(`
		SELECT name, base_url, api_key_env, protocol, default_model, enabled
		FROM providers ORDER BY name
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var providers []Provider
	for rows.Next() {
		var p Provider
		var enabled int
		if err := rows.Scan(&p.Name, &p.BaseURL, &p.APIKeyEnv, &p.Protocol, &p.DefaultModel, &enabled); err != nil {
			return nil, err
		}
		p.Enabled = enabled != 0
		providers = append(providers, p)
	}
	return providers, rows.Err()
}

func (s *SessionStore) ListModels(provider string) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT model_id FROM models WHERE provider = ? ORDER BY model_id
	`, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var models []string
	for rows.Next() {
		var model string
		if err := rows.Scan(&model); err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return models, rows.Err()
}

func (s *SessionStore) GetPref(key string) (string, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM prefs WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return value, err
}

func (s *SessionStore) SetPref(key, value string) error {
	_, err := s.db.Exec(`
		INSERT INTO prefs (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, key, value)
	return err
}

func (s *SessionStore) ActiveProviderName() (string, error) {
	if name := strings.ToLower(strings.TrimSpace(os.Getenv("PROVIDER"))); name != "" {
		return name, nil
	}
	name, err := s.GetPref("active_provider")
	if err != nil {
		return "", err
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		name = defaultProviderName
	}
	return name, nil
}

func resolveAPIKey(p *Provider) string {
	if p.APIKeyEnv != "" {
		if key := os.Getenv(p.APIKeyEnv); key != "" {
			return key
		}
	}
	switch p.Name {
	case "google":
		if key := os.Getenv("GOOGLE_API_KEY"); key != "" {
			return key
		}
	}
	return ""
}

func effectiveBaseURL(p *Provider) string {
	baseURL := strings.TrimRight(p.BaseURL, "/")
	if v := strings.TrimSpace(os.Getenv("JOKOD_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if p.Name == "openai" {
		if v := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return baseURL
}

func (s *SessionStore) ResolveConfig() (*RuntimeConfig, error) {
	name, err := s.ActiveProviderName()
	if err != nil {
		return nil, err
	}
	p, err := s.GetProvider(name)
	if err != nil {
		return nil, err
	}
	if !p.Enabled {
		return nil, fmt.Errorf("provider %s is disabled", p.Name)
	}
	model := strings.TrimSpace(os.Getenv("MODEL"))
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return nil, fmt.Errorf("no model set for provider %s: set MODEL or use /model", p.Name)
	}
	key := resolveAPIKey(p)
	if key == "" {
		return nil, fmt.Errorf("missing API key for provider %s: set %s in ~/.jokod/.env", p.Name, p.APIKeyEnv)
	}
	return &RuntimeConfig{
		Provider: *p,
		BaseURL:  effectiveBaseURL(p),
		APIKey:   key,
		Model:    model,
	}, nil
}

func jokodDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".jokod"), nil
}

func loadDotEnv() {
	dir, err := jokodDir()
	if err != nil {
		return
	}
	_ = loadDotEnvFile(filepath.Join(dir, ".env"))
}

func loadDotEnvFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		val = strings.Trim(val, `"'`)
		if key == "" || val == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		os.Setenv(key, val)
	}
	return nil
}

func ensureEnvTemplate() (path string, created bool, err error) {
	dir, err := jokodDir()
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	path = filepath.Join(dir, ".env")
	if _, err := os.Stat(path); err == nil {
		return path, false, nil
	} else if !os.IsNotExist(err) {
		return "", false, err
	}
	var b strings.Builder
	b.WriteString("# jokod API keys. Uncomment and set the key for each provider you use.\n")
	for _, seed := range defaultProviders {
		fmt.Fprintf(&b, "# %s=\n", seed.provider.APIKeyEnv)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", false, err
	}
	return path, true, nil
}

func migrateLegacyMCPConfig(db *sql.DB) error {
	dir, err := jokodDir()
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var cfg MCPConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse legacy config %s: %w", path, err)
	}
	for name, sc := range cfg.Servers {
		args, _ := json.Marshal(sc.Args)
		env, _ := json.Marshal(sc.Env)
		allowed, _ := json.Marshal(sc.AllowedTools)
		safe, _ := json.Marshal(sc.SafeTools)
		if _, err := db.Exec(`
			INSERT OR IGNORE INTO mcp_servers (name, command, args, env, allowed_tools, safe_tools, enabled)
			VALUES (?, ?, ?, ?, ?, ?, 1)
		`, name, sc.Command, string(args), string(env), string(allowed), string(safe)); err != nil {
			return err
		}
	}
	migrated := path + ".migrated"
	if err := os.Rename(path, migrated); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
