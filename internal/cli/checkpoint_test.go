package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/josuebrunel/jokod/internal/app"
)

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
	if _, err := app.CreateCheckpoint(root, cwd, "sess", 1); err != nil {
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
