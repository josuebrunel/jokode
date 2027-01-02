package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"

	"github.com/josuebrunel/jokod/internal/output"
	"github.com/josuebrunel/jokod/internal/permissions"
	mcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type MCPConfig struct {
	Servers map[string]MCPServerConfig `json:"servers"`
}

type MCPServerConfig struct {
	Command      string            `json:"command"`
	Args         []string          `json:"args"`
	Env          map[string]string `json:"env,omitempty"`
	AllowedTools []string          `json:"allowed_tools,omitempty"`
	SafeTools    []string          `json:"safe_tools,omitempty"` // Tools that don't require approval
}

type MCPManager struct {
	mu            sync.Mutex
	ctx           context.Context
	cancel        context.CancelFunc
	closed        bool
	sessions      map[string]*mcp.ClientSession
	processes     map[string]*exec.Cmd
	config        MCPConfig
	approvedTools map[string]bool // server:tool -> approved in this process
}

func (s *SessionStore) LoadMCPConfig() (*MCPConfig, error) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	config := &MCPConfig{Servers: make(map[string]MCPServerConfig)}
	if s.cfg == nil {
		return config, nil
	}
	for name, sc := range s.cfg.MCPServers {
		config.Servers[name] = sc
	}
	return config, nil
}

func LoadMCPConfig(store *SessionStore) (*MCPConfig, error) {
	return store.LoadMCPConfig()
}

func newMCPManager(config MCPConfig) *MCPManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &MCPManager{
		ctx:           ctx,
		cancel:        cancel,
		sessions:      make(map[string]*mcp.ClientSession),
		processes:     make(map[string]*exec.Cmd),
		config:        config,
		approvedTools: make(map[string]bool),
	}
}

func NewMCPManager(store *SessionStore) (*MCPManager, error) {
	config, err := LoadMCPConfig(store)
	if err != nil {
		return nil, err
	}
	return newMCPManager(*config), nil
}

func (m *MCPManager) HasServers() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.config.Servers) > 0
}

func (m *MCPManager) ServerConfig(serverName string) (MCPServerConfig, bool) {
	if m == nil {
		return MCPServerConfig{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sc, ok := m.config.Servers[serverName]
	return sc, ok
}

func (m *MCPManager) ToolAllowed(serverName, toolName string) bool {
	sc, ok := m.ServerConfig(serverName)
	if !ok {
		return false
	}
	if len(sc.AllowedTools) == 0 {
		return true
	}
	for _, t := range sc.AllowedTools {
		if t == toolName {
			return true
		}
	}
	return false
}

func (m *MCPManager) getSession(serverName string) (*mcp.ClientSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return nil, fmt.Errorf("MCP manager is closed")
	}
	if session, ok := m.sessions[serverName]; ok {
		return session, nil
	}
	serverConfig, ok := m.config.Servers[serverName]
	if !ok {
		return nil, fmt.Errorf("server not configured: %s", serverName)
	}
	if strings.TrimSpace(serverConfig.Command) == "" {
		return nil, fmt.Errorf("server %s has no command configured", serverName)
	}
	if m.sessions == nil {
		m.sessions = make(map[string]*mcp.ClientSession)
	}
	if m.processes == nil {
		m.processes = make(map[string]*exec.Cmd)
	}

	cmd := exec.Command(serverConfig.Command, serverConfig.Args...)
	if len(serverConfig.Env) > 0 {
		env := os.Environ()
		for k, v := range serverConfig.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("failed to create stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("failed to start server: %w", err)
	}
	go func() {
		_, _ = io.Copy(os.Stderr, stderr)
	}()

	transport := &mcp.IOTransport{Reader: stdout, Writer: stdin}
	client := mcp.NewClient(&mcp.Implementation{Name: "jokod", Version: "1.0.0"}, nil)
	connectCtx := m.ctx
	if connectCtx == nil {
		connectCtx = context.Background()
	}
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("failed to connect to %s: %w", serverName, err)
	}
	m.sessions[serverName] = session
	m.processes[serverName] = cmd
	return session, nil
}

func (m *MCPManager) ListServers() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	servers := make([]string, 0, len(m.config.Servers))
	for name := range m.config.Servers {
		servers = append(servers, name)
	}
	sort.Strings(servers)
	return servers
}

