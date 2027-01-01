package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func bufioReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }

func TestPermissionRulesPersist(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	if got := store.PermissionRule("bash", "ls"); got != "ask" {
		t.Fatalf("default bash permission = %q, want ask", got)
	}
	if err := store.SetPermissionRule("bash", "ls", "allow"); err != nil {
		t.Fatalf("SetPermissionRule: %v", err)
	}
	if got := store.PermissionRule("bash", "ls"); got != "allow" {
		t.Errorf("bash ls permission = %q, want allow", got)
	}
	if got := store.PermissionRule("bash", "rm -rf /"); got != "ask" {
		t.Errorf("other bash command permission = %q, want ask", got)
	}
	if err := store.SetPermissionRule("write", "", "deny"); err != nil {
		t.Fatalf("SetPermissionRule tool deny: %v", err)
	}
	if got := store.PermissionRule("write", "any.txt"); got != "deny" {
		t.Errorf("write permission = %q, want deny", got)
	}
	cfg := readConfigJSON(t, store.ConfigPath())
	if cfg.Permissions["bash:ls"] != "allow" || cfg.Permissions["write"] != "deny" {
		t.Errorf("config permissions = %+v", cfg.Permissions)
	}
	if err := store.SetPermissionRule("bash", "", "allow"); err != nil {
		t.Fatalf("tool allow: %v", err)
	}
	if got := store.PermissionRule("bash", "anything"); got != "allow" {
		t.Errorf("tool-level allow = %q, want allow", got)
	}
	if err := store.SetPermissionRule("bash", "ls", "ask"); err != nil {
		t.Fatalf("exact ask override: %v", err)
	}
	if got := store.PermissionRule("bash", "ls"); got != "ask" {
		t.Errorf("explicit ask override = %q, want ask", got)
	}
	if got := store.PermissionRule("bash", "anything"); got != "allow" {
		t.Errorf("other bash command = %q, want tool allow", got)
	}
	if err := store.SetPermissionRule("write", "", "bogus"); err == nil {
		t.Error("expected invalid permission action error")
	}
}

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
		root:                root,
		permissionOverrides: map[string]string{"write:note.txt": "allow"},
		send:                func(msg tea.Msg) { sent = append(sent, msg) },
	}
	out := agent.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"new"}`))
	if out != "written" {
		t.Fatalf("allowed write output = %q", out)
	}
	for _, msg := range sent {
		if _, ok := msg.(approvalMsg); ok {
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
		root:                root,
		permissionOverrides: map[string]string{"write": "deny"},
		send:                func(msg tea.Msg) { sent = append(sent, msg) },
	}
	sent = nil
	out = denied.call(context.Background(), testToolCall("write", `{"path":"note.txt","content":"nope"}`))
	if !strings.Contains(out, "permission denied") {
		t.Errorf("denied write output = %q", out)
	}
	for _, msg := range sent {
		if _, ok := msg.(approvalMsg); ok {
			t.Error("denied write should not ask for approval")
		}
	}
	got, _ = os.ReadFile(path)
	if string(got) != "new" {
		t.Errorf("denied write changed file: %q", got)
	}
}

func TestParsePermissionFlagsAndCommand(t *testing.T) {
	opts, err := parseArgs([]string{"run", "--allow", "bash", "--allow", "write:note.txt", "--deny", "edit", "do it"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if opts.permissions["bash"] != "allow" || opts.permissions["write:note.txt"] != "allow" || opts.permissions["edit"] != "deny" {
		t.Errorf("permissions = %+v", opts.permissions)
	}
	if _, err := parseArgs([]string{"--allow", "bash", "--deny", "bash"}); err == nil {
		t.Error("expected conflicting permission error")
	}

	opts, err = parseArgs([]string{"permissions", "allow", "bash:git status"})
	if err != nil || opts.command != cmdPermissions || opts.permissionAct != "allow" || opts.permissionRule != "bash:git status" {
		t.Errorf("permissions allow parse = %+v, %v", opts, err)
	}
	opts, err = parseArgs([]string{"permissions"})
	if err != nil || opts.command != cmdPermissions || opts.permissionAct != "list" {
		t.Errorf("permissions default parse = %+v, %v", opts, err)
	}
	if _, err := parseArgs([]string{"permissions", "allow"}); err == nil {
		t.Error("expected permissions argument error")
	}
}

func TestWritePermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	var buf bytes.Buffer
	if err := writePermissions(&buf, store); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "No custom permission rules") {
		t.Errorf("empty permissions output = %q", buf.String())
	}
	if err := store.SetPermissionRule("bash", "ls", "allow"); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := writePermissions(&buf, store); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "bash:ls") || !strings.Contains(buf.String(), "allow") {
		t.Errorf("permissions output = %q", buf.String())
	}
}

func TestPromptHeadlessApprovalChoices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	msg := approvalMsg{prompt: "bash echo hi", tool: "bash", target: "echo hi"}
	cases := []struct {
		name      string
		input     string
		want      bool
		wantRule  string
		wantLabel string
	}{
		{"allow once", "1\n", true, "", "Permission required: bash"},
		{"always allow", "2\n", true, "allow", "1) Allow once"},
		{"deny", "3\n", false, "", "3) Deny"},
		{"invalid then deny", "wat\nn\n", false, "", "Enter 1, 2, or 3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_ = store.SetPermissionRule("bash", "echo hi", "ask")
			var buf bytes.Buffer
			got := promptHeadlessApproval(&msg, bufioReader(tc.input), &buf, store)
			if got != tc.want {
				t.Errorf("approval = %v, want %v (output=%s)", got, tc.want, buf.String())
			}
			if !strings.Contains(buf.String(), tc.wantLabel) {
				t.Errorf("prompt output missing %q:\n%s", tc.wantLabel, buf.String())
			}
			action := store.PermissionRule("bash", "echo hi")
			if tc.wantRule == "" && action != "ask" {
				t.Errorf("rule saved unexpectedly: %q", action)
			}
			if tc.wantRule != "" && action != tc.wantRule {
				t.Errorf("rule = %q, want %q", action, tc.wantRule)
			}
		})
	}
}

func TestUIApprovalChoiceSelection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	m := newUITestModel(120, 35)
	m.store = store
	reply := make(chan bool, 1)
	m.Update(approvalMsg{prompt: "bash echo hi", tool: "bash", target: "echo hi", reply: reply})
	if m.pending == nil {
		t.Fatal("approval should be pending")
	}
	content := ansi.Strip(m.view.GetContent())
	for _, want := range []string{"Permission required · bash", "Allow once", "Always allow", "Deny"} {
		if !strings.Contains(content, want) {
			t.Errorf("approval view missing %q:\n%s", want, content)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.approvalIdx != 1 {
		t.Fatalf("approval index = %d, want 1 after down", m.approvalIdx)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.pending != nil {
		t.Fatal("pending should clear after selection")
	}
	if got := <-reply; !got {
		t.Fatal("always allow should approve")
	}
	if got := store.PermissionRule("bash", "echo hi"); got != "allow" {
		t.Errorf("saved permission = %q, want allow", got)
	}
}

func TestUIApprovalQuickKeys(t *testing.T) {
	m := newUITestModel(120, 35)
	reply := make(chan bool, 1)
	m.Update(approvalMsg{prompt: "bash echo hi", tool: "bash", target: "echo hi", reply: reply})
	m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.pending != nil {
		t.Fatal("deny should clear pending")
	}
	if got := <-reply; got {
		t.Fatal("n should deny")
	}

	reply2 := make(chan bool, 1)
	m.Update(approvalMsg{prompt: "bash echo hi", tool: "bash", target: "echo hi", reply: reply2})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if got := <-reply2; !got {
		t.Fatal("y should allow once")
	}
}
