package store

import (
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/domain"
)

const defaultCatalogURL = "https://raw.githubusercontent.com/josuebrunel/jokode/main/catalog.json"

//go:embed catalog.json
var catalogFS embed.FS

var embeddedCatalog = mustLoadCatalog()

func mustLoadCatalog() *domain.CatalogFile {
	data, err := catalogFS.ReadFile("catalog.json")
	if err != nil {
		panic(fmt.Sprintf("load embedded catalog: %v", err))
	}
	var catalog domain.CatalogFile
	if err := json.Unmarshal(data, &catalog); err != nil {
		panic(fmt.Sprintf("parse embedded catalog: %v", err))
	}
	return &catalog
}

func initCatalogSchema(db *sql.DB) error {
	schema := `
	CREATE TABLE IF NOT EXISTS catalog_meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS catalog_providers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL DEFAULT '',
		base_url TEXT NOT NULL DEFAULT '',
		api_key_env TEXT NOT NULL DEFAULT '',
		protocol TEXT NOT NULL DEFAULT 'openai',
		default_model TEXT NOT NULL DEFAULT '',
		doc TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		source TEXT NOT NULL DEFAULT 'builtin'
	);

	CREATE TABLE IF NOT EXISTS catalog_models (
		provider TEXT NOT NULL,
		model_id TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		family TEXT NOT NULL DEFAULT '',
		release_date TEXT NOT NULL DEFAULT '',
		last_updated TEXT NOT NULL DEFAULT '',
		reasoning INTEGER NOT NULL DEFAULT 0,
		tool_call INTEGER NOT NULL DEFAULT 0,
		attachment INTEGER NOT NULL DEFAULT 0,
		context_limit INTEGER NOT NULL DEFAULT 0,
		output_limit INTEGER NOT NULL DEFAULT 0,
		cost_input REAL NOT NULL DEFAULT 0,
		cost_output REAL NOT NULL DEFAULT 0,
		cost_cache_read REAL NOT NULL DEFAULT 0,
		cost_cache_write REAL NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT 'builtin',
		PRIMARY KEY (provider, model_id)
	);

	CREATE INDEX IF NOT EXISTS catalog_models_provider_release_idx
		ON catalog_models (provider, release_date DESC);
	`
	_, err := db.Exec(schema)
	return err
}

// applyCatalog replaces the built-in providers/models with the given catalog.
// Custom providers/models added by the user are kept.
func applyCatalog(db *sql.DB, catalog *domain.CatalogFile, source string) error {
	if err := domain.ValidateCatalog(catalog); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM catalog_models WHERE source = 'builtin'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM catalog_providers WHERE source = 'builtin'`); err != nil {
		return err
	}
	for _, p := range catalog.Providers {
		id := strings.ToLower(strings.TrimSpace(p.ID))
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = id
		}
		protocol := strings.TrimSpace(p.Protocol)
		if protocol == "" {
			protocol = "openai"
		}
		enabled := 0
		if p.Enabled {
			enabled = 1
		}
		_, err := tx.Exec(`
			INSERT INTO catalog_providers (id, name, base_url, api_key_env, protocol, default_model, doc, enabled, source)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'builtin')
		`, id, name, strings.TrimRight(strings.TrimSpace(p.BaseURL), "/"), p.APIKeyEnv, protocol, p.DefaultModel, p.Doc, enabled)
		if err != nil {
			return err
		}
		for _, m := range p.Models {
			if err := upsertCatalogModelTx(tx, id, m, "builtin"); err != nil {
				return err
			}
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for key, value := range map[string]string{
		"catalog_version":   catalog.Version,
		"catalog_source":    source,
		"catalog_synced_at": now,
	} {
		if _, err := tx.Exec(`
			INSERT INTO catalog_meta (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, key, value); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// syncCatalog refreshes built-in providers and models from the embedded
