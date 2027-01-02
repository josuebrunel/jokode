package domain

import (
	"encoding/json"
	"fmt"
	"strings"
)

type CatalogFile struct {
	Version   string            `json:"version"`
	Source    string            `json:"source"`
	Providers []CatalogProvider `json:"providers"`
}

type CatalogProvider struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	BaseURL      string         `json:"base_url"`
	APIKeyEnv    string         `json:"api_key_env"`
	Protocol     string         `json:"protocol"`
	DefaultModel string         `json:"default_model"`
	Doc          string         `json:"doc,omitempty"`
	Enabled      bool           `json:"enabled"`
	Source       string         `json:"-"`
	Models       []CatalogModel `json:"models"`
}

type CatalogModel struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Family         string  `json:"family,omitempty"`
	ReleaseDate    string  `json:"release_date,omitempty"`
	LastUpdated    string  `json:"last_updated,omitempty"`
	Reasoning      bool    `json:"reasoning"`
	ToolCall       bool    `json:"tool_call"`
	Attachment     bool    `json:"attachment"`
	ContextLimit   int     `json:"context_limit,omitempty"`
	OutputLimit    int     `json:"output_limit,omitempty"`
	CostInput      float64 `json:"cost_input,omitempty"`
	CostOutput     float64 `json:"cost_output,omitempty"`
	CostCacheRead  float64 `json:"cost_cache_read,omitempty"`
	CostCacheWrite float64 `json:"cost_cache_write,omitempty"`
	Status         string  `json:"status,omitempty"`
}

func ValidateCatalog(catalog *CatalogFile) error {
	if strings.TrimSpace(catalog.Version) == "" {
		return fmt.Errorf("catalog is missing version")
	}
	if len(catalog.Providers) == 0 {
		return fmt.Errorf("catalog has no providers")
	}
	seenProviders := make(map[string]bool)
	for _, p := range catalog.Providers {
		id := strings.ToLower(strings.TrimSpace(p.ID))
		if id == "" {
			return fmt.Errorf("catalog provider is missing id")
		}
		if seenProviders[id] {
			return fmt.Errorf("duplicate catalog provider: %s", id)
		}
		seenProviders[id] = true
		if strings.TrimSpace(p.DefaultModel) == "" {
			return fmt.Errorf("provider %s is missing default_model", id)
		}
		seenModels := make(map[string]bool)
		for _, m := range p.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				return fmt.Errorf("provider %s has a model without id", id)
			}
			if seenModels[mid] {
				return fmt.Errorf("provider %s has duplicate model %s", id, mid)
			}
			seenModels[mid] = true
		}
	}
	return nil
}

// ParseCatalog decodes and validates a catalog payload.
func ParseCatalog(data []byte) (*CatalogFile, error) {
	var catalog CatalogFile
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, fmt.Errorf("invalid catalog JSON: %w", err)
	}
	if err := ValidateCatalog(&catalog); err != nil {
		return nil, err
	}
	return &catalog, nil
}
