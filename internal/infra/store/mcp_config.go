package store

import (
	"github.com/josuebrunel/jokod/internal/domain"
)

// LoadMCPConfig returns a copy of the configured MCP servers.
func (s *SessionStore) LoadMCPConfig() (*domain.MCPConfig, error) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	config := &domain.MCPConfig{Servers: make(map[string]domain.MCPServerConfig)}
	if s.cfg == nil {
		return config, nil
	}
	for name, sc := range s.cfg.MCPServers {
		config.Servers[name] = cloneMCPServerConfig(sc)
	}
	return config, nil
}
