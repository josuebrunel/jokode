package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
)

func testToolCall(name, args string) domain.ToolCall {
	var tc domain.ToolCall
	tc.ID = "call-1"
	tc.Type = "function"
	tc.Function.Name = name
	tc.Function.Arguments = args
	return tc
}

func TestRunToolPlanModeRefusesWriteAndEdit(t *testing.T) {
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

	ctx := context.Background()
	if _, err := runTool(ctx, root, "write", toolArgs{Path: "note.txt", Content: "new"}, true); err == nil || !strings.Contains(err.Error(), "plan mode") {
		t.Errorf("plan mode write err = %v", err)
	}
	if _, err := runTool(ctx, root, "edit", toolArgs{Path: "note.txt", Old: "old", New: "new"}, true); err == nil || !strings.Contains(err.Error(), "plan mode") {
		t.Errorf("plan mode edit err = %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("file changed in plan mode: %q", got)
	}

	read, err := runTool(ctx, root, "read", toolArgs{Path: "note.txt"}, true)
	if err != nil {
		t.Fatalf("plan mode read err = %v", err)
	}
	if !strings.Contains(read, "old") {
		t.Errorf("plan mode read = %q", read)
	}
}

func TestAgentCallPlanModeRefusesWriteWithoutApproval(t *testing.T) {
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
		Root:     root,
		PlanMode: true,
		Send:     func(msg tea.Msg) { sent = append(sent, msg) },
	}
	out := agent.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"new"}`))
	if !strings.Contains(out, "not allowed in plan mode") {
		t.Errorf("plan mode write output = %q", out)
	}
	for _, msg := range sent {
		if _, ok := msg.(ApprovalMsg); ok {
			t.Errorf("plan mode write should not ask for approval")
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("file changed in plan mode: %q", got)
	}
}

func TestAgentCallPlanModeBashAsksApproval(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	var prompt string
	agent := &Agent{
		Root:     root,
		PlanMode: true,
		Send: func(msg tea.Msg) {
			if approval, ok := msg.(ApprovalMsg); ok {
				prompt = approval.Prompt
				approval.Reply <- false
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"echo should-not-run"}`))
	if !strings.Contains(prompt, "Plan mode") {
		t.Errorf("plan mode bash approval prompt = %q", prompt)
	}
	if out != "the user denied this call" {
		t.Errorf("denied bash output = %q", out)
	}
}

func TestAgentCallBuildModeAllowsByDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	approved := false
	agent := &Agent{
		Root: root,
		Send: func(msg tea.Msg) {
			if approval, ok := msg.(ApprovalMsg); ok {
				approved = true
				approval.Reply <- true
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"new"}`))
	if approved {
		t.Error("build mode write should be allowed without approval by default")
	}
	if out != "written" {
		t.Errorf("build mode write output = %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("file content = %q", got)
	}
}

func TestAgentCallBuildModeExplicitAskStillPrompts(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	approved := false
	agent := &Agent{
		Root:                root,
		PermissionOverrides: map[string]string{"write": "ask"},
		Send: func(msg tea.Msg) {
			if approval, ok := msg.(ApprovalMsg); ok {
				approved = true
				approval.Reply <- true
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"new"}`))
	if !approved {
		t.Error("explicit ask rule should prompt in build mode")
	}
	if out != "written" {
		t.Errorf("write output = %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("file content = %q", got)
	}
}

func TestAgentCallBuildModeBashAllowedByDefault(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	asked := false
	agent := &Agent{
		Root: root,
		Send: func(msg tea.Msg) {
			if approval, ok := msg.(ApprovalMsg); ok {
				asked = true
				approval.Reply <- true
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"echo hi"}`))
	if asked {
		t.Error("build mode bash should not ask by default")
	}
	if !strings.Contains(out, "hi") {
		t.Errorf("bash output = %q", out)
	}
}
