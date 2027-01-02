package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeNavFixture(t *testing.T, files map[string]string) (string, *os.Root) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return dir, root
}

func navFixture(t *testing.T) (string, *os.Root) {
	t.Helper()
	dir, root := writeNavFixture(t, map[string]string{
		".gitignore":            "*.log\nbuild/\n!important.log\nsecret/\n",
		"README.md":             "fixture project\n",
		"main.go":               "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n",
		"ignored.log":           "needle in ignored log\n",
		"important.log":         "needle in important log\n",
		"binary.bin":            "needle\x00binary\n",
		"docs/guide.md":         "# Guide\n\nUse needle here.\n",
		"internal/app.go":       "package internal\n\nfunc app() {\n\tneedle()\n}\n",
		"internal/app_test.go":  "package internal\n\nfunc TestApp() {}\n",
		"internal/deep/x.go":    "package deep\n\n// needle deep\n",
		"build/generated.go":    "package build\n\n// needle generated\n",
		"secret/private.txt":    "needle secret\n",
		"vendor/lib.go":         "package vendor\n\n// needle vendored\n",
		"node_modules/pkg/a.js": "needle node module\n",
		".git/config":           "needle git config\n",
	})
	// A symlink escaping the root must not be followed.
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, []byte("needle outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape.go")); err != nil {
		t.Logf("symlink unsupported: %v", err)
	}
	return dir, root
}

func TestNavigationToolSchemas(t *testing.T) {
	grep := toolSchemaByName(t, "grep")
	req := requiredSet(t, grep)
	if len(req) != 1 || !req["pattern"] {
		t.Errorf("grep required = %v, want only pattern", req)
	}
	for name, want := range map[string]string{
		"pattern": "string", "literal": "boolean", "include": "string", "exclude": "string",
		"context": "integer", "max_results": "integer", "path": "string",
	} {
		if got := propType(t, grep, name); got != want {
			t.Errorf("grep %s type = %q, want %q", name, got, want)
		}
	}

	glob := toolSchemaByName(t, "glob")
	req = requiredSet(t, glob)
	if len(req) != 1 || !req["pattern"] {
		t.Errorf("glob required = %v, want only pattern", req)
	}
	if got := propType(t, glob, "max_results"); got != "integer" {
		t.Errorf("glob max_results type = %q, want integer", got)
	}

	ls := toolSchemaByName(t, "ls")
	if req = requiredSet(t, ls); len(req) != 0 {
		t.Errorf("ls required = %v, want none", req)
	}
	for name, want := range map[string]string{"path": "string", "depth": "integer", "max_results": "integer"} {
		if got := propType(t, ls, name); got != want {
			t.Errorf("ls %s type = %q, want %q", name, got, want)
		}
	}

	for _, name := range []string{"grep", "glob", "ls"} {
		schema := toolSchemaByName(t, name)
		props := schema["properties"].(map[string]any)
		for r := range requiredSet(t, schema) {
			if _, ok := props[r]; !ok {
				t.Errorf("%s required %q missing from properties", name, r)
			}
		}
	}
}

