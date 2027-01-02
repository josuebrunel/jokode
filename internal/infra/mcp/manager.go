// Package mcp adapts the Model Context Protocol SDK to jokod's MCP port.
package mcp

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

	"github.com/josuebrunel/jokod/internal/domain"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type Manager struct {
	mu            sync.Mutex
	ctx           context.Context
	cancel        context.CancelFunc
	closed        bool
	sessions      map[string]*sdk.ClientSession
	processes     map[string]*exec.Cmd
	config        domain.MCPConfig
	approvedTools map[string]bool // server:tool -> approved in this process
}

// NewManager creates a lazily-started MCP server manager for config.
func NewManager(config domain.MCPConfig) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		ctx:           ctx,
		cancel:        cancel,
		sessions:      make(map[string]*sdk.ClientSession),
		processes:     make(map[string]*exec.Cmd),
		config:        config,
		approvedTools: make(map[string]bool),
	}
}

func (m *Manager) HasServers() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.config.Servers) > 0
}

func (m *Manager) ServerConfig(serverName string) (domain.MCPServerConfig, bool) {
	if m == nil {
		return domain.MCPServerConfig{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sc, ok := m.config.Servers[serverName]
	return sc, ok
}

func (m *Manager) ToolAllowed(serverName, toolName string) bool {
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

func (m *Manager) getSession(serverName string) (*sdk.ClientSession, error) {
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
		m.sessions = make(map[string]*sdk.ClientSession)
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

	transport := &sdk.IOTransport{Reader: stdout, Writer: stdin}
	client := sdk.NewClient(&sdk.Implementation{Name: "jokod", Version: "1.0.0"}, nil)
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

func (m *Manager) ListServers() []string {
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

func (m *Manager) ListTools(serverName string) ([]sdk.Tool, error) {
	session, err := m.getSession(serverName)
	if err != nil {
		return nil, err
	}
	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	tools := make([]sdk.Tool, len(result.Tools))
	for i, t := range result.Tools {
		tools[i] = *t
	}
	return tools, nil
}

func (m *Manager) DescribeTool(serverName, toolName string) (*sdk.Tool, error) {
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

func (m *Manager) CallTool(ctx context.Context, serverName, toolName string, args map[string]any) (string, error) {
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
	result, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(result)
	return string(data), nil
}

func (m *Manager) IsToolSafe(serverName, toolName string) bool {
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

func (m *Manager) ApproveTool(serverName, toolName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.approvedTools == nil {
		m.approvedTools = make(map[string]bool)
	}
	m.approvedTools[serverName+":"+toolName] = true
}

func (m *Manager) IsToolApproved(serverName, toolName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.approvedTools[serverName+":"+toolName]
}

// Closed reports whether Close has been called on the manager.
func (m *Manager) Closed() bool {
	if m == nil {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// ActiveCounts returns the number of started server sessions and processes.
func (m *Manager) ActiveCounts() (sessions, processes int) {
	if m == nil {
		return 0, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions), len(m.processes)
}

func (m *Manager) Close() error {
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
	m.sessions = make(map[string]*sdk.ClientSession)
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
		if err := session.Close(); err != nil && !errors.Is(err, sdk.ErrConnectionClosed) && !errors.Is(err, os.ErrClosed) {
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
