package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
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
	if _, err := undoLatestCheckpoint(root, dir); !errors.Is(err, ErrNoCheckpoint) {
		t.Errorf("second undo err = %v, want ErrNoCheckpoint", err)
	}
}

func TestReadOnlyTurnDoesNotCreateCheckpoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := testutil.NewProject(t, map[string]string{"readme.txt": "hello\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "read", `{"path":"readme.txt"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("done"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		Provider:   "openai",
		BaseURL:    fp.Server.URL,
		Key:        "test",
		Model:      "test-model",
		Root:       project.Root,
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		MaxRetries: 0,
		Send:       func(tea.Msg) {},
	}
	agent.Run(context.Background(), "read it", false)
	baseDir, err := checkpointBaseDir(project.Dir)
	if err != nil {
		t.Fatalf("checkpointBaseDir: %v", err)
	}
	if _, _, err := latestCheckpointDir(baseDir); !errors.Is(err, ErrNoCheckpoint) {
		t.Errorf("read-only turn created a checkpoint: err=%v", err)
	}
}

func TestBashTurnCheckpointUndo(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := testutil.NewProject(t, map[string]string{"out.txt": "old\n"})
	fp := testutil.NewFakeProvider(t,
		testutil.SSEHandler(
			testutil.ToolCallChunk(0, "call_1", "bash", `{"command":"printf 'new\\n' > out.txt"}`),
			testutil.FinishChunk("tool_calls", 10, 0, 5, 15),
			"[DONE]",
		),
		testutil.SSEHandler(
			testutil.ContentChunk("done"),
			testutil.FinishChunk("stop", 10, 0, 5, 15),
			"[DONE]",
		),
	)
	agent := &Agent{
		Provider:   "openai",
		BaseURL:    fp.Server.URL,
		Key:        "test",
		Model:      "test-model",
		Root:       project.Root,
		History:    []domain.Message{{Role: "system", Content: "sys"}},
		MaxRetries: 0,
		Send:       func(tea.Msg) {},
	}
	agent.Run(context.Background(), "change file", false)
	outPath := filepath.Join(project.Dir, "out.txt")
	if got, _ := os.ReadFile(outPath); string(got) != "new\n" {
		t.Fatalf("out.txt = %q, want new", got)
	}
	if _, err := agent.UndoLastCheckpoint(); err != nil {
		t.Fatalf("undoLastCheckpoint: %v", err)
	}
	if got, _ := os.ReadFile(outPath); string(got) != "old\n" {
		t.Errorf("out.txt after undo = %q, want old", got)
	}
}
