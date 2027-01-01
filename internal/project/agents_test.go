package project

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

	got := LoadAgentsMD(root, "")
	if got != DefaultAgentsMD {
		t.Errorf("empty project should use default notes, got %q", got)
	}
	for _, want := range []string{"jokod", "Tools:", "Approvals:", "Plan mode", "Build mode"} {
		if !strings.Contains(got, want) {
			t.Errorf("default notes missing %q:\n%s", want, got)
		}
	}

	custom := "Custom global harness notes"
	if got := LoadAgentsMD(root, custom); got != custom {
		t.Errorf("config fallback = %q, want %q", got, custom)
	}

	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("Project-specific rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadAgentsMD(root, custom); got != "Project-specific rules" {
		t.Errorf("project AGENTS.md should win, got %q", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadAgentsMD(root, custom); got != custom {
		t.Errorf("blank project AGENTS.md should use fallback, got %q", got)
	}

	long := strings.Repeat("x", MaxAgentsMDLen+50)
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	got = LoadAgentsMD(root, custom)
	if !strings.HasSuffix(got, "\n[truncated]") {
		t.Errorf("long project notes were not truncated")
	}
	if len(got) <= MaxAgentsMDLen || !strings.HasPrefix(got, strings.Repeat("x", MaxAgentsMDLen)) {
		t.Errorf("long project notes should keep first %d chars, got len %d", MaxAgentsMDLen, len(got))
	}

	longFallback := strings.Repeat("y", MaxAgentsMDLen+50)
	if err := os.Remove(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	got = LoadAgentsMD(root, longFallback)
	if !strings.HasSuffix(got, "\n[truncated]") {
		t.Errorf("long fallback notes were not truncated")
	}
}
