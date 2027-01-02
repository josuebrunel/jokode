package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// ---------------------------------------------------------------- tools

type toolArgs struct {
	Command        string      `json:"command,omitempty"`
	Path           string      `json:"path,omitempty"`
	Content        string      `json:"content,omitempty"`
	Old            string      `json:"old,omitempty"`
	New            string      `json:"new,omitempty"`
	Query          string      `json:"query,omitempty"`
	URL            string      `json:"url,omitempty"`
	Offset         int         `json:"offset,omitempty"`
	Limit          int         `json:"limit,omitempty"`
	Pattern        string      `json:"pattern,omitempty"`
	Literal        bool        `json:"literal,omitempty"`
	Include        string      `json:"include,omitempty"`
	Exclude        string      `json:"exclude,omitempty"`
	Context        int         `json:"context,omitempty"`
	MaxResults     int         `json:"max_results,omitempty"`
	Depth          int         `json:"depth,omitempty"`
	Edits          []patchEdit `json:"edits,omitempty"`
	Action         string      `json:"action,omitempty"`
	JobID          string      `json:"job_id,omitempty"`
	TimeoutSeconds int         `json:"timeout_seconds,omitempty"`
	Server         string      `json:"server,omitempty"`
	Tool           string      `json:"tool,omitempty"`
	Args           string      `json:"args,omitempty"`
}

// UnmarshalJSON accepts mcp args as either a JSON object string or an inline
// JSON object, keeping toolArgs.Args as a string internally.
func (a *toolArgs) UnmarshalJSON(data []byte) error {
	type toolArgsAlias toolArgs
	raw := toolArgsAlias(*a)
	aux := struct {
		*toolArgsAlias
		Args json.RawMessage `json:"args"`
	}{toolArgsAlias: &raw}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	*a = toolArgs(raw)
	a.Args = ""
	if len(aux.Args) == 0 || string(aux.Args) == "null" {
		return nil
	}
	var str string
	if err := json.Unmarshal(aux.Args, &str); err == nil {
		a.Args = str
		return nil
	}
	a.Args = strings.TrimSpace(string(aux.Args))
	return nil
}

func stringParam(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func integerParam(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func booleanParam(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func tool(name, desc string, props map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": desc,
		"parameters": map[string]any{"type": "object", "properties": props, "required": required},
	}}
}

var tools = []any{
	tool("read", "Read a file (path relative to the project root). Returns numbered lines; use offset and limit to page through long files.",
		map[string]any{
			"path":   stringParam("Path relative to the project root."),
			"offset": integerParam("Zero-based line offset to start from. Defaults to 0."),
			"limit":  integerParam("Maximum number of lines to return. Defaults to 200."),
		}, "path"),
	tool("write", "Create or overwrite a file.",
		map[string]any{
			"path":    stringParam("Path relative to the project root."),
			"content": stringParam("Complete file content."),
		}, "path", "content"),
	tool("edit", "Replace one exact, unique occurrence of old with new. old may span multiple lines.",
		map[string]any{
			"path": stringParam("Path relative to the project root."),
			"old":  stringParam("Exact text to replace. Must occur exactly once in the file."),
			"new":  stringParam("Replacement text."),
		}, "path", "old", "new"),
	tool("apply_patch", "Apply multiple exact text replacements across one or more files atomically. Each edit's old text must be unique in the file when that edit is applied. All edits are validated before any file is written; if any edit fails, no files change.",
		map[string]any{
			"edits": map[string]any{
				"type":        "array",
				"description": "Ordered edit list applied atomically. Multiple edits may target the same file (hunks) or different files. Paths are relative to the project root.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": stringParam("Path relative to the project root."),
						"old":  stringParam("Exact text to replace. Must occur exactly once when applied."),
						"new":  stringParam("Replacement text."),
					},
					"required": []string{"path", "old", "new"},
				},
			},
		}, "edits"),
	tool("grep", "Search project text files with a regular expression or literal string. Skips .git, .jokod, vendor, node_modules, and gitignored files. Returns path:line: text matches with optional context lines.",
		map[string]any{
			"pattern":     stringParam("Regular expression to search for (or literal text when literal is true)."),
			"literal":     booleanParam("Treat pattern as a literal string instead of a regular expression. Defaults to false."),
			"include":     stringParam("Optional glob filter for files to include, for example *.go or internal/**/*.go."),
			"exclude":     stringParam("Optional glob filter for files to exclude, for example *_test.go."),
			"context":     integerParam("Lines of context before and after each match (0-5). Defaults to 0."),
			"max_results": integerParam("Maximum matches to return (default 100, max 500)."),
			"path":        stringParam("Optional file or directory relative to the project root to search."),
		}, "pattern"),
	tool("glob", "Find files by glob pattern. Supports *, ?, [...], and ** (for example **/*.go). Returns sorted matches; patterns without / match basenames at any depth.",
		map[string]any{
			"pattern":     stringParam("Glob pattern to match against project-relative paths."),
			"max_results": integerParam("Maximum files to return (default 200, max 1000)."),
		}, "pattern"),
	tool("ls", "List a directory tree with optional depth. Skips .git, .jokod, vendor, node_modules, and gitignored files. Paths in the listing are project-relative.",
		map[string]any{
			"path":        stringParam("Directory relative to the project root. Defaults to ."),
			"depth":       integerParam("Maximum directory depth to show (default 1, max 5)."),
			"max_results": integerParam("Maximum entries to return (default 200, max 1000)."),
		}),
	tool("bash", "Run a shell command in the project root. Use action start to launch a long-running command in the background, then poll, kill, or list background jobs by job_id. timeout_seconds overrides the bash timeout for this call.",
		map[string]any{
			"command":         stringParam("Shell command to execute with bash. Required for action run (default) and action start."),
			"action":          map[string]any{"type": "string", "description": "run (default), start (background), poll, kill, or list.", "enum": []any{"run", "start", "poll", "kill", "list"}},
			"job_id":          stringParam("Background job id (for example job-1) for poll or kill."),
			"timeout_seconds": integerParam("Optional per-call timeout in seconds for foreground commands (or background job timeout)."),
		}, "command"),
	tool("search", "Search the web (DuckDuckGo). Returns up to 5 results with title, URL, snippet.",
		map[string]any{
			"query": stringParam("Search query."),
		}, "query"),
	tool("fetch", "Fetch a URL and extract content as Markdown. With query, returns best matching passages. Without query, returns first 4000 chars.",
		map[string]any{
			"url":    stringParam("HTTP or HTTPS URL to fetch."),
			"query":  stringParam("Optional query used to select the most relevant passages."),
			"offset": integerParam("Optional character offset for paging through the result."),
		}, "url"),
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
	case "apply_patch":
		return runApplyPatch(root, a, planMode)
	case "grep":
		return runGrep(root, a)
	case "glob":
		return runGlob(root, a)
	case "ls":
		return runLS(root, a)
	case "search", "fetch":
		return runWebTool(ctx, name, a)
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
	if substr == "" {
		return matches
	}
	for offset := 0; offset <= len(content); {
		idx := strings.Index(content[offset:], substr)
		if idx < 0 {
			break
		}
		pos := offset + idx
		matches = append(matches, matchLoc{line: 1 + strings.Count(content[:pos], "\n")})
		offset = pos + len(substr)
	}
	return matches
}
