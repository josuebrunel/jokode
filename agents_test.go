package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAgentsMDFallback(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	got := loadAgentsMD(root, "")
	if got != defaultAgentsMD {
		t.Errorf("empty project should use default notes, got %q", got)
	}
	for _, want := range []string{"jokod", "Tools:", "Approvals:", "Plan mode", "Build mode"} {
		if !strings.Contains(got, want) {
			t.Errorf("default notes missing %q:\n%s", want, got)
		}
	}

	custom := "Custom global harness notes"
	if got := loadAgentsMD(root, custom); got != custom {
		t.Errorf("config fallback = %q, want %q", got, custom)
	}

	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("Project-specific rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadAgentsMD(root, custom); got != "Project-specific rules" {
		t.Errorf("project AGENTS.md should win, got %q", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadAgentsMD(root, custom); got != custom {
		t.Errorf("blank project AGENTS.md should use fallback, got %q", got)
	}

	long := strings.Repeat("x", maxAgentsMDLen+50)
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	got = loadAgentsMD(root, custom)
	if !strings.HasSuffix(got, "\n[truncated]") {
		t.Errorf("long project notes were not truncated")
	}
	if len(got) <= maxAgentsMDLen || !strings.HasPrefix(got, strings.Repeat("x", maxAgentsMDLen)) {
		t.Errorf("long project notes should keep first %d chars, got len %d", maxAgentsMDLen, len(got))
	}

	longFallback := strings.Repeat("y", maxAgentsMDLen+50)
	if err := os.Remove(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	got = loadAgentsMD(root, longFallback)
	if !strings.HasSuffix(got, "\n[truncated]") {
		t.Errorf("long fallback notes were not truncated")
	}
}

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
