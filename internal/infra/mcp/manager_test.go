package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPListDescribeCallAllowedAndCleanup(t *testing.T) {
	t.Chdir(t.TempDir())
	mgr := newMCPTestManager(t, domain.MCPServerConfig{
		AllowedTools: []string{"echo", "safe_echo"},
		SafeTools:    []string{"safe_echo"},
	})
	if got := mgr.ListServers(); len(got) != 1 || got[0] != "demo" {
		t.Errorf("ListServers = %v, want [demo]", got)
	}
	tools, err := mgr.ListTools("demo")
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	joined := strings.Join(names, ",")
	for _, want := range []string{"echo", "safe_echo", "blocked"} {
		if !strings.Contains(joined, want) {
			t.Errorf("ListTools missing %q: %v", want, names)
		}
	}
	desc, err := mgr.DescribeTool("demo", "echo")
	if err != nil || desc.Name != "echo" {
		t.Errorf("DescribeTool = %+v, %v", desc, err)
	}
	result, err := mgr.CallTool(context.Background(), "demo", "echo", map[string]any{"text": "hi"})
	if err != nil || !strings.Contains(result, "echo:hi") {
		t.Errorf("CallTool echo = %q, %v", result, err)
	}
	if _, err := mgr.CallTool(context.Background(), "demo", "blocked", map[string]any{"text": "no"}); err == nil || !strings.Contains(err.Error(), "not allowed on server demo") {
		t.Errorf("blocked CallTool err = %v", err)
	}

	mgr.mu.Lock()
	cmd := mgr.processes["demo"]
	mgr.mu.Unlock()
	if cmd == nil {
		t.Fatal("expected server process to be tracked")
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(mgr.sessions) != 0 || len(mgr.processes) != 0 {
		t.Errorf("Close left sessions/processes: %d/%d", len(mgr.sessions), len(mgr.processes))
	}
	if cmd.ProcessState == nil {
		t.Error("server process was not reaped (ProcessState is nil)")
	}
	if err := mgr.Close(); err != nil {
		t.Errorf("second Close = %v", err)
	}
	if _, err := mgr.CallTool(context.Background(), "demo", "echo", nil); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("CallTool after Close err = %v", err)
	}
}

type mcpHelperArgs struct {
	Text string `json:"text"`
}

// TestMCPHelperProcess is a fake stdio MCP server run as a subprocess by the
// MCP manager tests.
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("JOKOD_MCP_HELPER") != "1" {
		return
	}
	server := sdk.NewServer(&sdk.Implementation{Name: "jokod-test-mcp", Version: "1.0.0"}, nil)
	add := func(name, prefix string) {
		sdk.AddTool(server, &sdk.Tool{Name: name, Description: "test tool " + name}, func(ctx context.Context, req *sdk.CallToolRequest, args mcpHelperArgs) (*sdk.CallToolResult, any, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: prefix + args.Text}}}, nil, nil
		})
	}
	add("echo", "echo:")
	add("safe_echo", "safe:")
	add("blocked", "blocked:")
	_ = server.Run(context.Background(), &sdk.StdioTransport{})
	os.Exit(0)
}

func newMCPTestManager(t *testing.T, sc domain.MCPServerConfig) *Manager {
	t.Helper()
	if sc.Command == "" {
		sc.Command = os.Args[0]
		sc.Args = []string{"-test.run=^TestMCPHelperProcess$"}
		sc.Env = map[string]string{"JOKOD_MCP_HELPER": "1"}
	}
	mgr := NewManager(domain.MCPConfig{Servers: map[string]domain.MCPServerConfig{"demo": sc}})
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}