func TestGrepSearchOptionsAndFiltering(t *testing.T) {
	_, root := navFixture(t)
	ctx := context.Background()

	out, err := runTool(ctx, root, "grep", toolArgs{Pattern: "needle"}, false)
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	for _, want := range []string{"docs/guide.md:3: Use needle here.", "important.log:1: needle in important log", "internal/app.go:4: \tneedle()", "internal/deep/x.go:3: // needle deep"} {
		if !strings.Contains(out, want) {
			t.Errorf("grep output missing %q:\n%s", want, out)
		}
	}
	for _, reject := range []string{"vendor/", "node_modules/", "build/", "secret/", ".git/", "ignored.log", "binary.bin", "escape.go"} {
		if strings.Contains(out, reject) {
			t.Errorf("grep output should skip %q:\n%s", reject, out)
		}
	}

	out, err = runTool(ctx, root, "grep", toolArgs{Pattern: "func", Include: "*.go", Exclude: "*_test.go"}, false)
	if err != nil {
		t.Fatalf("include/exclude grep: %v", err)
	}
	if !strings.Contains(out, "main.go:3: func main()") || !strings.Contains(out, "internal/app.go:3: func app()") {
		t.Errorf("include/exclude output = %s", out)
	}
	if strings.Contains(out, "app_test.go") || strings.Contains(out, "vendor") {
		t.Errorf("include/exclude should skip tests and vendor:\n%s", out)
	}

	// Literal mode treats regex metacharacters as text.
	out, err = runTool(ctx, root, "grep", toolArgs{Pattern: "println(\"hello\")", Literal: true}, false)
	if err != nil {
		t.Fatalf("literal grep: %v", err)
	}
	if !strings.Contains(out, "main.go:4: \tprintln(\"hello\")") {
		t.Errorf("literal output = %s", out)
	}
	if _, err := runTool(ctx, root, "grep", toolArgs{Pattern: "(", Literal: false}, false); err == nil || !strings.Contains(err.Error(), "invalid pattern") {
		t.Errorf("invalid regex error = %v", err)
	}

	// Context lines use '-' separators and include surrounding lines.
	out, err = runTool(ctx, root, "grep", toolArgs{Pattern: "needle\\(\\)", Context: 1, Path: "internal", Include: "*.go"}, false)
	if err != nil {
		t.Fatalf("context grep: %v", err)
	}
	for _, want := range []string{
		"internal/app.go-3- func app() {",
		"internal/app.go:4: \tneedle()",
		"internal/app.go-5- }",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("context output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "internal/app_test.go") || strings.Contains(out, "internal/deep") {
		t.Errorf("path/include filter failed:\n%s", out)
	}

	// Results are capped and deterministic.
	out, err = runTool(ctx, root, "grep", toolArgs{Pattern: "needle", MaxResults: 2}, false)
	if err != nil {
		t.Fatalf("capped grep: %v", err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) < 3 || !strings.Contains(out, "results limited to 2 matches") {
		t.Errorf("capped grep output = %q", out)
	}
	if !strings.HasPrefix(out, "docs/guide.md:3:") {
		t.Errorf("capped grep should start with first sorted match:\n%s", out)
	}

	out, err = runTool(ctx, root, "grep", toolArgs{Pattern: "zzz-no-such-match"}, false)
	if err != nil || out != "no matches found" {
		t.Errorf("no-match grep = %q, %v", out, err)
	}

	if _, err := runTool(ctx, root, "grep", toolArgs{Pattern: "needle", Path: "../outside"}, false); err == nil {
		t.Error("grep should reject path outside root")
	}
}

func TestGlobSortedFilteredAndCapped(t *testing.T) {
	_, root := navFixture(t)
	ctx := context.Background()

	out, err := runTool(ctx, root, "glob", toolArgs{Pattern: "**/*.go"}, false)
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	want := []string{
		"internal/app.go",
		"internal/app_test.go",
		"internal/deep/x.go",
		"main.go",
	}
	if out != strings.Join(want, "\n") {
		t.Errorf("glob **/*.go =\n%s\nwant:\n%s", out, strings.Join(want, "\n"))
	}

	out, err = runTool(ctx, root, "glob", toolArgs{Pattern: "*.md"}, false)
	if err != nil {
		t.Fatalf("glob basenames: %v", err)
	}
	if out != "README.md\ndocs/guide.md" {
		t.Errorf("glob *.md = %q", out)
	}

	out, err = runTool(ctx, root, "glob", toolArgs{Pattern: "*.log"}, false)
	if err != nil {
		t.Fatalf("glob logs: %v", err)
	}
	if out != "important.log" {
		t.Errorf("glob *.log = %q, want only unignored important.log", out)
	}

	out, err = runTool(ctx, root, "glob", toolArgs{Pattern: "**/*.go", MaxResults: 2}, false)
	if err != nil {
		t.Fatalf("capped glob: %v", err)
	}
	if !strings.HasPrefix(out, "internal/app.go\ninternal/app_test.go\n") || !strings.Contains(out, "results limited to 2 files") {
		t.Errorf("capped glob = %q", out)
	}

	out, err = runTool(ctx, root, "glob", toolArgs{Pattern: "**/*.rs"}, false)
	if err != nil || out != "no files matched" {
		t.Errorf("no-match glob = %q, %v", out, err)
	}
}

func TestLSDepthCapsAndFiltering(t *testing.T) {
	_, root := navFixture(t)
	ctx := context.Background()

	out, err := runTool(ctx, root, "ls", toolArgs{}, false)
	if err != nil {
		t.Fatalf("ls: %v", err)
	}
	want := strings.Join([]string{
		"docs/",
		"internal/",
		".gitignore",
		"README.md",
		"binary.bin",
		"important.log",
		"main.go",
	}, "\n")
	if out != want {
		t.Errorf("ls depth 1 =\n%s\nwant:\n%s", out, want)
	}
	for _, reject := range []string{"vendor", "node_modules", "build", "secret", ".git/", "ignored.log", "escape.go"} {
		if strings.Contains(out, reject) {
			t.Errorf("ls should skip %q:\n%s", reject, out)
		}
	}

	out, err = runTool(ctx, root, "ls", toolArgs{Depth: 3}, false)
	if err != nil {
		t.Fatalf("ls depth 3: %v", err)
	}
	for _, wantLine := range []string{"docs/", "  guide.md", "internal/", "  app.go", "  app_test.go", "  deep/", "    x.go"} {
		if !strings.Contains(out, wantLine) {
			t.Errorf("ls depth 2 missing %q:\n%s", wantLine, out)
		}
	}

	out, err = runTool(ctx, root, "ls", toolArgs{Path: "internal"}, false)
	if err != nil {
		t.Fatalf("ls internal: %v", err)
	}
	if out != "internal/\n  deep/\n  app.go\n  app_test.go" {
		t.Errorf("ls internal = %q", out)
	}

	out, err = runTool(ctx, root, "ls", toolArgs{MaxResults: 2}, false)
	if err != nil {
		t.Fatalf("capped ls: %v", err)
	}
	if !strings.HasPrefix(out, "docs/\ninternal/\n") || !strings.Contains(out, "results limited to 2 entries") {
		t.Errorf("capped ls = %q", out)
	}

	out, err = runTool(ctx, root, "ls", toolArgs{Path: "main.go"}, false)
	if err != nil || out != "main.go" {
		t.Errorf("ls file = %q, %v", out, err)
	}
	if _, err := runTool(ctx, root, "ls", toolArgs{Path: "missing"}, false); err == nil {
		t.Error("ls missing path should error")
	}
	if _, err := runTool(ctx, root, "ls", toolArgs{Path: "/etc"}, false); err == nil {
		t.Error("ls absolute path should error")
	}
}

func TestNavigationReadOnlyInPlanModeAndStatusLabels(t *testing.T) {
	_, root := navFixture(t)
	for _, tc := range []struct {
		name string
		args toolArgs
	}{
		{"grep", toolArgs{Pattern: "needle"}},
		{"glob", toolArgs{Pattern: "*.go"}},
		{"ls", toolArgs{}},
	} {
		out, err := runTool(context.Background(), root, tc.name, tc.args, true)
		if err != nil || out == "" {
			t.Errorf("%s in plan mode = %q, %v", tc.name, out, err)
		}
		if target := toolPermissionTarget(tc.name, tc.args); target == "" {
			t.Errorf("%s permission target is empty", tc.name)
		}
		if toolRunningAction(tc.name) == "" || !strings.HasPrefix(toolStatusAction(tc.name+" target"), "Preparing") {
			t.Errorf("%s status labels missing", tc.name)
		}
	}
}
