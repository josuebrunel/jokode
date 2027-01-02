package ui

import (
	"strings"
	"testing"
	"time"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestStatusTextChangesWithAction(t *testing.T) {
	m := newUITestModel(120, 35)
	m.modelName = "DeepSeek V4.1 Flash 1214 Free"
	m.cancel = func() {}
	m.started = time.Now()
	m.run = 1
	m.agent.Model = "deepseek-v4.1-flash-free"

	check := func(want string) {
		t.Helper()
		got := ansi.Strip(m.waiting())
		if !strings.Contains(got, want) {
			t.Fatalf("status = %q, want substring %q", got, want)
		}
	}

	m.phase = app.PhaseWaiting
	check("Waiting for DeepSeek V4.1 Flash 1214 Free…")
	check("esc to interrupt")

	m.Update(app.ThoughtMsg{})
	check("Thinking…")

	m.Update(app.DeltaMsg("hello"))
	check("Generating response…")

	m.Update(app.ToolMsg("bash ls -la"))
	check("Preparing shell command…")

	baseHeight := m.view.Height()
	m.Update(app.ToolStartMsg{Name: "bash", Detail: "ls -la"})
	check("Running shell…")
	check("$ ls -la")
	if m.view.Height() != baseHeight-1 {
		t.Errorf("status detail should reserve one line: got %d, want %d", m.view.Height(), baseHeight-1)
	}

	m.Update(app.PhaseMsg{Phase: app.PhaseWaiting})
	check("Waiting for DeepSeek V4.1 Flash 1214 Free…")
	if strings.Contains(ansi.Strip(m.waiting()), "$ ls -la") {
		t.Errorf("shell detail should clear on next phase: %q", ansi.Strip(m.waiting()))
	}
	if m.view.Height() != baseHeight {
		t.Errorf("view height should restore after shell detail clears: got %d, want %d", m.view.Height(), baseHeight)
	}
}

func TestToolStatusActions(t *testing.T) {
	cases := []struct {
		summary string
		want    string
	}{
		{"bash ls", "Preparing shell command…"},
		{"write note.txt", "Preparing file write…"},
		{"edit main.go", "Preparing file edit…"},
		{"read main.go", "Reading file…"},
		{"search query", "Searching the web…"},
		{"fetch https://example.com", "Fetching page…"},
		{"mcp server tool", "Preparing tool call…"},
		{"custom thing", "Preparing custom…"},
		{"", "Preparing tool call…"},
	}
	for _, tc := range cases {
		if got := toolStatusAction(tc.summary); got != tc.want {
			t.Errorf("toolStatusAction(%q) = %q, want %q", tc.summary, got, tc.want)
		}
	}
}

func TestModelDisplayNameFromCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	got := store.ModelDisplayName("opencode", "deepseek-v4.1-flash-free")
	if got != "DeepSeek V4.1 Flash 1214 Free" {
		t.Fatalf("ModelDisplayName = %q", got)
	}
	agent := &app.Agent{Store: store, Provider: "opencode", Model: "deepseek-v4.1-flash-free"}
	m := NewModel(agent, store)
	if m.modelName != "DeepSeek V4.1 Flash 1214 Free" {
		t.Errorf("newModel modelName = %q", m.modelName)
	}
	if fallback := NewModel(&app.Agent{Model: "custom-model"}, nil).modelName; fallback != "custom-model" {
		t.Errorf("fallback modelName = %q, want custom-model", fallback)
	}
}
