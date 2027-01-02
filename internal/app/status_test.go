package app

import (
	"context"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestBashCallSendsStartStatusAfterApproval(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()

	var msgs []tea.Msg
	agent := &Agent{
		Root:                root,
		PermissionOverrides: map[string]string{"bash": "ask"},
		Send: func(msg tea.Msg) {
			msgs = append(msgs, msg)
			if approval, ok := msg.(ApprovalMsg); ok {
				approval.Reply <- true
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"echo hi"}`))
	if !strings.Contains(out, "hi") {
		t.Fatalf("bash output = %q", out)
	}
	approvalIdx, startIdx := -1, -1
	var start *ToolStartMsg
	for i, msg := range msgs {
		switch v := msg.(type) {
		case ApprovalMsg:
			approvalIdx = i
		case ToolStartMsg:
			startIdx = i
			cp := v
			start = &cp
		}
	}
	if approvalIdx < 0 || start == nil {
		t.Fatalf("messages = %+v, want approval then ToolStartMsg", msgs)
	}
	if startIdx < approvalIdx {
		t.Errorf("ToolStartMsg index %d before approval index %d", startIdx, approvalIdx)
	}
	if start.Name != "bash" || start.Detail != "echo hi" {
		t.Errorf("ToolStartMsg = %+v", *start)
	}
}
