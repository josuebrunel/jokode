package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/format"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) collapsedSummaryAt(y int) bool {
	if m.expanded || y < 0 {
		return false
	}
	rows := strings.Split(ansi.Strip(m.view.View()), "\n")
	if y >= len(rows) {
		return false
	}
	line := strings.TrimLeft(rows[y], " ")
	if !strings.HasPrefix(line, "+ ") {
		return false
	}
	return strings.Contains(line, "thought") || strings.Contains(line, "command")
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.MaxHeight = m.maxPromptHeight()
		m.input.SetWidth(m.mainW() - 5) // bar plus padding
		m.view.SetWidth(m.mainW())
		m.view.SetHeight(max(msg.Height-9, 1))
		m.Render()
		return m, nil
	case tickMsg:
		if int(msg) != m.run || m.cancel == nil {
			return m, nil
		}
		m.frame++
		return m, m.tick()
	case app.DeltaMsg:
		m.chars += len(msg)
		m.phase = app.PhaseResponding
		m.finalizeThought()
		m.Add("assistant", string(msg))
		return m, nil
	case app.PhaseMsg:
		m.phase = msg.Phase
		if msg.Phase != app.PhaseTool {
			m.toolAction, m.toolDetail, m.toolTail = "", "", ""
		}
		m.updateViewHeight()
		return m, nil
	case app.ToolMsg:
		m.phase = app.PhaseTool
		m.toolAction = toolStatusAction(string(msg))
		m.toolDetail, m.toolTail = "", ""
		m.finalizeThought()
		m.Add("tool", string(msg))
		return m, nil
	case app.ToolStartMsg:
		m.phase = app.PhaseTool
		if action := toolRunningAction(msg.Name); action != "" {
			m.toolAction = action
		}
		if msg.Name == "bash" {
			m.toolDetail = msg.Detail
		} else {
			m.toolDetail = ""
		}
		m.toolTail = ""
		m.updateViewHeight()
		return m, nil
	case app.ToolOutputMsg:
		m.phase = app.PhaseTool
		if msg.Name == "bash" {
			m.toolTail = msg.Line
			m.updateViewHeight()
		}
		return m, nil
	case app.ToolEndMsg:
		m.toolTail = ""
		m.updateViewHeight()
		return m, nil
	case app.ThoughtMsg:
		m.phase = app.PhaseThinking
		m.finalizeThought()
		m.blocks = append(m.blocks, block{kind: "thought", started: time.Now()})
		m.Render()
		return m, nil
	case app.ThoughtDeltaMsg:
		m.phase = app.PhaseThinking
		m.chars += len(msg)
		m.appendThought(string(msg))
		return m, nil
	case app.SteerAppliedMsg:
		applied := 0
		for i := range m.blocks {
			if applied >= msg.Count {
				break
			}
			if m.blocks[i].kind == "user" && m.blocks[i].queued {
				m.blocks[i].queued = false
				applied++
			}
		}
		if applied > 0 {
			m.Render()
		}
		return m, nil
	case app.UsageMsg:
		m.usage = msg
		if msg.Output > 0 {
			m.runOutput += msg.Output
		}
		m.runCost += m.turnCost()
		if msg.Prompt != 0 || msg.Cached != 0 || msg.Output != 0 {
			m.sessionUsage.Prompt += msg.Prompt
			m.sessionUsage.Cached += msg.Cached
			m.sessionUsage.CacheWrite += msg.CacheWrite
			m.sessionUsage.Output += msg.Output
			m.sessionUsage.Total = m.sessionUsage.Prompt + m.sessionUsage.Output
		}
		return m, nil
	case app.ApprovalMsg:
		m.pending = &msg
		m.approvalIdx = 0
		m.Render()
		m.view.GotoBottom()
		return m, nil
	case app.CompactionMsg:
		m.Add("meta", "Auto-compacted: "+msg.Result.Message())
		return m, nil
	case app.WarnMsg:
		m.Add("warn", string(msg))
		return m, nil
	case app.DoneMsg:
		m.finalizeThought()
		m.cancel()
		m.cancel, m.pending = nil, nil
		m.toolDetail, m.toolTail = "", ""
		if msg.Err != nil {
			m.Add("warn", "error: "+msg.Err.Error())
		}
		elapsed := time.Duration(0)
		if !m.started.IsZero() {
			elapsed = time.Since(m.started)
		}
		tokens := m.runOutput
		if tokens <= 0 {
			tokens = m.chars / 4
		}
		modeLabel, _ := m.modeLabelColor()
		detail := m.displayModelName() + " · " + domain.FormatCost(m.runCost) + " · " + formatRunStats(elapsed, tokens)
		m.blocks = append(m.blocks, block{kind: "runmeta", text: detail, mode: modeLabel})
		m.Render()
		return m, nil
	case tea.MouseWheelMsg:
		m.clearSelection()
		m.notice = ""
		m.view, cmd = m.view.Update(msg)
		return m, cmd
	case tea.MouseClickMsg:
		if (m.picker != nil && m.picker.open) || m.variantPicker != nil || m.listPicker != nil || m.keyPrompt != nil {
			return m, nil
		}
		m.notice = ""
		if msg.Button == tea.MouseLeft && m.pointInViewport(msg.X, msg.Y) {
			if m.collapsedSummaryAt(msg.Y) {
				m.expanded = !m.expanded
				m.Render()
				return m, nil
			}
			pos := m.clampViewportPoint(msg.X, msg.Y)
			m.sel = textSelection{active: true, dragging: true, anchor: pos, cursor: pos}
		} else {
			m.clearSelection()
		}
		return m, nil
	case tea.MouseMotionMsg:
		if m.sel.dragging {
			m.sel.cursor = m.clampViewportPoint(msg.X, msg.Y)
		}
		return m, nil
	case tea.MouseReleaseMsg:
		if m.sel.dragging {
			m.sel.cursor = m.clampViewportPoint(msg.X, msg.Y)
			m.sel.dragging = false
			text := m.selectionText()
			if m.sel.anchor == m.sel.cursor || text == "" {
				m.clearSelection()
				return m, nil
			}
			m.notice = "Copied selection to clipboard"
			return m, copyToClipboard(text)
		}
		return m, nil
	case tea.PasteMsg:
		m.notice = ""
		m.clearSelection()
		if m.variantPicker != nil {
			return m, nil
		}
		if m.keyPrompt != nil {
			m.pasteAPIKey(msg.Content)
			return m, nil
		}
		if m.picker != nil && m.picker.open {
			m.picker.appendText(strings.ReplaceAll(format.Clean(msg.Content), "\n", " "))
			return m, nil
		}
		if m.listPicker != nil {
			m.listPicker.appendText(strings.ReplaceAll(format.Clean(msg.Content), "\n", " "))
			return m, nil
		}
	case imagePasteMsg:
		if msg.err != nil {
			m.notice = imagePasteFailure(msg.err)
			m.Render()
			return m, nil
		}
		if msg.path != "" {
			oldHeight := m.input.Height()
			m.input.InsertString(msg.path)
			m.input.MoveToEnd()
			if m.input.Height() != oldHeight {
				m.updateViewHeight()
			}
			m.notice = "Pasted image: " + msg.path
			m.Render()
		}
		return m, nil
	case clipboardReadErrMsg:
		if m.keyPrompt != nil {
			m.keyPrompt.err = "Clipboard paste failed: " + msg.err.Error()
		} else if m.picker != nil && m.picker.open {
			m.picker.err = "Clipboard paste failed: " + msg.err.Error()
		} else if m.listPicker != nil {
			m.listPicker.err = "Clipboard paste failed: " + msg.err.Error()
		}
		return m, nil
	case tea.KeyPressMsg:
		m.notice = ""
		m.clearSelection()
		if m.keyPrompt != nil {
			if msg.String() == "ctrl+c" {
				if m.cancel != nil {
					m.cancel()
				}
				return m, tea.Quit
			}
			return m, m.handleKeyPromptKey(msg.String(), msg.Text)
		}
		if m.variantPicker != nil {
			if msg.String() == "ctrl+c" {
				if m.cancel != nil {
					m.cancel()
				}
				return m, tea.Quit
			}
			return m, m.handleVariantPickerKey(msg.String())
		}
		if m.picker != nil && m.picker.open {
			if msg.String() == "ctrl+c" {
				if m.cancel != nil {
					m.cancel()
				}
				return m, tea.Quit
			}
			return m, m.handlePickerKey(msg.String(), msg.Text)
		}
		if m.listPicker != nil {
			if msg.String() == "ctrl+c" {
				if m.cancel != nil {
					m.cancel()
				}
				return m, tea.Quit
			}
			return m, m.handleListPickerKey(msg.String(), msg.Text)
		}
		if m.pending != nil {
			if msg.String() == "ctrl+c" {
				if m.cancel != nil {
					m.cancel()
				}
				return m, tea.Quit
			}
			m.handleApprovalKey(msg.String())
			return m, nil
		}
		matches := m.completions()
		switch key := msg.String(); {
		case key == "ctrl+v" || key == "super+v":
			return m, pastePromptFromClipboard()
		case key == "ctrl+c":
			if m.cancel != nil {
				m.cancel()
			}
			return m, tea.Quit
		case len(matches) > 0 && key == "up":
			m.completeIdx = (m.completeIdx - 1 + len(matches)) % len(matches)
			m.Render()
			return m, nil
		case len(matches) > 0 && key == "down":
			m.completeIdx = (m.completeIdx + 1) % len(matches)
			m.Render()
			return m, nil
		case key == "up":
			if m.browseHistory(-1) {
				m.updateViewHeight()
				m.Render()
				return m, nil
			}
		case key == "down":
			if m.browseHistory(1) {
				m.updateViewHeight()
				m.Render()
				return m, nil
			}
		case len(matches) > 0 && key == "tab":
			m.applyCompletion(matches[m.completeIdx], false)
			return m, nil
		case len(matches) > 0 && key == "enter":
			c := matches[m.completeIdx]
			if c.takesArg {
				m.applyCompletion(c, false)
				return m, nil
			}
			m.input.SetValue(c.name)
			m.input.MoveToEnd()
			m.completeIdx, m.completeDismissed = 0, false
			return m, m.submit()
		case key == "pgup" || key == "pgdown":
			m.view, cmd = m.view.Update(msg)
			return m, cmd
		case key == "ctrl+o":
			m.expanded = !m.expanded
			m.Render()
			return m, nil
		case key == "esc":
			if len(matches) > 0 {
				m.completeDismissed = true
				m.updateViewHeight()
				return m, nil
			}
			if m.cancel != nil {
				m.cancel()
				m.pending = nil
				m.Render()
			}
			return m, nil
		case key == "tab":
			if m.cancel != nil {
				return m, nil
			}
			m.planMode = !m.planMode
			mode := "Build"
			if m.planMode {
				mode = "Plan"
			}
			m.Add("meta", fmt.Sprintf("Switched to %s mode", mode))
			m.Render()
			return m, nil
		case key == "enter":
			return m, m.submit()
		}
	}
	oldInput := m.input.Value()
	oldHeight := m.input.Height()
	m.input, cmd = m.input.Update(msg)
	if m.input.Value() != oldInput {
		m.resetHistoryNavigation()
		hadMenu := len(commandMatches(oldInput)) > 0 && !m.completeDismissed
		m.completeIdx = 0
		m.completeDismissed = false
		m.updateViewHeight()
		if hadMenu != (len(m.completions()) > 0) {
			m.Render()
		}
	}
	if m.input.Height() != oldHeight {
		m.updateViewHeight()
		m.Render()
	}
	return m, cmd
}

// ---------------------------------------------------------------- view
