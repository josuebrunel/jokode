package domain

import (
	"fmt"
	"strings"
)

type MCPConfig struct {
	Servers map[string]MCPServerConfig `json:"servers"`
}

type MCPServerConfig struct {
	Command      string            `json:"command"`
	Args         []string          `json:"args"`
	Env          map[string]string `json:"env,omitempty"`
	AllowedTools []string          `json:"allowed_tools,omitempty"`
	SafeTools    []string          `json:"safe_tools,omitempty"` // Tools that don't require approval
}

// ValidateMCPServerName trims and validates a configured server name.
func ValidateMCPServerName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("MCP server name cannot be empty")
	}
	if strings.ContainsAny(name, " \t\n") {
		return "", fmt.Errorf("MCP server name cannot contain spaces: %q", raw)
	}
	return name, nil
}
