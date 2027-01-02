package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestAgentPermissionOverridesAndDeny(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	var sent []tea.Msg
	agent := &Agent{
		Root:                root,
		PermissionOverrides: map[string]string{"write:note.txt": "allow"},
		Send:                func(msg tea.Msg) { sent = append(sent, msg) },
	}
	out := agent.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"new"}`))
	if out != "written" {
		t.Fatalf("allowed write output = %q", out)
	}
	for _, msg := range sent {
		if _, ok := msg.(ApprovalMsg); ok {
			t.Error("allowed write should not ask for approval")
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("file content = %q, want new", got)
	}

	denied := &Agent{
		Root:                root,
		PermissionOverrides: map[string]string{"write": "deny"},
		Send:                func(msg tea.Msg) { sent = append(sent, msg) },
	}
	sent = nil
	out = denied.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"nope"}`))
	if !strings.Contains(out, "permission denied") {
		t.Errorf("denied write output = %q", out)
	}
	for _, msg := range sent {
		if _, ok := msg.(ApprovalMsg); ok {
			t.Error("denied write should not ask for approval")
		}
	}
	got, _ = os.ReadFile(path)
	if string(got) != "new" {
		t.Errorf("denied write changed file: %q", got)
	}
}
