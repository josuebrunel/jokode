package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func patchFixture(t *testing.T, files map[string]string) (string, *os.Root) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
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

func TestApplyPatchSchemaArgsAndTarget(t *testing.T) {
	schema := toolSchemaByName(t, "apply_patch")
	req := requiredSet(t, schema)
	if len(req) != 1 || !req["edits"] {
		t.Errorf("apply_patch required = %v, want only edits", req)
	}
	props := schema["properties"].(map[string]any)
	editsProp, ok := props["edits"].(map[string]any)
	if !ok || editsProp["type"] != "array" {
		t.Fatalf("apply_patch edits schema = %#v", props["edits"])
	}
	items, ok := editsProp["items"].(map[string]any)
	if !ok || items["type"] != "object" {
		t.Fatalf("apply_patch items = %#v", editsProp["items"])
	}
	itemSchema := map[string]any{
		"required":   items["required"],
		"properties": items["properties"],
	}
	for _, name := range []string{"path", "old", "new"} {
		if got := propType(t, itemSchema, name); got != "string" {
			t.Errorf("apply_patch item %s type = %q, want string", name, got)
		}
	}
	itemReq := requiredSet(t, itemSchema)
	if len(itemReq) != 3 || !itemReq["path"] || !itemReq["old"] || !itemReq["new"] {
		t.Errorf("apply_patch item required = %v", itemReq)
	}

	var args toolArgs
	raw := `{"edits":[{"path":"a.txt","old":"a","new":"b"},{"path":"b.txt","old":"c","new":"d"},{"path":"a.txt","old":"b","new":"c"}]}`
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatalf("unmarshal args: %v", err)
	}
	if len(args.Edits) != 3 || args.Edits[0].Path != "a.txt" || args.Edits[2].New != "c" {
		t.Errorf("edits = %+v", args.Edits)
	}
	if got := toolPermissionTarget("apply_patch", args); got != "a.txt, b.txt" {
		t.Errorf("apply_patch target = %q, want a.txt, b.txt", got)
	}
	if got := toolRunningAction("apply_patch"); got != "Applying patch…" {
		t.Errorf("apply_patch running action = %q", got)
	}
	if got := toolStatusAction("apply_patch a.txt"); got != "Preparing patch…" {
		t.Errorf("apply_patch status action = %q", got)
	}
}

func TestApplyPatchMultipleFilesAndHunks(t *testing.T) {
	dir, root := patchFixture(t, map[string]string{
		"a.txt": "alpha\nbeta\ngamma\ndelta\n",
		"b.txt": "one\ntwo\nthree\n",
	})
	args := toolArgs{Edits: []patchEdit{
		{Path: "a.txt", Old: "alpha\nbeta", New: "ALPHA\nBETA"},
		{Path: "b.txt", Old: "two", New: "TWO"},
		{Path: "a.txt", Old: "gamma", New: "GAMMA"},
	}}
	out, err := runTool(context.Background(), root, "apply_patch", args, false)
	if err != nil {
		t.Fatalf("apply_patch: %v", err)
	}
	if out != "applied 3 edits across 2 files: a.txt, b.txt" {
		t.Errorf("apply_patch output = %q", out)
	}
	gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(gotA) != "ALPHA\nBETA\nGAMMA\ndelta\n" {
		t.Errorf("a.txt = %q", gotA)
	}
	gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
	if string(gotB) != "one\nTWO\nthree\n" {
		t.Errorf("b.txt = %q", gotB)
	}
}

func TestApplyPatchContextMismatchIsAtomic(t *testing.T) {
	dir, root := patchFixture(t, map[string]string{
		"a.txt": "alpha\nbeta\n",
		"b.txt": "one\ntwo\n",
	})
	args := toolArgs{Edits: []patchEdit{
		{Path: "a.txt", Old: "alpha", New: "ALPHA"},
		{Path: "b.txt", Old: "missing", New: "X"},
	}}
	_, err := runTool(context.Background(), root, "apply_patch", args, false)
	if err == nil {
		t.Fatal("expected context mismatch error")
	}
	if !strings.Contains(err.Error(), "edit 2 (b.txt)") || !strings.Contains(err.Error(), "old text not found") {
		t.Errorf("error = %v", err)
	}
	gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
	if string(gotA) != "alpha\nbeta\n" || string(gotB) != "one\ntwo\n" {
		t.Errorf("files changed after failed validation: a=%q b=%q", gotA, gotB)
	}
}

