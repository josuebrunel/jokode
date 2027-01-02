package ui

import "github.com/josuebrunel/jokod/internal/domain"

// Store is the persistence port the TUI uses for providers, sessions,
// permissions and MCP configuration.
type Store interface {
	ListProviders() ([]domain.Provider, error)
	GetProvider(name string) (*domain.Provider, error)
	ActiveProviderName() (string, error)
	SetActiveProvider(name string) error
	SetVariant(variant string) error
	ModelSpec(providerName, model string) (*domain.ModelSpec, bool)
	ModelDisplayName(providerName, model string) string
	ConfigPath() string
	ListModelInfo(providerName string) ([]domain.ModelInfo, error)
	FavoriteModels() []domain.FavoriteModel
	ToggleFavorite(providerName, model string) (bool, error)
	SelectModel(providerName, model string) error
	SetProviderAPIKey(providerName, key string) error
	SetPermissionRule(tool, target, action string) error
	ListSessions(limit int) ([]domain.SessionSummary, error)
	LoadSession(id string) (*domain.Session, error)
	DeleteSession(id string) error
	SearchMessages(query string, limit int) ([]domain.SearchResult, error)
	LoadMCPConfig() (*domain.MCPConfig, error)
	SetMCPServer(name string, sc domain.MCPServerConfig) (bool, error)
	DeleteMCPServer(name string) error
}
