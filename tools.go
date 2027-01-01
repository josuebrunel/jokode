package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/josuebrunel/jokod/internal/output"
)

// ---------------------------------------------------------------- tools

type toolArgs struct {
	Command string `json:"command"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Old     string `json:"old"`
	New     string `json:"new"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

func tool(name, desc string, params ...string) map[string]any {
	props := map[string]any{}
	for _, p := range params {
		props[p] = map[string]string{"type": "string"}
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": desc,
		"parameters": map[string]any{"type": "object", "properties": props, "required": params},
	}}
}

var tools = []any{
	tool("read", "Read a file (path relative to the project root). Optional offset and limit for paging.", "path", "offset", "limit"),
	tool("write", "Create or overwrite a file.", "path", "content"),
	tool("edit", "Replace one exact, unique occurrence of old with new.", "path", "old", "new"),
	tool("bash", "Run a shell command in the project root.", "command"),
	tool("search", "Search the web (DuckDuckGo). Returns up to 5 results with title, URL, snippet.", "query"),
	tool("fetch", "Fetch a URL and extract content as Markdown. With query, returns best matching passages. Without query, returns first 4000 chars.", "url", "query", "offset"),
}

const maxOutput = 30_000

func truncate(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	return strings.ToValidUTF8(s[:maxOutput], "") + "\n[truncated]"
}

// runTool executes one call. File tools are confined to root by os.Root.
// bash is NOT sandboxed, which is why it always asks first.
func runTool(ctx context.Context, root *os.Root, name string, a toolArgs, planMode bool) (string, error) {
	switch name {
	case "read":
		b, err := root.ReadFile(a.Path)
		if err != nil {
			return "", err
		}
		return formatRead(string(b), a.Offset, a.Limit), nil
	case "write":
		if planMode {
			return "", fmt.Errorf("write not allowed in plan mode")
		}
		return "written", root.WriteFile(a.Path, []byte(a.Content), 0o644)
	case "edit":
		if planMode {
			return "", fmt.Errorf("edit not allowed in plan mode")
		}
		b, err := root.ReadFile(a.Path)
		if err != nil {
			return "", err
		}
		content := string(b)
		if a.Old == "" {
			return "", fmt.Errorf("old cannot be empty")
		}
		matches := findAllMatches(content, a.Old)
		if len(matches) == 0 {
			return "", fmt.Errorf("old text not found in file")
		}
		if len(matches) > 1 {
			var lines []string
			for _, m := range matches {
				lines = append(lines, fmt.Sprintf("  line %d", m.line))
			}
			return "", fmt.Errorf("old text matches %d times (not unique):\n%s", len(matches), strings.Join(lines, "\n"))
		}
		out := strings.Replace(content, a.Old, a.New, 1)
		return "edited", root.WriteFile(a.Path, []byte(out), 0o644)
	case "bash":
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", "-c", a.Command)
		cmd.Dir = root.Name()
		// Kill the whole process group on cancel, not just bash.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.CombinedOutput()
		exitCode := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else {
				exitCode = 1
			}
		}
		filtered, _ := output.FilterOutput(a.Command, string(out), exitCode)
		output.EnsureGitignore()
		return filtered, err
	case "search":
		// search uses Command field for query
		return runWebTool(ctx, name, toolArgs{Command: a.Command})
	case "fetch":
		// fetch uses Path for URL, Old for query, Offset for offset
		return runWebTool(ctx, name, toolArgs{Path: a.Path, Old: a.Old, Offset: a.Offset})
	}
	return "", fmt.Errorf("unknown tool %q", name)
}

// formatRead returns a paged, line-numbered view of the file content.
func formatRead(content string, offset, limit int) string {
	lines := strings.Split(content, "\n")
	total := len(lines)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return fmt.Sprintf("(file has %d lines; offset %d is past the end)", total, offset)
	}
	if limit <= 0 {
		limit = 200
	}
	end := offset + limit
	if end > total {
		end = total
	}
	var b strings.Builder
	for i := offset; i < end; i++ {
		b.WriteString(fmt.Sprintf("%6d\t%s\n", i+1, lines[i]))
	}
	if end < total {
		b.WriteString(fmt.Sprintf("\n... %d more lines (use offset %d to continue)", total-end, end))
	}
	return b.String()
}

type matchLoc struct {
	line int
}

func findAllMatches(content, substr string) []matchLoc {
	var matches []matchLoc
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		idx := 0
		for {
			idx = strings.Index(line[idx:], substr)
			if idx == -1 {
				break
			}
			matches = append(matches, matchLoc{line: i + 1})
			idx += len(substr)
		}
	}
	return matches
}
