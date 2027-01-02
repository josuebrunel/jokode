package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigDefaultAgentsMD(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearConfigEnv(t)
	dir := filepath.Join(home, ".jokod")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	seed := `{
	  "provider": "openai",
	  "model": "gpt-4o",
	  "default_provider": "openai",
	  "default_model": "gpt-4o",
	  "default_agents_md": "Always run go test ./... before finishing.",
	  "providers": {},
	  "mcp_servers": {},
	  "favorites": []
	}`
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	if got := store.DefaultAgentsMD(); got != "Always run go test ./... before finishing." {
		t.Errorf("DefaultAgentsMD = %q", got)
	}
	cfg := readConfigJSON(t, path)
	if cfg.DefaultAgentsMD != "Always run go test ./... before finishing." {
		t.Errorf("default_agents_md not preserved in config.json: %+v", cfg)
	}
}
