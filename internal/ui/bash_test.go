package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
)

func TestTUIStreamsBashTail(t *testing.T) {
	agent := &app.Agent{Model: "test-model", ContextLimit: 1000, BashTimeout: 10 * time.Second}
	m := NewModel(agent, nil)
	m.width, m.height = 120, 35
	m.cancel = func() {}
	m.started = time.Now()
	m.Update(app.ToolMsg("bash make test"))
	m.Update(app.ToolStartMsg{Name: "bash", Detail: "make test"})
	base := m.view.Height()
	m.Update(app.ToolOutputMsg{Name: "bash", Line: "PASS ok"})
	if m.view.Height() != base-1 {
		t.Errorf("stream tail should reserve one line: got %d, want %d", m.view.Height(), base-1)
	}
	view := ansi.Strip(m.waiting())
	if !strings.Contains(view, "$ make test") || !strings.Contains(view, "PASS ok") {
		t.Errorf("waiting status missing command/tail: %q", view)
	}
	m.Update(app.ToolEndMsg{Name: "bash"})
	if m.toolTail != "" {
		t.Errorf("toolEnd should clear tail, got %q", m.toolTail)
	}
	if strings.Contains(ansi.Strip(m.waiting()), "PASS ok") {
		t.Errorf("tail still visible after toolEnd: %q", ansi.Strip(m.waiting()))
	}
	m.Update(app.ToolOutputMsg{Name: "bash", Line: "late"})
	m.Update(app.PhaseMsg{Phase: app.PhaseWaiting})
	if m.toolTail != "" {
		t.Errorf("phase change should clear tail, got %q", m.toolTail)
	}
}
