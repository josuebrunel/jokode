package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/output"
	"github.com/josuebrunel/jokod/internal/permissions"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// MCPClient is the port the agent uses to talk to configured MCP servers.
type MCPClient interface {
	HasServers() bool
	ServerConfig(serverName string) (domain.MCPServerConfig, bool)
	ToolAllowed(serverName, toolName string) bool
	ListServers() []string
	ListTools(serverName string) ([]sdk.Tool, error)
	DescribeTool(serverName, toolName string) (*sdk.Tool, error)
	CallTool(ctx context.Context, serverName, toolName string, args map[string]any) (string, error)
	IsToolSafe(serverName, toolName string) bool
	Close() error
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
func toolListFor(mgr MCPClient) []any {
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

func runMCPTool(ctx context.Context, mgr MCPClient, a toolArgs, planMode bool) (string, error) {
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
	mgr := a.MCP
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
		if a.PlanMode && !mgr.IsToolSafe(server, toolName) {
			return "deny", "plan mode", fmt.Sprintf("error: tool %s on server %s not allowed in plan mode (not marked safe)", toolName, server)
		}
	}
	if action, ok := permissions.Lookup(a.PermissionOverrides, "mcp", target); ok {
		return action, "cli override", ""
	}
	if a.Store != nil {
		if action, ok := a.Store.LookupPermissionRule("mcp", target); ok {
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
