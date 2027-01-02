package app

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/josuebrunel/jokod/internal/domain"
)

// MCPCommand describes a parsed /mcp or `jokod mcp` action.
type MCPCommand struct {
	Action string // list, add, remove
	Name   string
	Server domain.MCPServerConfig
}

const mcpUsage = "usage: mcp [list | add [--env KEY=VALUE] [--allowed-tools a,b] [--safe-tools c] <name> <command> [args...] | remove <name>]"

// ParseMCPCommand parses the arguments shared by `jokod mcp` and the TUI
// `/mcp` command.
func ParseMCPCommand(args []string) (MCPCommand, error) {
	if len(args) == 0 {
		return MCPCommand{Action: "list"}, nil
	}
	action := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch action {
	case "list", "ls":
		if len(rest) > 0 {
			return MCPCommand{}, fmt.Errorf("%s", mcpUsage)
		}
		return MCPCommand{Action: "list"}, nil
	case "add", "set":
		return parseMCPAddCommand(rest)
	case "remove", "rm", "delete":
		if len(rest) != 1 {
			return MCPCommand{}, fmt.Errorf("usage: mcp remove <name>")
		}
		name, err := domain.ValidateMCPServerName(rest[0])
		if err != nil {
			return MCPCommand{}, err
		}
		return MCPCommand{Action: "remove", Name: name}, nil
	default:
		return MCPCommand{}, fmt.Errorf("unknown mcp action: %s (use list, add, or remove)", args[0])
	}
}

func parseMCPAddCommand(args []string) (MCPCommand, error) {
	fs := flag.NewFlagSet("mcp add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var envFlags, allowedFlags, safeFlags mcpFlagList
	fs.Var(&envFlags, "env", "environment variable KEY=VALUE for the server (repeatable)")
	fs.Var(&envFlags, "e", "environment variable KEY=VALUE for the server (repeatable)")
	fs.Var(&allowedFlags, "allowed-tools", "comma-separated tools the model may call (repeatable)")
	fs.Var(&safeFlags, "safe-tools", "comma-separated tools that skip approval (repeatable)")
	if err := fs.Parse(args); err != nil {
		return MCPCommand{}, fmt.Errorf("mcp add: %w", err)
	}
	pos := fs.Args()
	if len(pos) < 2 {
		return MCPCommand{}, fmt.Errorf("%s", mcpUsage)
	}
	name, err := domain.ValidateMCPServerName(pos[0])
	if err != nil {
		return MCPCommand{}, err
	}
	sc := domain.MCPServerConfig{Command: pos[1], Args: append([]string(nil), pos[2:]...)}
	for _, raw := range envFlags {
		key, value, ok := strings.Cut(raw, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return MCPCommand{}, fmt.Errorf("invalid --env value %q (expected KEY=VALUE)", raw)
		}
		if sc.Env == nil {
			sc.Env = make(map[string]string)
		}
		sc.Env[key] = value
	}
	sc.AllowedTools = splitToolList(allowedFlags)
	sc.SafeTools = splitToolList(safeFlags)
	return MCPCommand{Action: "add", Name: name, Server: sc}, nil
}

func splitToolList(values []string) []string {
	var out []string
	for _, raw := range values {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func MCPServerCommandLine(sc domain.MCPServerConfig) string {
	return strings.TrimSpace(sc.Command + " " + strings.Join(sc.Args, " "))
}

func MCPServerSummary(sc domain.MCPServerConfig) string {
	parts := []string{MCPServerCommandLine(sc)}
	if len(sc.AllowedTools) > 0 {
		parts = append(parts, "allowed: "+strings.Join(sc.AllowedTools, ", "))
	}
	if len(sc.SafeTools) > 0 {
		parts = append(parts, "safe: "+strings.Join(sc.SafeTools, ", "))
	}
	if len(sc.Env) > 0 {
		keys := make([]string, 0, len(sc.Env))
		for k := range sc.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts = append(parts, "env: "+strings.Join(keys, ", "))
	}
	return strings.Join(parts, " · ")
}

type mcpFlagList []string

func (s *mcpFlagList) String() string { return strings.Join(*s, ",") }

func (s *mcpFlagList) Set(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("value cannot be empty")
	}
	*s = append(*s, v)
	return nil
}
