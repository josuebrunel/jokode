package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestCheckpointCreateAndRestore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	for name, content := range map[string]string{
		"a.txt":                 "one",
		"sub/b.txt":             "two",
		".jokod/out/raw.txt":    "keep",
		"vendor/v.txt":          "keep-vendor",
		"node_modules/pkg/n.js": "keep-module",
		".git/HEAD":             "ref",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "emptydir"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	meta, err := createCheckpoint(root, dir, "sess-1", 2)
	if err != nil {
		t.Fatalf("createCheckpoint: %v", err)
	}
	if meta.SessionID != "sess-1" || meta.Turn != 2 || meta.Files != 2 {
		t.Errorf("meta = %+v, want session sess-1 turn 2 files 2", meta)
	}
	if err := root.WriteFile("a.txt", []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("sub/b.txt"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("created.txt", []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll("newdir/sub", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("newdir/sub/new.txt", []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove("emptydir"); err != nil {
		t.Fatal(err)
	}

	restored, err := undoLatestCheckpoint(root, dir)
	if err != nil {
		t.Fatalf("undoLatestCheckpoint: %v", err)
	}
	if restored.ID != meta.ID {
		t.Errorf("restored id = %q, want %q", restored.ID, meta.ID)
	}
	for rel, want := range map[string]string{
		"a.txt":                 "one",
		"sub/b.txt":             "two",
		".jokod/out/raw.txt":    "keep",
		"vendor/v.txt":          "keep-vendor",
		"node_modules/pkg/n.js": "keep-module",
		".git/HEAD":             "ref",
	} {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("restored file %s: %v", rel, err)
		} else if string(got) != want {
			t.Errorf("restored file %s = %q, want %q", rel, got, want)
		}
	}
	for _, gone := range []string{"created.txt", "newdir/sub/new.txt"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("created file %s still exists (err=%v)", gone, err)
		}
	}
	for _, goneDir := range []string{"newdir/sub", "newdir"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(goneDir))); !os.IsNotExist(err) {
			t.Errorf("created dir %s still exists (err=%v)", goneDir, err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, "emptydir"))
	if err != nil || !info.IsDir() {
		t.Errorf("empty directory was not restored: info=%v err=%v", info, err)
	}
	if _, err := undoLatestCheckpoint(root, dir); !errors.Is(err, errNoCheckpoint) {
		t.Errorf("second undo err = %v, want errNoCheckpoint", err)
	}
}

func TestAgentCreatesTurnCheckpointAndUIUndo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := newE2EProject(t, map[string]string{"out.txt": "old\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "write", `{"path":"out.txt","content":"new\n"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("done"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		provider:   "openai",
		baseURL:    fp.server.URL,
		key:        "test",
		model:      "test-model",
		root:       project.root,
		history:    []Message{{Role: "system", Content: "sys"}},
		sessionID:  "sess-checkpoint",
		maxRetries: 0,
		send:       func(tea.Msg) {},
	}
	agent.Run(context.Background(), "write it", false)

	outPath := filepath.Join(project.dir, "out.txt")
	if got, _ := os.ReadFile(outPath); string(got) != "new\n" {
		t.Fatalf("out.txt = %q, want new", got)
	}
	baseDir, err := checkpointBaseDir(project.dir)
	if err != nil {
		t.Fatalf("checkpointBaseDir: %v", err)
	}
	_, meta, err := latestCheckpointDir(baseDir)
	if err != nil {
		t.Fatalf("latestCheckpointDir: %v", err)
	}
	if meta.SessionID != "sess-checkpoint" || meta.Turn != 1 || meta.Files < 1 {
		t.Errorf("checkpoint meta = %+v", meta)
	}

	m := newModel(agent)
	m.handleCommand("/undo")
	if got, _ := os.ReadFile(outPath); string(got) != "old\n" {
		t.Errorf("out.txt after /undo = %q, want old", got)
	}
	if len(m.blocks) == 0 || m.blocks[len(m.blocks)-1].kind != "meta" || !strings.Contains(m.blocks[len(m.blocks)-1].text, "Restored checkpoint") {
		t.Errorf("undo transcript blocks = %+v", m.blocks)
	}
	m.handleCommand("/undo")
	if len(m.blocks) == 0 || m.blocks[len(m.blocks)-1].text != "No checkpoint to undo" {
		t.Errorf("second undo message = %+v", m.blocks)
	}
}

func TestReadOnlyTurnDoesNotCreateCheckpoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := newE2EProject(t, map[string]string{"readme.txt": "hello\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "read", `{"path":"readme.txt"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("done"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		provider:   "openai",
		baseURL:    fp.server.URL,
		key:        "test",
		model:      "test-model",
		root:       project.root,
		history:    []Message{{Role: "system", Content: "sys"}},
		maxRetries: 0,
		send:       func(tea.Msg) {},
	}
	agent.Run(context.Background(), "read it", false)
	baseDir, err := checkpointBaseDir(project.dir)
	if err != nil {
		t.Fatalf("checkpointBaseDir: %v", err)
	}
	if _, _, err := latestCheckpointDir(baseDir); !errors.Is(err, errNoCheckpoint) {
		t.Errorf("read-only turn created a checkpoint: err=%v", err)
	}
}

func TestUndoCommandParseAndRun(t *testing.T) {
	opts, err := parseArgs([]string{"undo"})
	if err != nil || opts.command != cmdUndo {
		t.Fatalf("parseArgs undo = %+v, %v", opts, err)
	}
	if _, err := parseArgs([]string{"undo", "extra"}); err == nil {
		t.Error("undo should reject positional arguments")
	}

	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	root, err := os.OpenRoot(".")
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createCheckpoint(root, cwd, "sess", 1); err != nil {
		t.Fatalf("createCheckpoint: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runUndo(); err != nil {
		t.Fatalf("runUndo: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "note.txt")); string(got) != "before" {
		t.Errorf("note.txt after runUndo = %q, want before", got)
	}
	if err := runUndo(); err == nil || !strings.Contains(err.Error(), "no checkpoints") {
		t.Errorf("second runUndo err = %v, want no checkpoints", err)
	}
}

func TestBashTurnCheckpointUndo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := newE2EProject(t, map[string]string{"out.txt": "old\n"})
	fp := newFakeProvider(t,
		sseHandler(
			toolCallChunk(0, "call_1", "bash", `{"command":"printf 'new\\n' > out.txt"}`),
			finishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		sseHandler(
			contentChunk("done"),
			finishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		provider:   "openai",
		baseURL:    fp.server.URL,
		key:        "test",
		model:      "test-model",
		root:       project.root,
		history:    []Message{{Role: "system", Content: "sys"}},
		maxRetries: 0,
		send:       func(tea.Msg) {},
	}
	agent.Run(context.Background(), "change file", false)
	outPath := filepath.Join(project.dir, "out.txt")
	if got, _ := os.ReadFile(outPath); string(got) != "new\n" {
		t.Fatalf("out.txt = %q, want new", got)
	}
	if _, err := agent.undoLastCheckpoint(); err != nil {
		t.Fatalf("undoLastCheckpoint: %v", err)
	}
	if got, _ := os.ReadFile(outPath); string(got) != "old\n" {
		t.Errorf("out.txt after undo = %q, want old", got)
	}
}
