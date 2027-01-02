package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/format"

	"charm.land/lipgloss/v2"
)

func (m *model) waiting() string {
	switch {
	case m.pending != nil:
		return warn.Render("Waiting for your decision: ↑/↓ select · enter confirm")
	case m.cancel != nil:
		line := lipgloss.NewStyle().Foreground(blue).Render(spinner[m.frame%len(spinner)]) +
			text.Render(" "+m.statusText()) +
			muted.Render(fmt.Sprintf(" (%ds · ↓ ~%s tokens · esc to interrupt)",
				int(time.Since(m.started).Seconds()), format.Kilo(m.chars/4)))
		if detail := m.statusDetail(); detail != "" {
			line += "\n" + muted.Render("$ "+format.Short(detail, max(m.mainW()-2, 10)))
			if m.toolTail != "" {
				line += "\n" + muted.Render("  ↳ "+format.Short(m.toolTail, max(m.mainW()-4, 10)))
			}
		}
		return line
	case m.notice != "":
		return muted.Render(m.notice)
	}
	return ""
}

func (m *model) displayModelName() string {
	if m.modelName != "" {
		return m.modelName
	}
	if m.agent != nil {
		return m.agent.Model
	}
	return ""
}

func formatRunStats(elapsed time.Duration, tokens int) string {
	secs := elapsed.Seconds()
	if secs < 0 {
		secs = 0
	}
	rate := 0.0
	if secs > 0 {
		rate = float64(tokens) / secs
	}
	return fmt.Sprintf("%.1fs · %.1f tok/s", secs, rate)
}

func (m *model) statusDetail() string {
	if m.phase != app.PhaseTool || m.toolDetail == "" {
		return ""
	}
	return m.toolDetail
}

func toolRunningAction(name string) string {
	switch name {
	case "bash":
		return "Running shell…"
	case "read":
		return "Reading file…"
	case "write":
		return "Writing file…"
	case "edit":
		return "Applying edit…"
	case "apply_patch":
		return "Applying patch…"
	case "grep":
		return "Searching files…"
	case "glob":
		return "Finding files…"
	case "ls":
		return "Listing files…"
	case "search":
		return "Searching the web…"
	case "fetch":
		return "Fetching page…"
	case "mcp":
		return "Running tool…"
	default:
		return ""
	}
}

func (m *model) statusText() string {
	switch m.phase {
	case app.PhaseThinking:
		return "Thinking…"
	case app.PhaseResponding:
		return "Generating response…"
	case app.PhaseTool:
		if m.toolAction != "" {
			return m.toolAction
		}
		return "Preparing tool call…"
	default:
		return "Waiting for " + format.Short(m.displayModelName(), m.mainW()/2) + "…"
	}
}

func toolStatusAction(summary string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(summary), " ")
	switch name {
	case "bash":
		return "Preparing shell command…"
	case "write":
		return "Preparing file write…"
	case "edit":
		return "Preparing file edit…"
	case "apply_patch":
		return "Preparing patch…"
	case "grep":
		return "Preparing file search…"
	case "glob":
		return "Preparing file glob…"
	case "ls":
		return "Preparing directory listing…"
	case "read":
		return "Reading file…"
	case "search":
		return "Searching the web…"
	case "fetch":
		return "Fetching page…"
	case "mcp":
		return "Preparing tool call…"
	default:
		if name == "" {
			return "Preparing tool call…"
		}
		return "Preparing " + name + "…"
	}
}
