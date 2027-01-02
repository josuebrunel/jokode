package cli

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/domain"
	mcpinfra "github.com/josuebrunel/jokod/internal/infra/mcp"
	jstore "github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpHelperArgs struct {
	Text string `json:"text"`
}

// TestMCPHelperProcess is a fake stdio MCP server run as a subprocess by the
// MCP integration tests.

func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("JOKOD_MCP_HELPER") != "1" {
		return
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "jokod-test-mcp", Version: "1.0.0"}, nil)
	add := func(name, prefix string) {
		mcp.AddTool(server, &mcp.Tool{Name: name, Description: "test tool " + name}, func(ctx context.Context, req *mcp.CallToolRequest, args mcpHelperArgs) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: prefix + args.Text}}}, nil, nil
		})
	}
	add("echo", "echo:")
	add("safe_echo", "safe:")
	add("blocked", "blocked:")
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
	os.Exit(0)
}

func TestMCPCommandParseAndStore(t *testing.T) {
	opts, err := parseArgs([]string{"mcp", "add", "--env", "DEBUG=1", "-e", "TOKEN=a=b", "--allowed-tools", "echo,safe_echo", "--safe-tools", "safe_echo", "demo", "npx", "-y", "@modelcontextprotocol/server-filesystem", "/tmp"})
	if err != nil {
		t.Fatalf("parseArgs mcp add: %v", err)
	}
	if opts.command != cmdMCP || opts.mcp.Action != "add" || opts.mcp.Name != "demo" {
		t.Fatalf("mcp add opts = %+v", opts.mcp)
	}
	sc := opts.mcp.Server
	if sc.Command != "npx" || len(sc.Args) != 3 || sc.Args[0] != "-y" || sc.Args[2] != "/tmp" {
		t.Errorf("command/args = %q %+v", sc.Command, sc.Args)
	}
	if sc.Env["DEBUG"] != "1" || sc.Env["TOKEN"] != "a=b" {
		t.Errorf("env = %+v", sc.Env)
	}
	if strings.Join(sc.AllowedTools, ",") != "echo,safe_echo" || strings.Join(sc.SafeTools, ",") != "safe_echo" {
		t.Errorf("tools = allowed %+v safe %+v", sc.AllowedTools, sc.SafeTools)
	}
	for _, args := range [][]string{
		{"mcp"},
		{"mcp", "list"},
		{"mcp", "remove", "demo"},
		{"mcp", "rm", "demo"},
	} {
		if _, err := parseArgs(args); err != nil {
			t.Errorf("parseArgs(%v): %v", args, err)
		}
	}
	for _, args := range [][]string{
		{"mcp", "add"},
		{"mcp", "add", "demo"},
		{"mcp", "add", "--env", "NOEQUALS", "demo", "cmd"},
		{"mcp", "add", "bad name", "cmd"},
		{"mcp", "remove"},
		{"mcp", "wat"},
	} {
		if _, err := parseArgs(args); err == nil {
			t.Errorf("parseArgs(%v) should fail", args)
		}
	}

	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()
	existed, err := store.SetMCPServer("demo", sc)
	if err != nil || existed {
		t.Fatalf("SetMCPServer = existed %v, err %v", existed, err)
	}
	existed, err = store.SetMCPServer("demo", sc)
	if err != nil || !existed {
		t.Fatalf("SetMCPServer replace = existed %v, err %v", existed, err)
	}
	cfg := testutil.ReadConfigJSON(t, store.ConfigPath())
	if got, ok := cfg.MCPServers["demo"]; !ok || got.Command != "npx" || len(got.Args) != 3 {
		t.Errorf("saved MCP server = %+v", cfg.MCPServers)
	}
	var listing strings.Builder
	if err := writeMCPServers(&listing, store); err != nil {
		t.Fatalf("writeMCPServers: %v", err)
	}
	for _, want := range []string{"NAME", "demo", "npx -y @modelcontextprotocol/server-filesystem /tmp", "echo,safe_echo"} {
		if !strings.Contains(listing.String(), want) {
			t.Errorf("mcp list missing %q:\n%s", want, listing.String())
		}
	}
	if err := store.DeleteMCPServer("demo"); err != nil {
		t.Fatalf("DeleteMCPServer: %v", err)
	}
	if err := store.DeleteMCPServer("demo"); err == nil {
		t.Error("deleting a missing MCP server should fail")
	}
}

func TestPrepareRuntimeOwnsMCPManager(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-mcp")
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	projectDir := t.TempDir()
	t.Chdir(projectDir)
	mgrCfg := domain.MCPServerConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestMCPHelperProcess$"},
		Env:     map[string]string{"JOKOD_MCP_HELPER": "1"},
	}
	store.UpdateConfig(func(cfg *domain.Config) { cfg.MCPServers["demo"] = mgrCfg })
	agent, root, _, err := prepareRuntime(store, domain.RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime: %v", err)
	}
	if agent.MCP == nil || !agent.MCP.HasServers() {
		t.Fatal("prepareRuntime did not attach MCP manager")
	}
	if mgr, ok := agent.MCP.(*mcpinfra.Manager); ok {
		if sessions, processes := mgr.ActiveCounts(); sessions != 0 || processes != 0 {
			t.Errorf("MCP server started eagerly: %d/%d", sessions, processes)
		}
	}
	agent.CloseMCP()
	root.Close()

	store.UpdateConfig(func(cfg *domain.Config) { delete(cfg.MCPServers, "demo") })
	agent2, root2, _, err := prepareRuntime(store, domain.RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime without MCP: %v", err)
	}
	defer root2.Close()
	if agent2.MCP != nil {
		t.Error("prepareRuntime attached MCP manager with no servers configured")
	}
}
