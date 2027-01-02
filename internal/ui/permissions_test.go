package ui

import (
	"strings"
	"testing"

	jstore "github.com/josuebrunel/jokod/internal/infra/store"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/testutil"
)

func TestUIApprovalChoiceSelection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	testutil.ClearConfigEnv(t)
	store, err := jstore.NewSessionStore()
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	defer store.Close()

	m := newUITestModel(120, 35)
	m.store = store
	reply := make(chan bool, 1)
	m.Update(app.ApprovalMsg{Prompt: "bash echo hi", Tool: "bash", Target: "echo hi", Reply: reply})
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
	m.Update(app.ApprovalMsg{Prompt: "bash echo hi", Tool: "bash", Target: "echo hi", Reply: reply})
	m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.pending != nil {
		t.Fatal("deny should clear pending")
	}
	if got := <-reply; got {
		t.Fatal("n should deny")
	}

	reply2 := make(chan bool, 1)
	m.Update(app.ApprovalMsg{Prompt: "bash echo hi", Tool: "bash", Target: "echo hi", Reply: reply2})
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if got := <-reply2; !got {
		t.Fatal("y should allow once")
	}
}