func (m *MCPManager) ListTools(serverName string) ([]mcp.Tool, error) {
	session, err := m.getSession(serverName)
	if err != nil {
		return nil, err
	}
	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	tools := make([]mcp.Tool, len(result.Tools))
	for i, t := range result.Tools {
		tools[i] = *t
	}
	return tools, nil
}

func (m *MCPManager) DescribeTool(serverName, toolName string) (*mcp.Tool, error) {
	tools, err := m.ListTools(serverName)
	if err != nil {
		return nil, err
	}
	for _, tool := range tools {
		if tool.Name == toolName {
			return &tool, nil
		}
	}
	return nil, fmt.Errorf("tool not found: %s", toolName)
}

func (m *MCPManager) CallTool(ctx context.Context, serverName, toolName string, args map[string]any) (string, error) {
	if _, ok := m.ServerConfig(serverName); !ok {
		return "", fmt.Errorf("server not configured: %s", serverName)
	}
	if !m.ToolAllowed(serverName, toolName) {
		return "", fmt.Errorf("tool %s not allowed on server %s", toolName, serverName)
	}
	session, err := m.getSession(serverName)
	if err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(result)
	return string(data), nil
}

func (m *MCPManager) IsToolSafe(serverName, toolName string) bool {
	sc, ok := m.ServerConfig(serverName)
	if !ok {
		return false
	}
	for _, t := range sc.SafeTools {
		if t == toolName {
			return true
		}
	}
	return false
}

func (m *MCPManager) ApproveTool(serverName, toolName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.approvedTools == nil {
		m.approvedTools = make(map[string]bool)
	}
	m.approvedTools[serverName+":"+toolName] = true
}

func (m *MCPManager) IsToolApproved(serverName, toolName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.approvedTools[serverName+":"+toolName]
}

func (m *MCPManager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	sessions := m.sessions
	processes := m.processes
	m.sessions = make(map[string]*mcp.ClientSession)
	m.processes = make(map[string]*exec.Cmd)
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	var errs []string
	for name, session := range sessions {
		if session == nil {
			continue
		}
		if err := session.Close(); err != nil && !errors.Is(err, mcp.ErrConnectionClosed) && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, fmt.Sprintf("%s session: %v", name, err))
		}
	}
	for name, cmd := range processes {
		if cmd == nil {
			continue
		}
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				errs = append(errs, fmt.Sprintf("%s process: %v", name, err))
			}
		}
		_ = cmd.Wait()
	}
	if len(errs) > 0 {
		return fmt.Errorf("errors closing: %s", strings.Join(errs, "; "))
	}
	return nil
}

// MCP tool for the model
func mcpTool() any {
	return tool("mcp", "MCP (Model Context Protocol) tool. Action: list, describe, or call. Server: server name from config. Tool: tool name (for describe/call). Args: JSON object string for call.",
		map[string]any{
			"action": stringParam("Action to perform: list, describe, or call."),
			"server": stringParam("Server name from config."),
			"tool":   stringParam("Tool name (for describe/call)."),
			"args":   stringParam("JSON object string of arguments for call."),
		}, "action")
}

// toolListFor registers the mcp tool only when at least one MCP server is
// configured.
func toolListFor(mgr *MCPManager) []any {
	if mgr == nil || !mgr.HasServers() {
		return tools
	}
	out := make([]any, 0, len(tools)+1)
	out = append(out, tools...)
	out = append(out, mcpTool())
	return out
}

