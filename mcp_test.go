package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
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

func newMCPTestManager(t *testing.T, sc MCPServerConfig) *MCPManager {
	t.Helper()
	if sc.Command == "" {
		sc.Command = os.Args[0]
		sc.Args = []string{"-test.run=^TestMCPHelperProcess$"}
		sc.Env = map[string]string{"JOKOD_MCP_HELPER": "1"}
	}
	mgr := newMCPManager(MCPConfig{Servers: map[string]MCPServerConfig{"demo": sc}})
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func TestMCPArgumentMappingAndToolRegistration(t *testing.T) {
	var args toolArgs
	raw := `{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"hi\"}"}`
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("unmarshal mcp args: %v", err)
	}
	if args.Action != "call" || args.Server != "demo" || args.Tool != "echo" || args.Args != `{"text":"hi"}` {
		t.Errorf("mcp args = %+v", args)
	}
	if got := toolPermissionTarget("mcp", args); got != "demo:echo" {
		t.Errorf("mcp permission target = %q, want demo:echo", got)
	}
	if got := toolSummary("mcp", args); got != "mcp call demo:echo" {
		t.Errorf("mcp summary = %q", got)
	}
	parsed, err := parseMCPArgs(args.Args)
	if err != nil || parsed["text"] != "hi" {
		t.Errorf("parseMCPArgs = %+v, %v", parsed, err)
	}
	var objectArgs toolArgs
	if err := json.Unmarshal([]byte(`{"action":"call","server":"demo","tool":"echo","args":{"text":"yo"}}`), &objectArgs); err != nil {
		t.Fatalf("unmarshal object mcp args: %v", err)
	}
	if objectArgs.Action != "call" || objectArgs.Server != "demo" || objectArgs.Tool != "echo" {
		t.Errorf("object mcp args = %+v", objectArgs)
	}
	if objectParsed, err := parseMCPArgs(objectArgs.Args); err != nil || objectParsed["text"] != "yo" {
		t.Errorf("parseMCPArgs object = %+v, %v", objectParsed, err)
	}
	if _, err := parseMCPArgs("{bad"); err == nil {
		t.Error("invalid args JSON should fail")
	}

	if base := toolListFor(nil); len(base) != len(tools) {
		t.Errorf("toolListFor(nil) = %d tools, want %d", len(base), len(tools))
	}
	mgr := newMCPTestManager(t, MCPServerConfig{})
	listed := toolListFor(mgr)
	if len(listed) != len(tools)+1 {
		t.Fatalf("toolListFor(mcp) = %d tools, want %d", len(listed), len(tools)+1)
	}
	data, _ := json.Marshal(listed)
	if !strings.Contains(string(data), `"name":"mcp"`) || !strings.Contains(string(data), `"server"`) || !strings.Contains(string(data), `"tool"`) || !strings.Contains(string(data), `"args"`) {
		t.Errorf("mcp tool schema missing fields: %s", data)
	}
}

