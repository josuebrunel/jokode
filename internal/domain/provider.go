package domain

import (
	"encoding/json"
	"os"
	"strings"
	"time"
)

// DefaultProviderName is used when no provider is configured.
const DefaultProviderName = "openai"

type Provider struct {
	Name         string   `json:"-"`
	BaseURL      string   `json:"base_url"`
	APIKeyEnv    string   `json:"api_key_env"`
	APIKey       string   `json:"api_key"`
	Protocol     string   `json:"protocol"`
	DefaultModel string   `json:"default_model"`
	Models       []string `json:"models,omitempty"`
	Enabled      bool     `json:"enabled"`
	EnabledSet   bool     `json:"-"`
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
		p.EnabledSet = true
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

// Runtime defaults shared by config resolution, the agent and the UI.
const (
	DefaultRequestTimeout      = 2 * time.Minute
	DefaultTurnTimeout         = 10 * time.Minute
	DefaultBashTimeout         = 2 * time.Minute
	DefaultMaxRetries          = 3
	DefaultRetryBase           = 500 * time.Millisecond
	DefaultMaxTurns            = 25
	DefaultCompactionThreshold = 70
)

// ProviderLabel returns the display name for a provider id.
func ProviderLabel(name string) string {
	switch name {
	case "openai":
		return "OpenAI"
	case "claude":
		return "Anthropic"
	case "google":
		return "Google"
	case "deepseek":
		return "DeepSeek"
	case "opencode":
		return "OpenCode"
	case "nvidia":
		return "NVIDIA"
	case "openrouter":
		return "OpenRouter"
	default:
		return name
	}
}

func ResolveAPIKey(p *Provider) string {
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

func EffectiveBaseURL(p *Provider, override string) string {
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
