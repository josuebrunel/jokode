package app

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestBashGuardPermissionPrecedence(t *testing.T) {
	project := testutil.NewProject(t, nil)
	store := testutil.NewStore(t)
	if err := store.SetPermissionRule("bash", "rm -rf allowed-by-rule", "allow"); err != nil {
		t.Fatalf("SetPermissionRule: %v", err)
	}
	agent := &Agent{
		Root:      project.Root,
		Store:     store,
		BashGuard: domain.MustNewBashGuard(domain.BashGuardDeny, nil),
	}
	if action, reason := agent.permissionDecision("bash", "rm -rf x"); action != "deny" || reason != "dangerous bash pattern" {
		t.Errorf("guard deny decision = %q/%q", action, reason)
	}
	agent.PermissionOverrides = map[string]string{"bash:rm -rf x": "allow"}
	if action, reason := agent.permissionDecision("bash", "rm -rf x"); action != "allow" || reason != "cli override" {
		t.Errorf("cli override decision = %q/%q", action, reason)
	}
	agent.PermissionOverrides = nil
	if action, reason := agent.permissionDecision("bash", "rm -rf allowed-by-rule"); action != "allow" || reason != "permission rule" {
		t.Errorf("saved rule decision = %q/%q", action, reason)
	}
	if action, reason := agent.permissionDecision("bash", "git status"); action != "allow" || reason != "build mode default" {
		t.Errorf("safe bash decision = %q/%q", action, reason)
	}
}

func TestDangerousBashPromptsByDefault(t *testing.T) {
	project := testutil.NewProject(t, nil)
	var prompt string
	var approvals int
	ran := false
	agent := &Agent{
		Root: project.Root,
		toolRunner: func(ctx context.Context, name string, args toolArgs) (string, error) {
			ran = true
			return "ran", nil
		},
		Send: func(msg tea.Msg) {
			if approval, ok := msg.(ApprovalMsg); ok {
				approvals++
				prompt = approval.Prompt
				approval.Reply <- false
			}
		},
	}
	out := agent.call(context.Background(), testToolCall("bash", `{"command":"rm -rf tmp"}`))
	if out != "the user denied this call" {
		t.Errorf("output = %q, want denied", out)
	}
	if approvals != 1 || !strings.Contains(prompt, "Guardrail") || !strings.Contains(prompt, "not sandboxed") {
		t.Errorf("approval prompt = %q (approvals=%d)", prompt, approvals)
	}
	if ran {
		t.Error("dangerous command ran after denial")
	}
}

func TestDangerousBashGuardDenyAndOverride(t *testing.T) {
	project := testutil.NewProject(t, nil)
	ran := false
	agent := &Agent{
		Root:      project.Root,
		BashGuard: domain.MustNewBashGuard(domain.BashGuardDeny, []string{`kubectl\s+delete`}),
		toolRunner: func(ctx context.Context, name string, args toolArgs) (string, error) {
			ran = true
			return "ran", nil
		},
		Send: func(tea.Msg) {},
	}
	tc := testToolCall("bash", `{"command":"kubectl delete ns prod"}`)
	out := agent.call(context.Background(), tc)
	if !strings.Contains(out, "permission denied for bash") || !strings.Contains(out, "dangerous command pattern") {
		t.Errorf("denied output = %q", out)
	}
	if ran {
		t.Error("denied dangerous command ran")
	}
	agent.PermissionOverrides = map[string]string{"bash": "allow"}
	out = agent.call(context.Background(), tc)
	if out != "ran" || !ran {
		t.Errorf("explicit allow output = %q, ran=%v", out, ran)
	}
}
