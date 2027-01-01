package main

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestStatusTextChangesWithAction(t *testing.T) {
	m := newUITestModel(120, 35)
	m.modelName = "DeepSeek V4.1 Flash 1214 Free"
	m.cancel = func() {}
	m.started = time.Now()
	m.run = 1
	m.agent.model = "deepseek-v4.1-flash-free"

	check := func(want string) {
		t.Helper()
		got := ansi.Strip(m.waiting())
		if !strings.Contains(got, want) {
			t.Fatalf("status = %q, want substring %q", got, want)
		}
	}

	m.phase = phaseWaiting
	check("Waiting for DeepSeek V4.1 Flash 1214 Free…")
	check("esc to interrupt")

	m.Update(thoughtMsg{})
	check("Thinking…")

	m.Update(deltaMsg("hello"))
	check("Generating response…")

	m.Update(toolMsg("bash ls -la"))
	check("Preparing shell command…")

	baseHeight := m.view.Height()
	m.Update(toolStartMsg{name: "bash", detail: "ls -la"})
	check("Running shell…")
	check("$ ls -la")
	if m.view.Height() != baseHeight-1 {
		t.Errorf("status detail should reserve one line: got %d, want %d", m.view.Height(), baseHeight-1)
	}

	m.Update(phaseMsg{phase: phaseWaiting})
	check("Waiting for DeepSeek V4.1 Flash 1214 Free…")
	if strings.Contains(ansi.Strip(m.waiting()), "$ ls -la") {
		t.Errorf("shell detail should clear on next phase: %q", ansi.Strip(m.waiting()))
	}
	if m.view.Height() != baseHeight {
		t.Errorf("view height should restore after shell detail clears: got %d, want %d", m.view.Height(), baseHeight)
	}
}

func TestToolStatusActions(t *testing.T) {
	cases := []struct {
		summary string
		want    string
	}{
		{"bash ls", "Preparing shell command…"},
		{"write note.txt", "Preparing file write…"},
		{"edit main.go", "Preparing file edit…"},
		{"read main.go", "Reading file…"},
		{"search query", "Searching the web…"},
		{"fetch https://example.com", "Fetching page…"},
		{"mcp server tool", "Preparing tool call…"},
		{"custom thing", "Preparing custom…"},
		{"", "Preparing tool call…"},
	}
	for _, tc := range cases {
		if got := toolStatusAction(tc.summary); got != tc.want {
			t.Errorf("toolStatusAction(%q) = %q, want %q", tc.summary, got, tc.want)
		}
	}
}

func TestBashCallSendsStartStatusAfterApproval(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	var msgs []tea.Msg
	agent := &Agent{
		root:                root,
		permissionOverrides: map[string]string{"bash": "ask"},
		send: func(msg tea.Msg) {
			msgs = append(msgs, msg)
			if approval, ok := msg.(approvalMsg); ok {
				approval.reply <- true
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"echo hi"}`))
	if !strings.Contains(out, "hi") {
		t.Fatalf("bash output = %q", out)
	}
	approvalIdx, startIdx := -1, -1
	var start *toolStartMsg
	for i, msg := range msgs {
		switch v := msg.(type) {
		case approvalMsg:
			approvalIdx = i
		case toolStartMsg:
			startIdx = i
			cp := v
			start = &cp
		}
	}
	if approvalIdx < 0 || start == nil {
		t.Fatalf("messages = %+v, want approval then toolStartMsg", msgs)
	}
	if startIdx < approvalIdx {
		t.Errorf("toolStartMsg index %d before approval index %d", startIdx, approvalIdx)
	}
	if start.name != "bash" || start.detail != "echo hi" {
		t.Errorf("toolStartMsg = %+v", *start)
	}
}

func TestModelDisplayNameFromCatalog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	clearConfigEnv(t)
	store, err := NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	got := store.ModelDisplayName("opencode", "deepseek-v4.1-flash-free")
	if got != "DeepSeek V4.1 Flash 1214 Free" {
		t.Fatalf("ModelDisplayName = %q", got)
	}
	agent := &Agent{store: store, provider: "opencode", model: "deepseek-v4.1-flash-free"}
	m := newModel(agent)
	if m.modelName != "DeepSeek V4.1 Flash 1214 Free" {
		t.Errorf("newModel modelName = %q", m.modelName)
	}
	if fallback := newModel(&Agent{model: "custom-model"}).modelName; fallback != "custom-model" {
		t.Errorf("fallback modelName = %q, want custom-model", fallback)
	}
}