// opencode/models.dev snapshot when no newer catalog was synced from the repo.
func syncCatalog(db *sql.DB) error {
	var current string
	err := db.QueryRow(`SELECT value FROM catalog_meta WHERE key = 'catalog_version'`).Scan(&current)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if current != "" && embeddedCatalog.Version <= current {
		return nil
	}
	return applyCatalog(db, embeddedCatalog, "embedded")
}

func readCatalogSource(source string) ([]byte, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = strings.TrimSpace(os.Getenv("JOKOD_CATALOG_URL"))
	}
	if source == "" {
		source = defaultCatalogURL
	}
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		req, err := http.NewRequest(http.MethodGet, source, nil)
		if err != nil {
			return nil, err
		}
		client := &http.Client{Timeout: 20 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch catalog %s: %s", source, res.Status)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if err != nil {
			return nil, err
		}
		return data, nil
	}
	path := strings.TrimPrefix(source, "file://")
	return os.ReadFile(path)
}

func syncCatalogFromSource(db *sql.DB, source string) (*domain.CatalogFile, error) {
	data, err := readCatalogSource(source)
	if err != nil {
		return nil, err
	}
	catalog, err := domain.ParseCatalog(data)
	if err != nil {
		return nil, err
	}
	if err := applyCatalog(db, catalog, "remote"); err != nil {
		return nil, err
	}
	return catalog, nil
}

