package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func toolSchemaByName(t *testing.T, name string) map[string]any {
	t.Helper()
	for _, raw := range tools {
		fn, ok := raw.(map[string]any)["function"].(map[string]any)
		if !ok || fn["name"] != name {
			continue
		}
		params, ok := fn["parameters"].(map[string]any)
		if !ok {
			t.Fatalf("%s parameters missing", name)
		}
		return params
	}
	t.Fatalf("tool %q not found", name)
	return nil
}

func requiredSet(t *testing.T, schema map[string]any) map[string]bool {
	t.Helper()
	req, ok := schema["required"].([]string)
	if !ok {
		t.Fatalf("required missing or wrong type: %T", schema["required"])
	}
	set := map[string]bool{}
	for _, r := range req {
		set[r] = true
	}
	return set
}

func propType(t *testing.T, schema map[string]any, name string) string {
	t.Helper()
	props := schema["properties"].(map[string]any)
	p, ok := props[name].(map[string]any)
	if !ok {
		t.Fatalf("property %q missing", name)
	}
	typ, _ := p["type"].(string)
	return typ
}

func TestToolSchemasUseExpectedTypesAndRequirements(t *testing.T) {
	read := toolSchemaByName(t, "read")
	req := requiredSet(t, read)
	if len(req) != 1 || !req["path"] {
		t.Errorf("read required = %v, want only path", req)
	}
	if got := propType(t, read, "offset"); got != "integer" {
		t.Errorf("read offset type = %q, want integer", got)
	}
	if got := propType(t, read, "limit"); got != "integer" {
		t.Errorf("read limit type = %q, want integer", got)
	}

	fetch := toolSchemaByName(t, "fetch")
	req = requiredSet(t, fetch)
	if len(req) != 1 || !req["url"] {
		t.Errorf("fetch required = %v, want only url", req)
	}
	if got := propType(t, fetch, "url"); got != "string" {
		t.Errorf("fetch url type = %q, want string", got)
	}
	if got := propType(t, fetch, "query"); got != "string" {
		t.Errorf("fetch query type = %q, want string", got)
	}
	if got := propType(t, fetch, "offset"); got != "integer" {
		t.Errorf("fetch offset type = %q, want integer", got)
	}

	search := toolSchemaByName(t, "search")
	req = requiredSet(t, search)
	if len(req) != 1 || !req["query"] {
		t.Errorf("search required = %v, want only query", req)
	}

	edit := toolSchemaByName(t, "edit")
	req = requiredSet(t, edit)
	for _, want := range []string{"path", "old", "new"} {
		if !req[want] {
			t.Errorf("edit required missing %q: %v", want, req)
		}
	}
	for _, name := range []string{"read", "write", "edit", "apply_patch", "grep", "glob", "ls", "bash", "search", "fetch"} {
		schema := toolSchemaByName(t, name)
		props := schema["properties"].(map[string]any)
		for r := range requiredSet(t, schema) {
			if _, ok := props[r]; !ok {
				t.Errorf("%s required %q missing from properties", name, r)
			}
		}
	}
}

func TestReadUnmarshalsPagedArguments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour\nfive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	var args toolArgs
	if err := json.Unmarshal([]byte(`{"path":"note.txt","offset":2,"limit":2}`), &args); err != nil {
		t.Fatalf("unmarshal read args: %v", err)
	}
	out, err := runTool(context.Background(), root, "read", args, false)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(out, "three") || !strings.Contains(out, "four") {
		t.Errorf("paged read missing requested lines:\n%s", out)
	}
	if strings.Contains(out, "one") || strings.Contains(out, "five") {
		t.Errorf("paged read should not include lines outside page:\n%s", out)
	}
}

func TestFetchUnmarshalsURLQueryOffset(t *testing.T) {
	var args toolArgs
	if err := json.Unmarshal([]byte(`{"url":"https://example.com/page","query":"needle","offset":42}`), &args); err != nil {
		t.Fatalf("unmarshal fetch args: %v", err)
	}
	if args.URL != "https://example.com/page" || args.Query != "needle" || args.Offset != 42 {
		t.Errorf("fetch args = %+v", args)
	}
	if got := toolPermissionTarget("fetch", args); got != "https://example.com/page" {
		t.Errorf("fetch permission target = %q", got)
	}
}

func TestEditMatchesMultiLineText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "multi.txt")
	if err := os.WriteFile(path, []byte("alpha\nbeta\ngamma\nbeta\ngamma\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	_, err = runTool(context.Background(), root, "edit", toolArgs{Path: "multi.txt", Old: "beta\ngamma", New: "delta"}, false)
	if err == nil {
		t.Fatal("duplicate multi-line old text should fail")
	}
	if !strings.Contains(err.Error(), "matches 2 times") || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "line 4") {
		t.Errorf("duplicate error = %v", err)
	}

	if err := os.WriteFile(path, []byte("alpha\nbeta\ngamma\nomega\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runTool(context.Background(), root, "edit", toolArgs{Path: "multi.txt", Old: "beta\ngamma", New: "delta"}, false)
	if err != nil {
		t.Fatalf("multi-line edit: %v", err)
	}
	if out != "edited" {
		t.Errorf("edit output = %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\ndelta\nomega\n" {
		t.Errorf("edited file = %q", got)
	}

	_, err = runTool(context.Background(), root, "edit", toolArgs{Path: "multi.txt", Old: "missing\ntext", New: "x"}, false)
	if err == nil || !strings.Contains(err.Error(), "old text not found") {
		t.Errorf("missing multi-line error = %v", err)
	}
}