func TestApplyPatchDuplicateContextReportsLinesAndChangesNothing(t *testing.T) {
	dir, root := patchFixture(t, map[string]string{
		"a.txt": "same\nmiddle\nsame\n",
	})
	args := toolArgs{Edits: []patchEdit{{Path: "a.txt", Old: "same", New: "changed"}}}
	_, err := runTool(context.Background(), root, "apply_patch", args, false)
	if err == nil {
		t.Fatal("expected duplicate match error")
	}
	for _, want := range []string{"edit 1 (a.txt)", "matches 2 times", "line 1", "line 3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(got) != "same\nmiddle\nsame\n" {
		t.Errorf("file changed after duplicate match: %q", got)
	}
}

func TestApplyPatchRollsBackOnWriteFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write read-only files")
	}
	dir, root := patchFixture(t, map[string]string{
		"a.txt": "alpha\n",
		"b.txt": "beta\n",
	})
	bPath := filepath.Join(dir, "b.txt")
	if err := os.Chmod(bPath, 0o400); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(bPath, 0o600) })

	args := toolArgs{Edits: []patchEdit{
		{Path: "a.txt", Old: "alpha", New: "ALPHA"},
		{Path: "b.txt", Old: "beta", New: "BETA"},
	}}
	_, err := runTool(context.Background(), root, "apply_patch", args, false)
	if err == nil {
		t.Fatal("expected write failure on read-only file")
	}
	if !strings.Contains(err.Error(), "rollback") && !strings.Contains(err.Error(), "rolled back") {
		t.Errorf("error = %v, want rollback context", err)
	}
	gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	gotB, _ := os.ReadFile(bPath)
	if string(gotA) != "alpha\n" {
		t.Errorf("a.txt not rolled back: %q", gotA)
	}
	if string(gotB) != "beta\n" {
		t.Errorf("b.txt changed unexpectedly: %q", gotB)
	}
}