func catalogStats(db *sql.DB) (providers, models int, err error) {
	err = db.QueryRow(`SELECT COUNT(*) FROM catalog_providers`).Scan(&providers)
	if err != nil {
		return
	}
	err = db.QueryRow(`SELECT COUNT(*) FROM catalog_models`).Scan(&models)
	return
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func upsertCatalogModelTx(tx *sql.Tx, provider string, m domain.CatalogModel, source string) error {
	_, err := tx.Exec(`
		INSERT INTO catalog_models (
			provider, model_id, name, family, release_date, last_updated,
			reasoning, tool_call, attachment, context_limit, output_limit,
			cost_input, cost_output, cost_cache_read, cost_cache_write, status, source
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider, model_id) DO UPDATE SET
			name = excluded.name,
			family = excluded.family,
			release_date = excluded.release_date,
			last_updated = excluded.last_updated,
			reasoning = excluded.reasoning,
			tool_call = excluded.tool_call,
			attachment = excluded.attachment,
			context_limit = excluded.context_limit,
			output_limit = excluded.output_limit,
			cost_input = excluded.cost_input,
			cost_output = excluded.cost_output,
			cost_cache_read = excluded.cost_cache_read,
			cost_cache_write = excluded.cost_cache_write,
			status = excluded.status,
			source = excluded.source
	`, provider, m.ID, m.Name, m.Family, m.ReleaseDate, m.LastUpdated,
		boolInt(m.Reasoning), boolInt(m.ToolCall), boolInt(m.Attachment),
		m.ContextLimit, m.OutputLimit, m.CostInput, m.CostOutput,
		m.CostCacheRead, m.CostCacheWrite, m.Status, source)
	return err
}

func catalogProviderExists(db *sql.DB, name string) (bool, error) {
	var got string
	err := db.QueryRow(`SELECT id FROM catalog_providers WHERE id = ?`, name).Scan(&got)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func insertCatalogProvider(db *sql.DB, p *domain.Provider, source string) error {
	exists, err := catalogProviderExists(db, p.Name)
	if err != nil || exists {
		return err
	}
	enabled := p.Enabled
	if !p.EnabledSet {
		enabled = true
	}
	_, err = db.Exec(`
		INSERT INTO catalog_providers (id, name, base_url, api_key_env, protocol, default_model, doc, enabled, source)
		VALUES (?, ?, ?, ?, ?, ?, '', ?, ?)
	`, p.Name, domain.ProviderLabel(p.Name), p.BaseURL, p.APIKeyEnv, p.Protocol, p.DefaultModel, boolInt(enabled), source)
	return err
}

func insertCustomModel(db *sql.DB, provider, modelID string) error {
	if provider == "" || modelID == "" {
		return nil
	}
	_, err := db.Exec(`
		INSERT OR IGNORE INTO catalog_models (
			provider, model_id, name, family, release_date, last_updated,
			reasoning, tool_call, attachment, context_limit, output_limit,
			cost_input, cost_output, cost_cache_read, cost_cache_write, status, source
		) VALUES (?, ?, ?, '', '', '', 0, 1, 0, 0, 0, 0, 0, 0, 0, '', 'custom')
	`, strings.ToLower(provider), modelID, modelID)
	return err
}

func catalogProviders(db *sql.DB) ([]domain.CatalogProvider, error) {
	rows, err := db.Query(`
		SELECT id, name, base_url, api_key_env, protocol, default_model, doc, enabled, source
		FROM catalog_providers ORDER BY id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var providers []domain.CatalogProvider
	for rows.Next() {
		var p domain.CatalogProvider
		var enabled int
		if err := rows.Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKeyEnv, &p.Protocol, &p.DefaultModel, &p.Doc, &enabled, &p.Source); err != nil {
			return nil, err
		}
		p.Enabled = enabled != 0
		providers = append(providers, p)
	}
	return providers, rows.Err()
}

func catalogModelSpec(db *sql.DB, provider, model string) (*domain.ModelSpec, bool, error) {
	row := db.QueryRow(`
		SELECT model_id, name, context_limit, output_limit,
		       cost_input, cost_output, cost_cache_read, cost_cache_write
		FROM catalog_models
		WHERE provider = ? AND model_id = ?
	`, strings.ToLower(strings.TrimSpace(provider)), strings.TrimSpace(model))
	spec := &domain.ModelSpec{Provider: strings.ToLower(strings.TrimSpace(provider))}
	err := row.Scan(
		&spec.ID, &spec.Name, &spec.ContextLimit, &spec.OutputLimit,
		&spec.Pricing.Input, &spec.Pricing.Output,
		&spec.Pricing.CacheRead, &spec.Pricing.CacheWrite,
	)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return spec, true, nil
}

// ModelSpec returns catalog limits and pricing for a provider/model pair.
func (s *SessionStore) ModelSpec(providerName, model string) (*domain.ModelSpec, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	spec, ok, err := catalogModelSpec(s.db, providerName, model)
	if err != nil || !ok {
		return nil, false
	}
	return spec, true
}

func catalogModelInfos(db *sql.DB, provider string) ([]domain.ModelInfo, error) {
	rows, err := db.Query(`
		SELECT model_id, name FROM catalog_models
		WHERE provider = ?
		ORDER BY CASE WHEN release_date = '' THEN 1 ELSE 0 END, release_date DESC, model_id ASC
	`, strings.ToLower(strings.TrimSpace(provider)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var models []domain.ModelInfo
	for rows.Next() {
		var m domain.ModelInfo
		if err := rows.Scan(&m.ID, &m.Name); err != nil {
			return nil, err
		}
		models = append(models, m)
	}
	return models, rows.Err()
}

func catalogModelIDs(db *sql.DB, provider string) ([]string, error) {
	rows, err := db.Query(`
		SELECT model_id FROM catalog_models
		WHERE provider = ?
		ORDER BY CASE WHEN release_date = '' THEN 1 ELSE 0 END, release_date DESC, model_id ASC
	`, strings.ToLower(strings.TrimSpace(provider)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var models []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		models = append(models, id)
	}
	return models, rows.Err()
}

// SyncCatalogFromSource pulls a catalog from a URL or local path and applies it.
func (s *SessionStore) SyncCatalogFromSource(source string) (*domain.CatalogFile, error) {
	return syncCatalogFromSource(s.db, source)
}

// CatalogStats returns the number of catalog providers and models.
func (s *SessionStore) CatalogStats() (providers, models int, err error) {
	return catalogStats(s.db)
}