func parseMCPArgs(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("invalid args JSON: %w", err)
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func filterMCPOutput(label, raw string) string {
	filtered, _ := output.FilterOutput(label, raw, 0)
	output.EnsureGitignore()
	return filtered
}

func runMCPTool(ctx context.Context, mgr *MCPManager, a toolArgs, planMode bool) (string, error) {
	if mgr == nil {
		return "", fmt.Errorf("MCP is not configured")
	}
	action := strings.ToLower(strings.TrimSpace(a.Action))
	server := strings.TrimSpace(a.Server)
	toolName := strings.TrimSpace(a.Tool)

	switch action {
	case "list":
		if server != "" {
			tools, err := mgr.ListTools(server)
			if err != nil {
				return "", err
			}
			data, _ := json.Marshal(tools)
			return filterMCPOutput("mcp list "+server, string(data)), nil
		}
		servers := mgr.ListServers()
		data, _ := json.Marshal(servers)
		return filterMCPOutput("mcp list", string(data)), nil

	case "describe":
		if server == "" || toolName == "" {
			return "", fmt.Errorf("describe requires server and tool")
		}
		if _, ok := mgr.ServerConfig(server); !ok {
			return "", fmt.Errorf("server not configured: %s", server)
		}
		tool, err := mgr.DescribeTool(server, toolName)
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(tool)
		return filterMCPOutput("mcp describe "+server+":"+toolName, string(data)), nil

	case "call":
		if server == "" || toolName == "" {
			return "", fmt.Errorf("call requires server and tool")
		}
		if _, ok := mgr.ServerConfig(server); !ok {
			return "", fmt.Errorf("server not configured: %s", server)
		}
		if !mgr.ToolAllowed(server, toolName) {
			return "", fmt.Errorf("tool %s not allowed on server %s", toolName, server)
		}
		if planMode && !mgr.IsToolSafe(server, toolName) {
			return "", fmt.Errorf("tool %s on server %s not allowed in plan mode (not marked safe)", toolName, server)
		}
		args, err := parseMCPArgs(a.Args)
		if err != nil {
			return "", err
		}
		result, err := mgr.CallTool(ctx, server, toolName, args)
		if err != nil {
			return "", err
		}
		return filterMCPOutput("mcp call "+server+":"+toolName, result), nil

	default:
		return "", fmt.Errorf("unknown action: %s (use list, describe, or call)", a.Action)
	}
}

// mcpPermissionDecision resolves approvals for the mcp tool. The server
// allowlist and Plan mode for unsafe tools are hard boundaries; explicit CLI
// and saved permission rules take precedence over safe_tools/defaults.
func (a *Agent) mcpPermissionDecision(args toolArgs, target string) (action, reason, immediateErr string) {
	mgr := a.mcp
	if mgr == nil || !mgr.HasServers() {
		return "deny", "mcp not configured", "error: MCP is not configured"
	}
	actionName := strings.ToLower(strings.TrimSpace(args.Action))
	server := strings.TrimSpace(args.Server)
	toolName := strings.TrimSpace(args.Tool)
	switch actionName {
	case "list", "describe", "call":
	default:
		return "deny", "invalid action", fmt.Sprintf("error: unknown action: %s (use list, describe, or call)", args.Action)
	}
	if actionName == "describe" || actionName == "call" {
		if server == "" || toolName == "" {
			return "deny", "invalid arguments", fmt.Sprintf("error: %s requires server and tool", actionName)
		}
	}
	if server != "" {
		if _, ok := mgr.ServerConfig(server); !ok {
			return "deny", "unknown server", fmt.Sprintf("error: server not configured: %s", server)
		}
	}
	if actionName == "call" {
		if !mgr.ToolAllowed(server, toolName) {
			return "deny", "tool not allowed", fmt.Sprintf("error: tool %s not allowed on server %s", toolName, server)
		}
		if _, err := parseMCPArgs(args.Args); err != nil {
			return "deny", "invalid arguments", "error: " + err.Error()
		}
		if a.planMode && !mgr.IsToolSafe(server, toolName) {
			return "deny", "plan mode", fmt.Sprintf("error: tool %s on server %s not allowed in plan mode (not marked safe)", toolName, server)
		}
	}
	if action, ok := permissions.Lookup(a.permissionOverrides, "mcp", target); ok {
		return action, "cli override", ""
	}
	if a.store != nil {
		if action, ok := a.store.LookupPermissionRule("mcp", target); ok {
			return action, "permission rule", ""
		}
	}
	if actionName == "call" && mgr.IsToolSafe(server, toolName) {
		return "allow", "safe tool", ""
	}
	if actionName == "call" {
		return "ask", "default", ""
	}
	return "allow", "read-only mcp action", ""
}