func TestApplyPatchPlanModeAndPermissionFlow(t *testing.T) {
	argsJSON := `{"edits":[{"path":"a.txt","old":"alpha","new":"ALPHA"},{"path":"b.txt","old":"beta","new":"BETA"}]}`

	t.Run("plan mode refuses without approval", func(t *testing.T) {
		dir, root := patchFixture(t, map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"})
		approved := false
		agent := &Agent{
			root:     root,
			planMode: true,
			send: func(msg tea.Msg) {
				if _, ok := msg.(approvalMsg); ok {
					approved = true
				}
			},
		}
		out := agent.call(context.Background(), testToolCall("apply_patch", argsJSON))
		if !strings.Contains(out, "apply_patch not allowed in plan mode") {
			t.Errorf("plan mode output = %q", out)
		}
		if approved {
			t.Error("plan mode apply_patch should not ask for approval")
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
		if string(gotA) != "alpha\n" || string(gotB) != "beta\n" {
			t.Errorf("plan mode changed files: a=%q b=%q", gotA, gotB)
		}
		if _, err := runTool(context.Background(), root, "apply_patch", toolArgs{Edits: []patchEdit{{Path: "a.txt", Old: "alpha", New: "X"}}}, true); err == nil || !strings.Contains(err.Error(), "plan mode") {
			t.Errorf("runTool plan mode error = %v", err)
		}
	})

	t.Run("build mode allows by default", func(t *testing.T) {
		dir, root := patchFixture(t, map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"})
		asked := false
		agent := &Agent{
			root: root,
			send: func(msg tea.Msg) {
				if _, ok := msg.(approvalMsg); ok {
					asked = true
				}
			},
		}
		out := agent.call(context.Background(), testToolCall("apply_patch", argsJSON))
		if asked {
			t.Error("build mode apply_patch should be allowed without approval by default")
		}
		if !strings.Contains(out, "applied 2 edits across 2 files") {
			t.Errorf("output = %q", out)
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
		if string(gotA) != "ALPHA\n" || string(gotB) != "BETA\n" {
			t.Errorf("build mode files: a=%q b=%q", gotA, gotB)
		}
	})

	t.Run("explicit ask previews diff and applies on approval", func(t *testing.T) {
		dir, root := patchFixture(t, map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"})
		var prompt, target string
		asking := false
		agent := &Agent{
			root:                root,
			permissionOverrides: map[string]string{"apply_patch": "ask"},
			send: func(msg tea.Msg) {
				if approval, ok := msg.(approvalMsg); ok {
					asking = true
					prompt = approval.prompt
					target = approval.target
					approval.reply <- true
				}
			},
		}
		out := agent.call(context.Background(), testToolCall("apply_patch", argsJSON))
		if !asking {
			t.Fatal("explicit ask rule should prompt")
		}
		if target != "a.txt, b.txt" {
			t.Errorf("approval target = %q", target)
		}
		for _, want := range []string{"apply_patch: 2 edit(s) across 2 file(s)", "--- a.txt", "+++ a.txt", "-alpha", "+ALPHA", "--- b.txt", "-beta", "+BETA"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("preview missing %q:\n%s", want, prompt)
			}
		}
		if !strings.Contains(out, "applied 2 edits across 2 files") {
			t.Errorf("approved output = %q", out)
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
		if string(gotA) != "ALPHA\n" || string(gotB) != "BETA\n" {
			t.Errorf("approved files: a=%q b=%q", gotA, gotB)
		}
	})

	t.Run("explicit ask deny changes nothing", func(t *testing.T) {
		dir, root := patchFixture(t, map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"})
		agent := &Agent{
			root:                root,
			permissionOverrides: map[string]string{"apply_patch": "ask"},
			send: func(msg tea.Msg) {
				if approval, ok := msg.(approvalMsg); ok {
					approval.reply <- false
				}
			},
		}
		out := agent.call(context.Background(), testToolCall("apply_patch", argsJSON))
		if out != "the user denied this call" {
			t.Errorf("denied output = %q", out)
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
		if string(gotA) != "alpha\n" || string(gotB) != "beta\n" {
			t.Errorf("denied call changed files: a=%q b=%q", gotA, gotB)
		}
	})

	t.Run("explicit deny refuses without preview", func(t *testing.T) {
		dir, root := patchFixture(t, map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"})
		asked := false
		agent := &Agent{
			root:                root,
			permissionOverrides: map[string]string{"apply_patch": "deny"},
			send: func(msg tea.Msg) {
				if _, ok := msg.(approvalMsg); ok {
					asked = true
				}
			},
		}
		out := agent.call(context.Background(), testToolCall("apply_patch", argsJSON))
		if out != "permission denied for apply_patch" {
			t.Errorf("deny output = %q", out)
		}
		if asked {
			t.Error("deny rule should not ask for approval")
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b.txt"))
		if string(gotA) != "alpha\n" || string(gotB) != "beta\n" {
			t.Errorf("denied call changed files: a=%q b=%q", gotA, gotB)
		}
	})

	t.Run("invalid patch returns error before approval prompt", func(t *testing.T) {
		_, root := patchFixture(t, map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"})
		asked := false
		agent := &Agent{
			root:                root,
			permissionOverrides: map[string]string{"apply_patch": "ask"},
			send: func(msg tea.Msg) {
				if _, ok := msg.(approvalMsg); ok {
					asked = true
				}
			},
		}
		bad := `{"edits":[{"path":"a.txt","old":"missing","new":"X"}]}`
		out := agent.call(context.Background(), testToolCall("apply_patch", bad))
		if asked {
			t.Error("invalid patch should fail before asking for approval")
		}
		if !strings.Contains(out, "old text not found") {
			t.Errorf("invalid patch output = %q", out)
		}
	})
}
