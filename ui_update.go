package main

import (
	"fmt"
	"strings"
	"time"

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
		m.render()
		return m, nil
	case tickMsg:
		if int(msg) != m.run || m.cancel == nil {
			return m, nil
		}
		m.frame++
		return m, m.tick()
	case deltaMsg:
		m.chars += len(msg)
		m.phase = phaseResponding
		m.finalizeThought()
		m.add("assistant", string(msg))
		return m, nil
	case phaseMsg:
		m.phase = msg.phase
		if msg.phase != phaseTool {
			m.toolAction, m.toolDetail, m.toolTail = "", "", ""
		}
		m.updateViewHeight()
		return m, nil
	case toolMsg:
		m.phase = phaseTool
		m.toolAction = toolStatusAction(string(msg))
		m.toolDetail, m.toolTail = "", ""
		m.finalizeThought()
		m.add("tool", string(msg))
		return m, nil
	case toolStartMsg:
		m.phase = phaseTool
		if action := toolRunningAction(msg.name); action != "" {
			m.toolAction = action
		}
		if msg.name == "bash" {
			m.toolDetail = msg.detail
		} else {
			m.toolDetail = ""
		}
		m.toolTail = ""
		m.updateViewHeight()
		return m, nil
	case toolOutputMsg:
		m.phase = phaseTool
		if msg.name == "bash" {
			m.toolTail = msg.line
			m.updateViewHeight()
		}
		return m, nil
	case toolEndMsg:
		m.toolTail = ""
		m.updateViewHeight()
		return m, nil
	case thoughtMsg:
		m.phase = phaseThinking
		m.finalizeThought()
		m.blocks = append(m.blocks, block{kind: "thought", started: time.Now()})
		m.render()
		return m, nil
	case thoughtDeltaMsg:
		m.phase = phaseThinking
		m.chars += len(msg)
		m.appendThought(string(msg))
		return m, nil
	case steerAppliedMsg:
		applied := 0
		for i := range m.blocks {
			if applied >= msg.count {
				break
			}
			if m.blocks[i].kind == "user" && m.blocks[i].queued {
				m.blocks[i].queued = false
				applied++
			}
		}
		if applied > 0 {
			m.render()
		}
		return m, nil
	case usageMsg:
		m.usage = msg
		if msg.output > 0 {
			m.runOutput += msg.output
		}
		m.runCost += m.turnCost()
		if msg.prompt != 0 || msg.cached != 0 || msg.output != 0 {
			m.sessionUsage.prompt += msg.prompt
			m.sessionUsage.cached += msg.cached
			m.sessionUsage.cacheWrite += msg.cacheWrite
			m.sessionUsage.output += msg.output
			m.sessionUsage.total = m.sessionUsage.prompt + m.sessionUsage.output
		}
		return m, nil
	case approvalMsg:
		m.pending = &msg
		m.approvalIdx = 0
		m.render()
		m.view.GotoBottom()
		return m, nil
	case compactionMsg:
		m.add("meta", "Auto-compacted: "+msg.result.Message())
		return m, nil
	case warnMsg:
		m.add("warn", string(msg))
		return m, nil
	case doneMsg:
		m.finalizeThought()
		m.cancel()
		m.cancel, m.pending = nil, nil
		m.toolDetail, m.toolTail = "", ""
		if msg.err != nil {
			m.add("warn", "error: "+msg.err.Error())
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
		detail := m.displayModelName() + " · " + formatCost(m.runCost) + " · " + formatRunStats(elapsed, tokens)
		m.blocks = append(m.blocks, block{kind: "runmeta", text: detail, mode: modeLabel})
		m.render()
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
				m.render()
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
			m.picker.appendText(strings.ReplaceAll(clean(msg.Content), "\n", " "))
			return m, nil
		}
		if m.listPicker != nil {
			m.listPicker.appendText(strings.ReplaceAll(clean(msg.Content), "\n", " "))
			return m, nil
		}
	case imagePasteMsg:
		if msg.err != nil {
			m.notice = imagePasteFailure(msg.err)
			m.render()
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
			m.render()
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
			m.render()
			return m, nil
		case len(matches) > 0 && key == "down":
			m.completeIdx = (m.completeIdx + 1) % len(matches)
			m.render()
			return m, nil
		case key == "up":
			if m.browseHistory(-1) {
				m.updateViewHeight()
				m.render()
				return m, nil
			}
		case key == "down":
			if m.browseHistory(1) {
				m.updateViewHeight()
				m.render()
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
			m.render()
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
				m.render()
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
			m.add("meta", fmt.Sprintf("Switched to %s mode", mode))
			m.render()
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
			m.render()
		}
	}
	if m.input.Height() != oldHeight {
		m.updateViewHeight()
		m.render()
	}
	return m, cmd
}

// ---------------------------------------------------------------- view
