package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/josuebrunel/jokod/internal/app"
)

func TestClickCollapsedSummaryExpandsDetails(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(app.ThoughtMsg{})
	m.Update(app.ThoughtDeltaMsg("secret plan"))
	m.Update(app.ToolMsg("bash echo hi"))
	m.Render()

	rows := strings.Split(ansi.Strip(m.view.View()), "\n")
	summaryRow := -1
	for i, row := range rows {
		if strings.Contains(row, "+ 1 command, 1 thought") {
			summaryRow = i
			break
		}
	}
	if summaryRow < 0 {
		t.Fatalf("collapsed summary not found in view:\n%s", ansi.Strip(m.view.View()))
	}
	m.Update(tea.MouseClickMsg{X: 4, Y: summaryRow, Button: tea.MouseLeft})
	if !m.expanded {
		t.Fatal("clicking + should expand details")
	}
	if m.sel.active {
		t.Error("clicking + should not start text selection")
	}
	content := ansi.Strip(m.view.GetContent())
	for _, want := range []string{"Thought:", "secret plan", "bash echo hi"} {
		if !strings.Contains(content, want) {
			t.Errorf("expanded content missing %q:\n%s", want, content)
		}
	}
}
