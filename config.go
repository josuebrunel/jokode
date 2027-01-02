package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/permissions"
)

const defaultProviderName = "openai"

type Provider struct {
	Name         string   `json:"-"`
	BaseURL      string   `json:"base_url"`
	APIKeyEnv    string   `json:"api_key_env"`
	APIKey       string   `json:"api_key"`
	Protocol     string   `json:"protocol"`
	DefaultModel string   `json:"default_model"`
	Models       []string `json:"models,omitempty"`
	Enabled      bool     `json:"enabled"`
	enabledSet   bool
}

func (p *Provider) UnmarshalJSON(data []byte) error {
	var raw struct {
		BaseURL      string   `json:"base_url"`
		APIKeyEnv    string   `json:"api_key_env"`
		APIKey       string   `json:"api_key"`
		Protocol     string   `json:"protocol"`
		DefaultModel string   `json:"default_model"`
		Models       []string `json:"models"`
		Enabled      *bool    `json:"enabled"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.BaseURL = raw.BaseURL
	p.APIKeyEnv = raw.APIKeyEnv
	p.APIKey = raw.APIKey
	p.Protocol = raw.Protocol
	p.DefaultModel = raw.DefaultModel
	p.Models = raw.Models
	if raw.Enabled != nil {
		p.Enabled = *raw.Enabled
		p.enabledSet = true
	}
	return nil
}

type ModelInfo struct {
	ID   string
	Name string
}

type FavoriteModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type Config struct {
	Provider              string                     `json:"provider"`
	Model                 string                     `json:"model"`
	Variant               string                     `json:"variant"`
	DefaultProvider       string                     `json:"default_provider"`
	DefaultModel          string                     `json:"default_model"`
	Providers             map[string]*Provider       `json:"providers"`
	MCPServers            map[string]MCPServerConfig `json:"mcp_servers"`
	Permissions           map[string]string          `json:"permissions,omitempty"`
	Favorites             []FavoriteModel            `json:"favorites"`
	DefaultAgentsMD       string                     `json:"default_agents_md"`
	Debug                 bool                       `json:"debug,omitempty"`
	LogFile               string                     `json:"log_file,omitempty"`
	RequestTimeout        string                     `json:"request_timeout,omitempty"`
	TurnTimeout           string                     `json:"turn_timeout,omitempty"`
	BashTimeout           string                     `json:"bash_timeout,omitempty"`
	MaxRetries            *int                       `json:"max_retries,omitempty"`
	ContextLimit          int                        `json:"context_limit,omitempty"`
	OutputLimit           int                        `json:"output_limit,omitempty"`
	TokenBudget           int                        `json:"token_budget,omitempty"`
	CostBudget            float64                    `json:"cost_budget,omitempty"`
	CompactionThreshold   int                        `json:"compaction_threshold,omitempty"`
	MaxTurns              int                        `json:"max_turns,omitempty"`
	DangerousBashPatterns []string                   `json:"dangerous_bash_patterns,omitempty"`
	DangerousBashAction   string                     `json:"dangerous_bash_action,omitempty"`
}

type RuntimeConfig struct {
	Provider              Provider
	BaseURL               string
	APIKey                string
	Model                 string
	Variant               string
	Debug                 bool
	LogFile               string
	RequestTimeout        time.Duration
	TurnTimeout           time.Duration
	BashTimeout           time.Duration
	MaxRetries            int
	ContextLimit          int
	OutputLimit           int
	ContextLocked         bool
	OutputLocked          bool
	Pricing               ModelPricing
	TokenBudget           int
	CostBudget            float64
	CompactionThreshold   int
	MaxTurns              int
	DangerousBashPatterns []string
	DangerousBashAction   string
}

type RuntimeOverrides struct {
	Provider            string
	Model               string
	Variant             string
	BaseURL             string
	ContextLimit        int
	OutputLimit         int
	TokenBudget         int
	CostBudget          float64
	BashTimeout         time.Duration
	CompactionThreshold int
}

func jokodDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".jokod"), nil
}

func configFilePath() (string, error) {
	dir, err := jokodDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.json"), nil
}

func cloneProvider(p Provider) *Provider {
	cp := p
	cp.Models = append([]string(nil), p.Models...)
	return &cp
}

func cloneConfig(cfg *Config) *Config {
	if cfg == nil {
		return &Config{Providers: map[string]*Provider{}, MCPServers: map[string]MCPServerConfig{}}
	}
	cp := *cfg
	cp.Providers = make(map[string]*Provider, len(cfg.Providers))
	for name, p := range cfg.Providers {
		if p == nil {
			continue
		}
		np := cloneProvider(*p)
		if np.Name == "" {
			np.Name = name
		}
		cp.Providers[name] = np
	}
	cp.MCPServers = make(map[string]MCPServerConfig, len(cfg.MCPServers))
	for name, sc := range cfg.MCPServers {
		ns := sc
		ns.Args = append([]string(nil), sc.Args...)
		ns.AllowedTools = append([]string(nil), sc.AllowedTools...)
		ns.SafeTools = append([]string(nil), sc.SafeTools...)
		if sc.Env != nil {
			ns.Env = make(map[string]string, len(sc.Env))
			for k, v := range sc.Env {
				ns.Env[k] = v
			}
		}
		cp.MCPServers[name] = ns
	}
	cp.Permissions = make(map[string]string, len(cfg.Permissions))
	for k, v := range cfg.Permissions {
		cp.Permissions[k] = v
	}
	cp.Favorites = append([]FavoriteModel(nil), cfg.Favorites...)
	cp.DangerousBashPatterns = append([]string(nil), cfg.DangerousBashPatterns...)
	return &cp
}

func saveConfigTo(path string, cfg *Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Chmod(path, 0o600)
}

func isLegacyMCPConfig(data []byte) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return false
	}
	if _, ok := raw["servers"]; !ok {
		return false
	}
	for _, key := range []string{
		"providers", "provider", "model", "variant",
		"default_provider", "default_model", "mcp_servers", "favorites",
	} {
		if _, ok := raw[key]; ok {
			return false
		}
	}
	return true
}

func importConfigToCatalog(db *sql.DB, cfg *Config) (bool, error) {
	changed := false
	for name, p := range cfg.Providers {
		if p == nil {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		if p.Name != name {
			p.Name = name
			changed = true
		}
		if err := insertCatalogProvider(db, p, "custom"); err != nil {
			return changed, err
		}
		for _, model := range p.Models {
			model = strings.TrimSpace(model)
			if model == "" {
				continue
			}
			if err := insertCustomModel(db, name, model); err != nil {
				return changed, err
			}
		}
		if len(p.Models) > 0 {
			p.Models = nil
			changed = true
		}
	}
	if cfg.Provider != "" && cfg.Model != "" {
		if err := insertCustomModel(db, cfg.Provider, cfg.Model); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

func seedDefaults(cfg *Config, db *sql.DB) (bool, error) {
	changed := false
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]*Provider)
		changed = true
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = make(map[string]MCPServerConfig)
		changed = true
	}
	if cfg.Favorites == nil {
		cfg.Favorites = []FavoriteModel{}
		changed = true
	}
	if cfg.Permissions == nil {
		cfg.Permissions = make(map[string]string)
	} else if permissions.NormalizeMap(cfg.Permissions) {
		changed = true
	}
	imported, err := importConfigToCatalog(db, cfg)
	if err != nil {
		return false, err
	}
	if imported {
		changed = true
	}
	providers, err := catalogProviders(db)
	if err != nil {
		return false, err
	}
	for _, d := range providers {
		p, ok := cfg.Providers[d.ID]
		if !ok || p == nil {
			cfg.Providers[d.ID] = &Provider{
				Name:         d.ID,
				BaseURL:      d.BaseURL,
				APIKeyEnv:    d.APIKeyEnv,
				Protocol:     d.Protocol,
				DefaultModel: d.DefaultModel,
				Enabled:      d.Enabled,
				enabledSet:   true,
			}
			changed = true
			continue
		}
		if p.Name != d.ID {
			p.Name = d.ID
			changed = true
		}
		// Built-in provider metadata lives in the catalog. Keep the user's
		// API key and enabled preference in config.json.
		if d.Source == "builtin" {
			if p.BaseURL != d.BaseURL && d.BaseURL != "" {
				p.BaseURL = d.BaseURL
				changed = true
			}
			if p.APIKeyEnv != d.APIKeyEnv && d.APIKeyEnv != "" {
				p.APIKeyEnv = d.APIKeyEnv
				changed = true
			}
			if p.Protocol != d.Protocol && d.Protocol != "" {
				p.Protocol = d.Protocol
				changed = true
			}
			if p.DefaultModel != d.DefaultModel && d.DefaultModel != "" {
				p.DefaultModel = d.DefaultModel
				changed = true
			}
		} else {
			if p.BaseURL == "" {
				p.BaseURL = d.BaseURL
				changed = true
			}
			if p.APIKeyEnv == "" {
				p.APIKeyEnv = d.APIKeyEnv
				changed = true
			}
			if p.Protocol == "" {
				p.Protocol = d.Protocol
				changed = true
			}
			if p.DefaultModel == "" {
				p.DefaultModel = d.DefaultModel
				changed = true
			}
		}
		if !p.enabledSet {
			p.Enabled = d.Enabled
			p.enabledSet = true
			changed = true
		}
	}
	for name, p := range cfg.Providers {
		if p == nil {
			continue
		}
		if p.Name != name {
			p.Name = name
			changed = true
		}
	}
	if cfg.DefaultProvider == "" {
		cfg.DefaultProvider = defaultProviderName
		changed = true
	}
	if cfg.Provider == "" {
		cfg.Provider = strings.ToLower(strings.TrimSpace(cfg.DefaultProvider))
		if _, ok := cfg.Providers[cfg.Provider]; !ok {
			cfg.Provider = defaultProviderName
		}
		changed = true
	}
	if p, ok := cfg.Providers[cfg.Provider]; ok && p != nil {
		if cfg.Model == "" {
			cfg.Model = p.DefaultModel
			changed = true
		}
		if cfg.DefaultModel == "" {
			cfg.DefaultModel = cfg.Model
			changed = true
		}
	}
	return changed, nil
}

func migrateLegacyMCPConfig(path string, data []byte) (*Config, error) {
	var old MCPConfig
	if err := json.Unmarshal(data, &old); err != nil {
		return nil, fmt.Errorf("parse legacy config %s: %w", path, err)
	}
	cfg := &Config{
		Providers:   make(map[string]*Provider),
		MCPServers:  make(map[string]MCPServerConfig),
		Permissions: make(map[string]string),
		Favorites:   []FavoriteModel{},
	}
	for name, sc := range old.Servers {
		cfg.MCPServers[name] = sc
	}
	if err := os.Rename(path, path+".migrated"); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return cfg, nil
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var got string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&got)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// importLegacySQLiteConfig copies the old SQLite config tables into cfg. It
// only fills missing values so a newer config.json always wins.
func importLegacySQLiteConfig(cfg *Config, db *sql.DB) (imported, hadTables bool, err error) {
	if db == nil {
		return false, false, nil
	}
	for _, name := range []string{"providers", "models", "prefs", "mcp_servers"} {
		ok, err := tableExists(db, name)
		if err != nil {
			return false, false, err
		}
		if ok {
			hadTables = true
		}
	}
	if !hadTables {
		return false, false, nil
	}
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]*Provider)
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = make(map[string]MCPServerConfig)
	}

	if ok, _ := tableExists(db, "providers"); ok {
		rows, err := db.Query(`
			SELECT name, base_url, api_key_env, protocol, default_model, enabled
			FROM providers
		`)
		if err != nil {
			return false, hadTables, err
		}
		for rows.Next() {
			var p Provider
			var enabled int
			if err := rows.Scan(&p.Name, &p.BaseURL, &p.APIKeyEnv, &p.Protocol, &p.DefaultModel, &enabled); err != nil {
				rows.Close()
				return false, hadTables, err
			}
			p.Enabled = enabled != 0
			if _, exists := cfg.Providers[p.Name]; !exists {
				cp := p
				cfg.Providers[p.Name] = &cp
				imported = true
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, hadTables, err
		}
	}

	if ok, _ := tableExists(db, "models"); ok {
		rows, err := db.Query(`SELECT provider, model_id FROM models ORDER BY provider, model_id`)
		if err != nil {
			return false, hadTables, err
		}
		for rows.Next() {
			var providerName, model string
			if err := rows.Scan(&providerName, &model); err != nil {
				rows.Close()
				return false, hadTables, err
			}
			p, ok := cfg.Providers[providerName]
			if ok && p != nil && !containsString(p.Models, model) {
				p.Models = append(p.Models, model)
				imported = true
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, hadTables, err
		}
	}

	if ok, _ := tableExists(db, "prefs"); ok {
		var active string
		err := db.QueryRow(`SELECT value FROM prefs WHERE key = 'active_provider'`).Scan(&active)
		if err == nil && strings.TrimSpace(active) != "" && cfg.Provider == "" {
			cfg.Provider = strings.ToLower(strings.TrimSpace(active))
			imported = true
		} else if err != nil && err != sql.ErrNoRows {
			return false, hadTables, err
		}
	}

	if ok, _ := tableExists(db, "mcp_servers"); ok {
		rows, err := db.Query(`
			SELECT name, command, args, env, allowed_tools, safe_tools
			FROM mcp_servers WHERE enabled = 1
		`)
		if err != nil {
			return false, hadTables, err
		}
		for rows.Next() {
			var name, command, argsJSON, envJSON, allowedJSON, safeJSON string
			if err := rows.Scan(&name, &command, &argsJSON, &envJSON, &allowedJSON, &safeJSON); err != nil {
				rows.Close()
				return false, hadTables, err
			}
			if _, exists := cfg.MCPServers[name]; exists {
				continue
			}
			sc := MCPServerConfig{Command: command}
			_ = json.Unmarshal([]byte(argsJSON), &sc.Args)
			_ = json.Unmarshal([]byte(envJSON), &sc.Env)
			_ = json.Unmarshal([]byte(allowedJSON), &sc.AllowedTools)
			_ = json.Unmarshal([]byte(safeJSON), &sc.SafeTools)
			cfg.MCPServers[name] = sc
			imported = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, hadTables, err
		}
	}
	return imported, hadTables, nil
}

func dropLegacyConfigTables(db *sql.DB) error {
	if db == nil {
		return nil
	}
	for _, name := range []string{"mcp_servers", "models", "prefs", "providers"} {
		if _, err := db.Exec(`DROP TABLE IF EXISTS ` + name); err != nil {
			return err
		}
	}
	return nil
}

func parseDotEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	values := make(map[string]string)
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
		values[key] = val
	}
	return values, nil
}

func applyDotEnvSecrets(cfg *Config, values map[string]string) bool {
	if len(values) == 0 {
		return false
	}
	imported := false
	for _, p := range cfg.Providers {
		if p == nil || p.APIKey != "" {
			continue
		}
		if p.APIKeyEnv != "" {
			if v := values[p.APIKeyEnv]; v != "" {
				p.APIKey = v
				imported = true
				continue
			}
		}
		if p.Name == "google" {
			if v := values["GOOGLE_API_KEY"]; v != "" {
				p.APIKey = v
				imported = true
			}
		}
	}
	return imported
}

func loadConfig(db *sql.DB) (*Config, bool, error) {
	path, err := configFilePath()
	if err != nil {
		return nil, false, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}

	created := false
	cfg := &Config{
		Providers:   make(map[string]*Provider),
		MCPServers:  make(map[string]MCPServerConfig),
		Permissions: make(map[string]string),
		Favorites:   []FavoriteModel{},
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if isLegacyMCPConfig(data) {
			cfg, err = migrateLegacyMCPConfig(path, data)
			if err != nil {
				return nil, false, err
			}
			created = true
		} else {
			if err := json.Unmarshal(data, cfg); err != nil {
				return nil, false, fmt.Errorf("parse config %s: %w", path, err)
			}
		}
	case os.IsNotExist(err):
		created = true
	default:
		return nil, false, err
	}

	dirty := created
	sqlImported, hadSQLTables, err := importLegacySQLiteConfig(cfg, db)
	if err != nil {
		return nil, false, err
	}
	if sqlImported {
		dirty = true
	}
	seeded, err := seedDefaults(cfg, db)
	if err != nil {
		return nil, false, err
	}
	if seeded {
		dirty = true
	}

	dotEnvPath := filepath.Join(dir, ".env")
	dotValues, err := parseDotEnvFile(dotEnvPath)
	if err != nil {
		return nil, false, err
	}
	dotImported := applyDotEnvSecrets(cfg, dotValues)
	if dotImported {
		dirty = true
	}

	if dirty {
		if err := saveConfigTo(path, cfg); err != nil {
			return nil, false, err
		}
	} else if err := os.Chmod(path, 0o600); err != nil {
		return nil, false, err
	}
	if hadSQLTables {
		if err := dropLegacyConfigTables(db); err != nil {
			return nil, false, err
		}
	}
	if dotImported && fileExists(dotEnvPath) {
		if err := os.Rename(dotEnvPath, dotEnvPath+".migrated"); err != nil && !os.IsNotExist(err) {
			return nil, false, err
		}
	}
	return cfg, created, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ---------------------------------------------------------------- store API

func (s *SessionStore) ConfigPath() string {
	return s.cfgPath
}

func (s *SessionStore) DefaultAgentsMD() string {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.cfg == nil {
		return ""
	}
	return s.cfg.DefaultAgentsMD
}

func (s *SessionStore) GetProvider(name string) (*Provider, error) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	name = strings.ToLower(strings.TrimSpace(name))
	if s.cfg == nil {
		return nil, fmt.Errorf("config not loaded")
	}
	p, ok := s.cfg.Providers[name]
	if !ok || p == nil {
		return nil, fmt.Errorf("unknown provider: %s", name)
	}
	cp := cloneProvider(*p)
	cp.Name = name
	return cp, nil
}

func (s *SessionStore) ListProviders() ([]Provider, error) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.cfg == nil {
		return nil, fmt.Errorf("config not loaded")
	}
	names := make([]string, 0, len(s.cfg.Providers))
	for name := range s.cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	providers := make([]Provider, 0, len(names))
	for _, name := range names {
		p := s.cfg.Providers[name]
		if p == nil {
			continue
		}
		cp := cloneProvider(*p)
		cp.Name = name
		providers = append(providers, *cp)
	}
	return providers, nil
}

func (s *SessionStore) ListModels(providerName string) ([]string, error) {
	if _, err := s.GetProvider(providerName); err != nil {
		return nil, err
	}
	return catalogModelIDs(s.db, providerName)
}

// ListModelInfo returns model IDs with their catalog display names.
func (s *SessionStore) ListModelInfo(providerName string) ([]ModelInfo, error) {
	if _, err := s.GetProvider(providerName); err != nil {
		return nil, err
	}
	return catalogModelInfos(s.db, providerName)
}

// ModelDisplayName returns the catalog display name for a model, or an empty
// string when the catalog has no entry for it.
func (s *SessionStore) ModelDisplayName(providerName, model string) string {
	if s.db == nil {
		return ""
	}
	var name string
	err := s.db.QueryRow(`
		SELECT name FROM catalog_models
		WHERE provider = ? AND model_id = ?
	`, strings.ToLower(strings.TrimSpace(providerName)), strings.TrimSpace(model)).Scan(&name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}

func (s *SessionStore) ActiveProviderName() (string, error) {
	s.cfgMu.Lock()
	name := ""
	if s.cfg != nil {
		name = strings.ToLower(strings.TrimSpace(s.cfg.Provider))
		if name == "" {
			name = strings.ToLower(strings.TrimSpace(s.cfg.DefaultProvider))
		}
	}
	s.cfgMu.Unlock()
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(os.Getenv("PROVIDER")))
	}
	if name == "" {
		name = defaultProviderName
	}
	return name, nil
}

func (s *SessionStore) SetActiveProvider(name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	p, ok := s.cfg.Providers[name]
	if !ok || p == nil {
		return fmt.Errorf("unknown provider: %s", name)
	}
	if !p.Enabled {
		return fmt.Errorf("provider %s is disabled", name)
	}
	prevProvider, prevModel := s.cfg.Provider, s.cfg.Model
	s.cfg.Provider = name
	model := p.DefaultModel
	if model == "" {
		model = s.cfg.DefaultModel
	}
	s.cfg.Model = model
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		s.cfg.Provider, s.cfg.Model = prevProvider, prevModel
		return err
	}
	return nil
}

func (s *SessionStore) SetModel(model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return fmt.Errorf("model cannot be empty")
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	prev := s.cfg.Model
	s.cfg.Model = model
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		s.cfg.Model = prev
		return err
	}
	return nil
}

func (s *SessionStore) SelectModel(providerName, model string) error {
	providerName = strings.ToLower(strings.TrimSpace(providerName))
	model = strings.TrimSpace(model)
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	p, ok := s.cfg.Providers[providerName]
	if !ok || p == nil {
		return fmt.Errorf("unknown provider: %s", providerName)
	}
	if !p.Enabled {
		return fmt.Errorf("provider %s is disabled", providerName)
	}
	if model == "" {
		model = p.DefaultModel
	}
	if model == "" {
		return fmt.Errorf("no model set for provider %s", providerName)
	}
	prevProvider, prevModel := s.cfg.Provider, s.cfg.Model
	s.cfg.Provider, s.cfg.Model = providerName, model
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		s.cfg.Provider, s.cfg.Model = prevProvider, prevModel
		return err
	}
	return nil
}

func (s *SessionStore) FavoriteModels() []FavoriteModel {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.cfg == nil {
		return nil
	}
	return append([]FavoriteModel(nil), s.cfg.Favorites...)
}

func (s *SessionStore) ToggleFavorite(providerName, model string) (bool, error) {
	providerName = strings.ToLower(strings.TrimSpace(providerName))
	model = strings.TrimSpace(model)
	if providerName == "" || model == "" {
		return false, fmt.Errorf("favorite requires provider and model")
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	prev := append([]FavoriteModel(nil), s.cfg.Favorites...)
	idx := -1
	for i, fav := range s.cfg.Favorites {
		if fav.Provider == providerName && fav.Model == model {
			idx = i
			break
		}
	}
	favorite := false
	if idx >= 0 {
		s.cfg.Favorites = append(s.cfg.Favorites[:idx], s.cfg.Favorites[idx+1:]...)
	} else {
		s.cfg.Favorites = append(s.cfg.Favorites, FavoriteModel{Provider: providerName, Model: model})
		favorite = true
	}
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		s.cfg.Favorites = prev
		return false, err
	}
	return favorite, nil
}

func (s *SessionStore) SetProviderAPIKey(providerName, key string) error {
	providerName = strings.ToLower(strings.TrimSpace(providerName))
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("API key cannot be empty")
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	p, ok := s.cfg.Providers[providerName]
	if !ok || p == nil {
		return fmt.Errorf("unknown provider: %s", providerName)
	}
	prev := p.APIKey
	p.APIKey = key
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		p.APIKey = prev
		return err
	}
	return nil
}

func (s *SessionStore) SetVariant(variant string) error {
	variant = strings.TrimSpace(variant)
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	prev := s.cfg.Variant
	s.cfg.Variant = variant
	if err := saveConfigTo(s.cfgPath, s.cfg); err != nil {
		s.cfg.Variant = prev
		return err
	}
	return nil
}

func resolveAPIKey(p *Provider) string {
	if p.APIKey != "" {
		return p.APIKey
	}
	if p.APIKeyEnv != "" {
		if key := os.Getenv(p.APIKeyEnv); key != "" {
			return key
		}
	}
	if p.Name == "google" {
		if key := os.Getenv("GOOGLE_API_KEY"); key != "" {
			return key
		}
	}
	return ""
}

func effectiveBaseURL(p *Provider, override string) string {
	if v := strings.TrimSpace(override); v != "" {
		return strings.TrimRight(v, "/")
	}
	if baseURL := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/"); baseURL != "" {
		return baseURL
	}
	if v := strings.TrimSpace(os.Getenv("JOKOD_BASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	if p.Name == "openai" {
		if v := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return ""
}

func (s *SessionStore) ResolveConfig() (*RuntimeConfig, error) {
	return s.ResolveConfigWithOverrides(RuntimeOverrides{})
}

func (s *SessionStore) ResolveConfigWithOverrides(overrides RuntimeOverrides) (*RuntimeConfig, error) {
	s.cfgMu.Lock()
	cfg := cloneConfig(s.cfg)
	s.cfgMu.Unlock()

	name := strings.ToLower(strings.TrimSpace(overrides.Provider))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(cfg.Provider))
	}
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(cfg.DefaultProvider))
	}
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(os.Getenv("PROVIDER")))
	}
	if name == "" {
		name = defaultProviderName
	}
	p, ok := cfg.Providers[name]
	if !ok || p == nil {
		return nil, fmt.Errorf("unknown provider: %s", name)
	}
	p.Name = name
	if !p.Enabled {
		return nil, fmt.Errorf("provider %s is disabled", p.Name)
	}
	model := strings.TrimSpace(overrides.Model)
	if model == "" {
		if name == strings.ToLower(strings.TrimSpace(cfg.Provider)) && cfg.Model != "" {
			model = cfg.Model
		} else if p.DefaultModel != "" {
			model = p.DefaultModel
		} else {
			model = cfg.DefaultModel
		}
	}
	if model == "" {
		model = strings.TrimSpace(os.Getenv("MODEL"))
	}
	if model == "" {
		return nil, fmt.Errorf("no model set for provider %s: set model in ~/.jokod/config.json, use --model, or /models", p.Name)
	}
	key := resolveAPIKey(p)
	if key == "" {
		return nil, fmt.Errorf("missing API key for provider %s: set providers.%s.api_key in ~/.jokod/config.json or %s", p.Name, p.Name, p.APIKeyEnv)
	}
	variant := strings.TrimSpace(overrides.Variant)
	if variant == "" {
		variant = strings.TrimSpace(cfg.Variant)
	}
	if variant == "" {
		variant = strings.TrimSpace(os.Getenv("VARIANT"))
	}
	if variant == "" {
		variant = strings.TrimSpace(os.Getenv("EFFORT"))
	}
	requestTimeout := defaultRequestTimeout
	if raw := firstNonEmpty(strings.TrimSpace(cfg.RequestTimeout), strings.TrimSpace(os.Getenv("JOKOD_REQUEST_TIMEOUT"))); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			return nil, fmt.Errorf("invalid request_timeout %q: use a Go duration such as 30s or 2m", raw)
		}
		requestTimeout = d
	}
	turnTimeout := defaultTurnTimeout
	if raw := firstNonEmpty(strings.TrimSpace(cfg.TurnTimeout), strings.TrimSpace(os.Getenv("JOKOD_TURN_TIMEOUT"))); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			return nil, fmt.Errorf("invalid turn_timeout %q: use a Go duration such as 5m", raw)
		}
		turnTimeout = d
	}
	bashTimeout := defaultBashTimeout
	if raw := firstNonEmpty(strings.TrimSpace(cfg.BashTimeout), strings.TrimSpace(os.Getenv("JOKOD_BASH_TIMEOUT"))); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("invalid bash_timeout %q: use a positive Go duration such as 2m", raw)
		}
		bashTimeout = d
	}
	if overrides.BashTimeout < 0 {
		return nil, fmt.Errorf("invalid bash-timeout: must be positive")
	}
	if overrides.BashTimeout > 0 {
		bashTimeout = overrides.BashTimeout
	}
	maxRetries := defaultMaxRetries
	if cfg.MaxRetries != nil {
		if *cfg.MaxRetries < 0 {
			return nil, fmt.Errorf("invalid max_retries %d: must be zero or positive", *cfg.MaxRetries)
		}
		maxRetries = *cfg.MaxRetries
	} else if raw := strings.TrimSpace(os.Getenv("JOKOD_MAX_RETRIES")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid JOKOD_MAX_RETRIES %q: must be zero or positive", raw)
		}
		maxRetries = n
	}
	if cfg.ContextLimit < 0 {
		return nil, fmt.Errorf("invalid context_limit %d: must be positive", cfg.ContextLimit)
	}
	if cfg.OutputLimit < 0 {
		return nil, fmt.Errorf("invalid output_limit %d: must be positive", cfg.OutputLimit)
	}
	if cfg.TokenBudget < 0 {
		return nil, fmt.Errorf("invalid token_budget %d: must be positive", cfg.TokenBudget)
	}
	if cfg.CostBudget < 0 {
		return nil, fmt.Errorf("invalid cost_budget %v: must be positive", cfg.CostBudget)
	}
	if overrides.ContextLimit < 0 || overrides.OutputLimit < 0 || overrides.TokenBudget < 0 || overrides.CostBudget < 0 {
		return nil, fmt.Errorf("limit and budget overrides must be positive")
	}
	if cfg.MaxTurns < 0 {
		return nil, fmt.Errorf("invalid max_turns %d: must be positive", cfg.MaxTurns)
	}
	maxTurns := defaultMaxTurns
	if cfg.MaxTurns > 0 {
		maxTurns = cfg.MaxTurns
	} else if raw := strings.TrimSpace(os.Getenv("JOKOD_MAX_TURNS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid JOKOD_MAX_TURNS %q: must be positive", raw)
		}
		maxTurns = n
	}
	if cfg.CompactionThreshold < 0 || cfg.CompactionThreshold > 100 {
		return nil, fmt.Errorf("invalid compaction_threshold %d: use 1-100", cfg.CompactionThreshold)
	}
	compactionThreshold := defaultCompactionThreshold
	if cfg.CompactionThreshold > 0 {
		compactionThreshold = cfg.CompactionThreshold
	} else if raw := strings.TrimSpace(os.Getenv("JOKOD_COMPACTION_THRESHOLD")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 100 {
			return nil, fmt.Errorf("invalid JOKOD_COMPACTION_THRESHOLD %q: use 1-100", raw)
		}
		compactionThreshold = n
	}
	if overrides.CompactionThreshold < 0 || overrides.CompactionThreshold > 100 {
		return nil, fmt.Errorf("invalid compact-threshold: use 1-100")
	}
	if overrides.CompactionThreshold > 0 {
		compactionThreshold = overrides.CompactionThreshold
	}
	dangerousBashAction := strings.ToLower(strings.TrimSpace(cfg.DangerousBashAction))
	if dangerousBashAction == "" {
		dangerousBashAction = bashGuardAsk
	}
	if dangerousBashAction != bashGuardAsk && dangerousBashAction != bashGuardDeny && dangerousBashAction != bashGuardOff {
		return nil, fmt.Errorf("invalid dangerous_bash_action %q: use ask, deny, or off", cfg.DangerousBashAction)
	}
	dangerousBashPatterns := make([]string, 0, len(cfg.DangerousBashPatterns))
	for _, raw := range cfg.DangerousBashPatterns {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, err := regexp.Compile("(?i)" + raw); err != nil {
			return nil, fmt.Errorf("invalid dangerous_bash_pattern %q: %w", raw, err)
		}
		dangerousBashPatterns = append(dangerousBashPatterns, raw)
	}

	var spec *ModelSpec
	if found, ok, specErr := catalogModelSpec(s.db, p.Name, model); specErr != nil {
		return nil, specErr
	} else if ok {
		spec = found
	}

	contextLimit := defaultContextLimit
	contextLocked := false
	if spec != nil && spec.ContextLimit > 0 {
		contextLimit = spec.ContextLimit
	}
	if cfg.ContextLimit > 0 {
		contextLimit = cfg.ContextLimit
		contextLocked = true
	}
	if raw := strings.TrimSpace(os.Getenv("CONTEXT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			contextLimit = n
			contextLocked = true
		}
	}
	if overrides.ContextLimit > 0 {
		contextLimit = overrides.ContextLimit
		contextLocked = true
	}

	outputLimit := 0
	outputLocked := false
	if spec != nil && spec.OutputLimit > 0 {
		outputLimit = spec.OutputLimit
	}
	if cfg.OutputLimit > 0 {
		outputLimit = cfg.OutputLimit
		outputLocked = true
	}
	if raw := strings.TrimSpace(os.Getenv("JOKOD_OUTPUT_LIMIT")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("invalid JOKOD_OUTPUT_LIMIT %q: must be zero or positive", raw)
		}
		if n > 0 {
			outputLimit = n
			outputLocked = true
		}
	}
	if overrides.OutputLimit > 0 {
		outputLimit = overrides.OutputLimit
		outputLocked = true
	}

	tokenBudget := cfg.TokenBudget
	if tokenBudget == 0 {
		if raw := strings.TrimSpace(os.Getenv("JOKOD_TOKEN_BUDGET")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid JOKOD_TOKEN_BUDGET %q: must be zero or positive", raw)
			}
			tokenBudget = n
		}
	}
	if overrides.TokenBudget > 0 {
		tokenBudget = overrides.TokenBudget
	}

	costBudget := cfg.CostBudget
	if costBudget == 0 {
		if raw := strings.TrimSpace(os.Getenv("JOKOD_COST_BUDGET")); raw != "" {
			cost, err := strconv.ParseFloat(raw, 64)
			if err != nil || cost < 0 {
				return nil, fmt.Errorf("invalid JOKOD_COST_BUDGET %q: must be zero or positive", raw)
			}
			costBudget = cost
		}
	}
	if overrides.CostBudget > 0 {
		costBudget = overrides.CostBudget
	}

	pricing := ModelPricing{}
	if spec != nil {
		pricing = spec.Pricing
	}
	return &RuntimeConfig{
		Provider:              *p,
		BaseURL:               effectiveBaseURL(p, overrides.BaseURL),
		APIKey:                key,
		Model:                 model,
		Variant:               variant,
		Debug:                 cfg.Debug,
		LogFile:               cfg.LogFile,
		RequestTimeout:        requestTimeout,
		TurnTimeout:           turnTimeout,
		BashTimeout:           bashTimeout,
		MaxRetries:            maxRetries,
		ContextLimit:          contextLimit,
		OutputLimit:           outputLimit,
		ContextLocked:         contextLocked,
		OutputLocked:          outputLocked,
		Pricing:               pricing,
		TokenBudget:           tokenBudget,
		CostBudget:            costBudget,
		CompactionThreshold:   compactionThreshold,
		MaxTurns:              maxTurns,
		DangerousBashPatterns: dangerousBashPatterns,
		DangerousBashAction:   dangerousBashAction,
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