func TestMCPListDescribeCallAllowedAndCleanup(t *testing.T) {
	t.Chdir(t.TempDir())
	mgr := newMCPTestManager(t, MCPServerConfig{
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

	// Output filtering caps large MCP results and saves the raw output.
	huge := strings.Repeat("x", 12000)
	filtered, err := runMCPTool(context.Background(), mgr, toolArgs{
		Action: "call", Server: "demo", Tool: "echo", Args: fmt.Sprintf(`{"text":%q}`, huge),
	}, false)
	if err != nil {
		t.Fatalf("runMCPTool huge: %v", err)
	}
	if len(filtered) > 9000 || !strings.Contains(filtered, "[... output truncated, full output saved to") {
		t.Errorf("huge MCP output was not filtered/capped: len=%d", len(filtered))
	}
	if data, err := os.ReadFile(".gitignore"); err != nil || !strings.Contains(string(data), ".jokod/") {
		t.Errorf(".gitignore = %q, %v", data, err)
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

func TestAgentMCPApprovalAllowlistPlanAndRules(t *testing.T) {
	t.Chdir(t.TempDir())
	project := newE2EProject(t, nil)
	mgr := newMCPTestManager(t, MCPServerConfig{
		AllowedTools: []string{"echo", "safe_echo"},
		SafeTools:    []string{"safe_echo"},
	})
	allow := true
	var approvals []approvalMsg
	agent := &Agent{
		root: project.root,
		mcp:  mgr,
		send: func(msg tea.Msg) {
			if approval, ok := msg.(approvalMsg); ok {
				approvals = append(approvals, approval)
				approval.reply <- allow
			}
		},
	}
	call := func(args string) string {
		return agent.call(context.Background(), makeToolCall("call_1", "mcp", args))
	}

	out := call(`{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"hi\"}"}`)
	if !strings.Contains(out, "echo:hi") {
		t.Errorf("approved echo output = %q", out)
	}
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	prompt := approvals[0]
	if prompt.tool != "mcp" || prompt.target != "demo:echo" || !strings.Contains(prompt.prompt, "mcp call demo:echo") || !strings.Contains(prompt.prompt, `"text":"hi"`) || !strings.Contains(prompt.prompt, "external server") {
		t.Errorf("mcp approval prompt = %+v", prompt)
	}

	approvals = nil
	out = call(`{"action":"call","server":"demo","tool":"safe_echo","args":"{\"text\":\"ok\"}"}`)
	if !strings.Contains(out, "safe:ok") || len(approvals) != 0 {
		t.Errorf("safe_echo output = %q approvals=%d", out, len(approvals))
	}

	approvals = nil
	out = call(`{"action":"call","server":"demo","tool":"blocked","args":"{\"text\":\"x\"}"}`)
	if !strings.Contains(out, "not allowed on server demo") || len(approvals) != 0 {
		t.Errorf("blocked output = %q approvals=%d", out, len(approvals))
	}

	agent.planMode = true
	out = call(`{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"plan\"}"}`)
	if !strings.Contains(out, "not allowed in plan mode (not marked safe)") || len(approvals) != 0 {
		t.Errorf("plan mode unsafe output = %q approvals=%d", out, len(approvals))
	}
	out = call(`{"action":"call","server":"demo","tool":"safe_echo","args":"{\"text\":\"plan\"}"}`)
	if !strings.Contains(out, "safe:plan") || len(approvals) != 0 {
		t.Errorf("plan mode safe output = %q approvals=%d", out, len(approvals))
	}
	agent.planMode = false

	agent.permissionOverrides = map[string]string{"mcp:demo:echo": "allow"}
	approvals = nil
	out = call(`{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"override\"}"}`)
	if !strings.Contains(out, "echo:override") || len(approvals) != 0 {
		t.Errorf("explicit allow output = %q approvals=%d", out, len(approvals))
	}
	agent.permissionOverrides = map[string]string{"mcp:demo:echo": "deny"}
	out = call(`{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"deny\"}"}`)
	if !strings.Contains(out, "permission denied for mcp") || len(approvals) != 0 {
		t.Errorf("explicit deny output = %q approvals=%d", out, len(approvals))
	}
	agent.permissionOverrides = map[string]string{"mcp": "ask"}
	allow = false
	approvals = nil
	out = call(`{"action":"call","server":"demo","tool":"safe_echo","args":"{\"text\":\"ask\"}"}`)
	if out != "the user denied this call" || len(approvals) != 1 {
		t.Errorf("explicit ask output = %q approvals=%d", out, len(approvals))
	}
	allow = true
	agent.permissionOverrides = nil

	approvals = nil
	out = call(`{"action":"list"}`)
	if !strings.Contains(out, "demo") || len(approvals) != 0 {
		t.Errorf("list output = %q approvals=%d", out, len(approvals))
	}
	out = call(`{"action":"describe","server":"demo","tool":"echo"}`)
	if !strings.Contains(out, `"echo"`) || len(approvals) != 0 {
		t.Errorf("describe output = %q approvals=%d", out, len(approvals))
	}

	agent.closeMCP()
	mgr.mu.Lock()
	closed := mgr.closed
	mgr.mu.Unlock()
	if !closed {
		t.Error("closeMCP did not close the manager")
	}
}

func TestMCPAlwaysAllowSavesPermissionRule(t *testing.T) {
	t.Chdir(t.TempDir())
	project := newE2EProject(t, nil)
	store := newE2EStore(t)
	mgr := newMCPTestManager(t, MCPServerConfig{SafeTools: []string{"safe_echo"}})
	approvals := make(chan approvalMsg, 1)
	agent := &Agent{
		root:                project.root,
		mcp:                 mgr,
		store:               store,
		permissionOverrides: map[string]string{},
		send: func(msg tea.Msg) {
			if approval, ok := msg.(approvalMsg); ok {
				approvals <- approval
			}
		},
	}
	m := newUITestModel(120, 35)
	m.agent = agent
	m.store = store
	done := make(chan string, 1)
	go func() {
		done <- agent.call(context.Background(), makeToolCall("call_1", "mcp", `{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"ui\"}"}`))
	}()
	approval := <-approvals
	m.Update(approval)
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown}) // Allow once -> Always allow
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	out := <-done
	if !strings.Contains(out, "echo:ui") {
		t.Errorf("approved call output = %q", out)
	}
	if got := store.PermissionRule("mcp", "demo:echo"); got != "allow" {
		t.Errorf("saved MCP permission rule = %q, want allow", got)
	}
	// The saved rule skips the approval prompt on the next call.
	agent2 := &Agent{
		root:  project.root,
		mcp:   mgr,
		store: store,
		send: func(msg tea.Msg) {
			if _, ok := msg.(approvalMsg); ok {
				t.Error("saved always-allow rule should skip approval")
			}
		},
	}
	out = agent2.call(context.Background(), makeToolCall("call_2", "mcp", `{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"again\"}"}`))
	if !strings.Contains(out, "echo:again") {
		t.Errorf("second call output = %q", out)
	}
}

func TestPrepareRuntimeOwnsMCPManager(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	t.Setenv("OPENAI_API_KEY", "sk-mcp")
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	projectDir := t.TempDir()
	t.Chdir(projectDir)
	mgrCfg := MCPServerConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestMCPHelperProcess$"},
		Env:     map[string]string{"JOKOD_MCP_HELPER": "1"},
	}
	store.cfgMu.Lock()
	store.cfg.MCPServers["demo"] = mgrCfg
	store.cfgMu.Unlock()
	agent, root, _, err := prepareRuntime(store, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime: %v", err)
	}
	if agent.mcp == nil || !agent.mcp.HasServers() {
		t.Fatal("prepareRuntime did not attach MCP manager")
	}
	if len(agent.mcp.sessions) != 0 || len(agent.mcp.processes) != 0 {
		t.Errorf("MCP server started eagerly: %d/%d", len(agent.mcp.sessions), len(agent.mcp.processes))
	}
	if got := toolListFor(agent.mcp); len(got) != len(tools)+1 {
		t.Errorf("configured MCP tools = %d, want %d", len(got), len(tools)+1)
	}
	agent.closeMCP()
	root.Close()

	store.cfgMu.Lock()
	delete(store.cfg.MCPServers, "demo")
	store.cfgMu.Unlock()
	agent2, root2, _, err := prepareRuntime(store, RuntimeOverrides{})
	if err != nil {
		t.Fatalf("prepareRuntime without MCP: %v", err)
	}
	defer root2.Close()
	if agent2.mcp != nil {
		t.Error("prepareRuntime attached MCP manager with no servers configured")
	}
	if got := toolListFor(agent2.mcp); len(got) != len(tools) {
		t.Errorf("unconfigured MCP tools = %d, want %d", len(got), len(tools))
	}
}

func TestAgentRunMCPToolLoop(t *testing.T) {
	t.Chdir(t.TempDir())
	project := newE2EProject(t, nil)
	mgr := newMCPTestManager(t, MCPServerConfig{})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "mcp", `{"action":"call","server":"demo","tool":"echo","args":"{\"text\":\"loop\"}"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("mcp done"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	approved := 0
	agent := &Agent{
		provider:   "openai",
		baseURL:    fp.server.URL,
		key:        "test",
		model:      "test-model",
		root:       project.root,
		mcp:        mgr,
		history:    []Message{{Role: "system", Content: "sys"}},
		maxRetries: 0,
		send: func(msg tea.Msg) {
			if approval, ok := msg.(approvalMsg); ok {
				approved++
				approval.reply <- true
			}
		},
	}
	agent.Run(context.Background(), "use mcp", false)
	if approved != 1 {
		t.Errorf("mcp approval prompts = %d, want 1", approved)
	}
	requests := fp.Requests()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(requests))
	}
	toolList, _ := requests[0].Body["tools"].([]any)
	if len(toolList) != len(tools)+1 {
		t.Errorf("model tool list = %d tools, want %d", len(toolList), len(tools)+1)
	}
	data, _ := json.Marshal(toolList)
	if !strings.Contains(string(data), `"name":"mcp"`) {
		t.Errorf("model tool list missing mcp tool: %s", data)
	}
	foundResult := false
	for _, message := range requests[1].Messages {
		if messageRole(message) == "tool" && strings.Contains(messageContent(message), "echo:loop") {
			foundResult = true
		}
	}
	if !foundResult {
		t.Errorf("model did not receive MCP tool result: %#v", requests[1].Messages)
	}
	agent.closeMCP()
	mgr.mu.Lock()
	closed := mgr.closed
	mgr.mu.Unlock()
	if !closed {
		t.Error("agent.closeMCP did not close manager")
	}
}
