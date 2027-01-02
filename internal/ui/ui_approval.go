package ui

import (
	"strings"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/format"

	"charm.land/lipgloss/v2"
	"github.com/josuebrunel/jokod/internal/diff"
)

func (m *model) approvalView() string {
	p := m.pending
	if p == nil {
		return ""
	}
	header := "  Permission required"
	if p.Tool != "" {
		header += " · " + p.Tool
	}
	prompt := p.Prompt
	if p.DiffInfo != nil {
		prompt = diff.FormatDiffForApproval(*p.DiffInfo, m.mainW())
	}
	lines := []string{
		warn.Render(header),
		"",
		text.PaddingLeft(2).Width(m.mainW()).Render(format.Clean(prompt)),
		"",
	}
	selected := lipgloss.NewStyle().
		Background(selectBg).
		Foreground(fg).
		Bold(true).
		Width(max(m.mainW()-2, 10))
	for i, choice := range app.ApprovalChoices {
		if i == m.approvalIdx {
			lines = append(lines, selected.Render("  ▸ "+choice))
		} else {
			lines = append(lines, text.Render("    "+choice))
		}
	}
	lines = append(lines, "", muted.Render("  ↑/↓ select · enter confirm · y once · a always · n deny"))
	return strings.Join(lines, "\n")
}

func (m *model) handleApprovalKey(key string) {
	n := len(app.ApprovalChoices)
	switch key {
	case "up", "k":
		m.approvalIdx = (m.approvalIdx - 1 + n) % n
		m.Render()
	case "down", "j", "tab":
		m.approvalIdx = (m.approvalIdx + 1) % n
		m.Render()
	case "1", "y":
		m.confirmApproval(0)
	case "2", "a":
		m.confirmApproval(1)
	case "3", "n", "esc":
		m.confirmApproval(2)
	case "enter":
		idx := m.approvalIdx
		if idx < 0 || idx >= n {
			idx = 0
		}
		m.confirmApproval(idx)
	}
}

func (m *model) confirmApproval(decision int) {
	p := m.pending
	if p == nil {
		return
	}
	if decision < 0 || decision >= len(app.ApprovalChoices) {
		decision = 2
	}
	m.pending = nil
	m.approvalIdx = 0
	var saveErr error
	approved := false
	switch decision {
	case 0:
		approved = true
	case 1:
		approved = true
		if m.store != nil && p.Tool != "" {
			saveErr = m.store.SetPermissionRule(p.Tool, p.Target, "allow")
		}
	}
	if p.Reply != nil {
		p.Reply <- approved
	}
	m.Render()
	if saveErr != nil {
		m.Add("warn", "Failed to save permission: "+saveErr.Error())
	}
}

// ---------------------------------------------------------------- update
