package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIAddRemoveMCPServer(t *testing.T) {
	m, store := newListPickerTestModel(t)
	m.handleCommand("/mcp add --env DEBUG=1 --allowed-tools echo --safe-tools echo filesystem npx -y @modelcontextprotocol/server-filesystem /tmp")
	cfg, err := store.LoadMCPConfig()
	if err != nil {
		t.Fatalf("LoadMCPConfig: %v", err)
	}
	sc, ok := cfg.Servers["filesystem"]
	if !ok || sc.Command != "npx" || strings.Join(sc.Args, " ") != "-y @modelcontextprotocol/server-filesystem /tmp" {
		t.Fatalf("saved MCP server = %+v", cfg.Servers)
	}
	if sc.Env["DEBUG"] != "1" || strings.Join(sc.AllowedTools, ",") != "echo" || strings.Join(sc.SafeTools, ",") != "echo" {
		t.Errorf("saved MCP server options = %+v", sc)
	}
	if m.agent.MCP == nil || !m.agent.MCP.HasServers() {
		t.Error("agent MCP manager not reloaded after /mcp add")
	}

	m.handleCommand("/mcp")
	if m.listPicker == nil || m.listPicker.kind != "mcp" {
		t.Fatalf("mcp picker not open: %+v", m.listPicker)
	}
	view := ansi.Strip(m.listPickerView())
	for _, want := range []string{"MCP servers", "filesystem", "ctrl+d remove", "enter details"} {
		if !strings.Contains(view, want) {
			t.Errorf("mcp picker missing %q:\n%s", want, view)
		}
	}
	m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if m.listPicker.confirmDelete != "filesystem" {
		t.Fatalf("confirmDelete = %q", m.listPicker.confirmDelete)
	}
	if view := ansi.Strip(m.listPickerView()); !strings.Contains(view, "Remove filesystem?") {
		t.Errorf("mcp confirmation missing prompt:\n%s", view)
	}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cfg, _ := store.LoadMCPConfig(); len(cfg.Servers) != 0 {
		t.Errorf("MCP server not removed: %+v", cfg.Servers)
	}
	if m.agent.MCP != nil && m.agent.MCP.HasServers() {
		t.Error("agent MCP manager should be cleared after removing last server")
	}
}
