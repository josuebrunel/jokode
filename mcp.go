package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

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
	sessions      map[string]*mcp.ClientSession
	processes     map[string]*exec.Cmd
	config        MCPConfig
	approvedTools map[string]bool // server:tool -> approved
}

func (s *SessionStore) LoadMCPConfig() (*MCPConfig, error) {
	rows, err := s.db.Query(`
		SELECT name, command, args, env, allowed_tools, safe_tools
		FROM mcp_servers WHERE enabled = 1
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	config := &MCPConfig{Servers: make(map[string]MCPServerConfig)}
	for rows.Next() {
		var name, command, argsJSON, envJSON, allowedJSON, safeJSON string
		if err := rows.Scan(&name, &command, &argsJSON, &envJSON, &allowedJSON, &safeJSON); err != nil {
			return nil, err
		}
		sc := MCPServerConfig{Command: command}
		_ = json.Unmarshal([]byte(argsJSON), &sc.Args)
		_ = json.Unmarshal([]byte(envJSON), &sc.Env)
		_ = json.Unmarshal([]byte(allowedJSON), &sc.AllowedTools)
		_ = json.Unmarshal([]byte(safeJSON), &sc.SafeTools)
		config.Servers[name] = sc
	}
	return config, rows.Err()
}

func LoadMCPConfig(store *SessionStore) (*MCPConfig, error) {
	return store.LoadMCPConfig()
}

func NewMCPManager(store *SessionStore) (*MCPManager, error) {
	config, err := LoadMCPConfig(store)
	if err != nil {
		return nil, err
	}
	return &MCPManager{
		sessions:      make(map[string]*mcp.ClientSession),
		processes:     make(map[string]*exec.Cmd),
		config:        *config,
		approvedTools: make(map[string]bool),
	}, nil
}

func (m *MCPManager) getSession(ctx context.Context, serverName string) (*mcp.ClientSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if session, ok := m.sessions[serverName]; ok {
		return session, nil
	}

	serverConfig, ok := m.config.Servers[serverName]
	if !ok {
		return nil, fmt.Errorf("server not configured: %s", serverName)
	}

	// Start the subprocess
	cmd := exec.CommandContext(ctx, serverConfig.Command, serverConfig.Args...)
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
		stdin.Close()
		return nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("failed to create stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		stderr.Close()
		return nil, fmt.Errorf("failed to start server: %w", err)
	}

	// Read stderr in background for debugging
	go func() {
		io.Copy(os.Stderr, stderr)
	}()

	// Create transport
	transport := &mcp.IOTransport{
		Reader: stdout,
		Writer: stdin,
	}

	// Create client
	client := mcp.NewClient(&mcp.Implementation{
		Name:    "jokod",
		Version: "1.0.0",
	}, nil)

	// Connect
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		cmd.Process.Kill()
		stdin.Close()
		stdout.Close()
		return nil, fmt.Errorf("failed to connect to %s: %w", serverName, err)
	}

	m.sessions[serverName] = session
	m.processes[serverName] = cmd
	return session, nil
}

func (m *MCPManager) ListServers() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var servers []string
	for name := range m.config.Servers {
		servers = append(servers, name)
	}
	return servers
}

func (m *MCPManager) ListTools(serverName string) ([]mcp.Tool, error) {
	session, err := m.getSession(context.Background(), serverName)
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
	session, err := m.getSession(ctx, serverName)
	if err != nil {
		return "", err
	}

	// Check if tool is allowed
	serverConfig := m.config.Servers[serverName]
	if len(serverConfig.AllowedTools) > 0 {
		allowed := false
		for _, t := range serverConfig.AllowedTools {
			if t == toolName {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", fmt.Errorf("tool %s not allowed on server %s", toolName, serverName)
		}
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		return "", err
	}

	// Convert result to string
	data, _ := json.Marshal(result)
	return string(data), nil
}

func (m *MCPManager) IsToolSafe(serverName, toolName string) bool {
	serverConfig, ok := m.config.Servers[serverName]
	if !ok {
		return false
	}
	for _, t := range serverConfig.SafeTools {
		if t == toolName {
			return true
		}
	}
	return false
}

func (m *MCPManager) ApproveTool(serverName, toolName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.approvedTools[serverName+":"+toolName] = true
}

func (m *MCPManager) IsToolApproved(serverName, toolName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.approvedTools[serverName+":"+toolName]
}

func (m *MCPManager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var errs []string
	for name, session := range m.sessions {
		if err := session.Close(); err != nil {
			errs = append(errs, fmt.Sprintf("%s session: %v", name, err))
		}
	}
	for name, cmd := range m.processes {
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil {
				errs = append(errs, fmt.Sprintf("%s process: %v", name, err))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("errors closing: %s", strings.Join(errs, "; "))
	}
	return nil
}

// MCP tool for the model
func mcpTool() any {
	return tool("mcp", "MCP (Model Context Protocol) tool. Action: list, describe, or call. Server: server name from config. Tool: tool name (for describe/call). Args: JSON object for call.", "action", "server", "tool", "args")
}

func runMCPTool(ctx context.Context, mgr *MCPManager, a toolArgs, planMode bool) (string, error) {
	action := a.Command // Using Command field for action
	server := a.Path    // Using Path field for server name
	toolName := a.Old   // Using Old field for tool name

	switch action {
	case "list":
		if server != "" {
			// List tools for a specific server
			tools, err := mgr.ListTools(server)
			if err != nil {
				return "", err
			}
			data, _ := json.Marshal(tools)
			return string(data), nil
		}
		// List all servers
		servers := mgr.ListServers()
		data, _ := json.Marshal(servers)
		return string(data), nil

	case "describe":
		if server == "" || toolName == "" {
			return "", fmt.Errorf("describe requires server and tool")
		}
		tool, err := mgr.DescribeTool(server, toolName)
		if err != nil {
			return "", err
		}
		data, _ := json.Marshal(tool)
		return string(data), nil

	case "call":
		if server == "" || toolName == "" {
			return "", fmt.Errorf("call requires server and tool")
		}

		// Check if tool is safe (no approval needed)
		safe := mgr.IsToolSafe(server, toolName)
		approved := mgr.IsToolApproved(server, toolName)

		if !safe && !approved && !planMode {
			// Need approval - this would be handled by the UI
			return "", fmt.Errorf("tool %s on server %s requires approval (use /mcp-approve %s %s)", toolName, server, server, toolName)
		}

		if planMode && !safe {
			return "", fmt.Errorf("tool %s on server %s not allowed in plan mode (not marked safe)", toolName, server)
		}

		var args map[string]any
		if a.New != "" { // Using New field for args JSON
			if err := json.Unmarshal([]byte(a.New), &args); err != nil {
				return "", fmt.Errorf("invalid args JSON: %w", err)
			}
		}

		result, err := mgr.CallTool(ctx, server, toolName, args)
		if err != nil {
			return "", err
		}

		// Mark as approved for this session if not safe
		if !safe {
			mgr.ApproveTool(server, toolName)
		}

		return result, nil

	default:
		return "", fmt.Errorf("unknown action: %s (use list, describe, or call)", action)
	}
}
