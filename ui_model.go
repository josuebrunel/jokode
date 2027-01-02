package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ---------------------------------------------------------------- model

type block struct {
	kind     string // user, assistant, tool, thought, meta, runmeta, warn
	text     string
	mode     string        // optional mode label for runmeta
	started  time.Time     // when an open thought block started
	duration time.Duration // completed thought duration
	queued   bool          // user prompt waiting to be injected into the active run
}

type selectionPos struct {
	row, col int
}

type textSelection struct {
	active   bool
	dragging bool
	anchor   selectionPos
	cursor   selectionPos
}

type tickMsg int // carries the run number, so old tickers die

type commandInfo struct {
	name     string
	desc     string
	takesArg bool
}

var approvalChoices = []string{"Allow once", "Always allow", "Deny"}

var slashCommands = []commandInfo{
	{name: "/clear", desc: "Clear history"},
	{name: "/compact", desc: "Prune history now"},
	{name: "/copy", desc: "Copy last response"},
	{name: "/init", desc: "Initialize a new session"},
	{name: "/undo", desc: "Restore last workspace checkpoint"},
	{name: "/provider", desc: "Pick or switch providers"},
	{name: "/models", desc: "Open model picker"},
	{name: "/variant", desc: "Pick or set reasoning variant"},
	{name: "/sessions", desc: "Pick a saved session"},
	{name: "/resume", desc: "Resume a session (or pick one)", takesArg: true},
	{name: "/search", desc: "Search message history", takesArg: true},
	{name: "/exit", desc: "Exit the application"},
	{name: "/quit", desc: "Exit the application"},
}

type model struct {
	agent         *Agent
	store         *SessionStore
	view          viewport.Model
	input         textarea.Model
	blocks        []block
	pending       *approvalMsg
	approvalIdx   int
	cancel        context.CancelFunc // non-nil while the agent is running
	expanded      bool               // show tool calls instead of a summary
	planMode      bool               // plan mode: read-only, no write/edit
	phase         string             // current run activity for the status line
	toolAction    string             // status text for the active tool call
	toolDetail    string             // active shell command shown under the status line
	toolTail      string             // latest streamed output line for the active shell command
	modelName     string             // display name of the active model
	runOutput     int                // output tokens accumulated this run
	runCost       float64            // estimated cost accumulated this run
	picker        *modelPicker
	variantPicker *variantPicker
	listPicker    *listPicker
	keyPrompt     *apiKeyPrompt
	sel           textSelection
	notice        string

	completeIdx       int
	completeDismissed bool
	inputHistory      []string
	historyIdx        int
	historyDraft      string

	width, height int
	title, where  string
	limit         int // context window, for the "% used" figure
	usage         usageMsg
	sessionUsage  usageMsg // accumulated session tokens
	run, frame    int
	started       time.Time
	chars         int // streamed this run, for the live token estimate
}

func where() string {
	dir, _ := os.Getwd()
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(dir, home) {
		dir = "~" + strings.TrimPrefix(dir, home)
	}
	if b, err := exec.Command("git", "branch", "--show-current").Output(); err == nil {
		dir += ":" + strings.TrimSpace(string(b))
	}
	return clean(dir)
}

func newModel(a *Agent) *model {
	ta := textarea.New()
	ta.Prompt = ""
	ta.Placeholder = "Ask anything..."
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.DynamicHeight = true
	ta.MinHeight = 2
	ta.MaxHeight = 12
	ta.MaxContentHeight = 10000
	ta.SetHeight(2)
	ta.KeyMap.InsertNewline.SetKeys("ctrl+j")

	bg := lipgloss.NewStyle().Background(field)
	styles := textarea.DefaultDarkStyles()
	for _, s := range []*textarea.StyleState{&styles.Focused, &styles.Blurred} {
		s.Base, s.CursorLine, s.EndOfBuffer, s.Prompt = bg, bg, bg, bg
		s.Text = bg.Foreground(fg)
		s.Placeholder = bg.Foreground(dim)
	}
	ta.SetStyles(styles)
	ta.Focus()

	limit := 0
	if a != nil {
		limit = a.contextLimit
	}
	if limit <= 0 {
		limit, _ = strconv.Atoi(os.Getenv("CONTEXT"))
	}
	if limit <= 0 {
		limit = defaultContextLimit
	}
	vp := viewport.New()
	vp.SoftWrap = true
	m := &model{agent: a, store: a.store, view: vp, input: ta, title: "New session", where: where(), limit: limit, phase: phaseWaiting}
	m.refreshModelName()
	return m
}

func (m *model) refreshModelName() {
	name := ""
	if m.store != nil && m.agent != nil {
		name = m.store.ModelDisplayName(m.agent.provider, m.agent.model)
	}
	if name == "" && m.agent != nil {
		name = m.agent.model
	}
	m.modelName = name
	if m.agent != nil && m.agent.contextLimit > 0 {
		m.limit = m.agent.contextLimit
	}
}

func (m *model) modelPricing() ModelPricing {
	if m.agent == nil {
		return ModelPricing{}
	}
	return m.agent.pricing
}

func (m *model) turnCost() float64 {
	if m.usage.cost != 0 {
		return m.usage.cost
	}
	return m.modelPricing().EstimateCost(
		m.usage.prompt, m.usage.cached, m.usage.cacheWrite, m.usage.output).Total
}

func (m *model) sessionCost() float64 {
	return m.modelPricing().EstimateCost(
		m.sessionUsage.prompt, m.sessionUsage.cached, m.sessionUsage.cacheWrite, m.sessionUsage.output).Total
}

func (m *model) contextUsedTokens() int {
	if m.usage.prompt > 0 || m.usage.output > 0 {
		return m.usage.prompt + m.usage.output
	}
	if m.agent != nil {
		return m.agent.contextTokens()
	}
	return m.sessionUsage.total
}

func (m *model) budgetCaps() BudgetCaps {
	if m.agent == nil {
		return BudgetCaps{}
	}
	return m.agent.budgetCaps()
}

func stripModeNote(content string) string {
	for _, prefix := range []string{"[Build mode]\n", "[Plan mode (read-only)]\n"} {
		if strings.HasPrefix(content, prefix) {
			return strings.TrimPrefix(content, prefix)
		}
	}
	return content
}

func userPromptsFromMessages(messages []Message) []string {
	var prompts []string
	for _, msg := range messages {
		if msg.Role != "user" {
			continue
		}
		prompt := strings.TrimSpace(stripModeNote(msg.Content))
		if prompt != "" {
			prompts = append(prompts, prompt)
		}
	}
	return prompts
}

func (m *model) resetHistoryNavigation() {
	m.historyIdx = len(m.inputHistory)
	m.historyDraft = ""
}

func (m *model) recordInputHistory(prompt string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	m.inputHistory = append(m.inputHistory, prompt)
	m.resetHistoryNavigation()
}

func (m *model) setInputFromHistory(value string) {
	m.input.SetValue(value)
	m.input.MoveToEnd()
	m.completeIdx = 0
	m.completeDismissed = false
}

func (m *model) browseHistory(delta int) bool {
	if len(m.inputHistory) == 0 {
		return false
	}
	if m.historyIdx < 0 || m.historyIdx > len(m.inputHistory) {
		m.resetHistoryNavigation()
	}
	if delta < 0 {
		if m.historyIdx == len(m.inputHistory) {
			m.historyDraft = m.input.Value()
			m.historyIdx = len(m.inputHistory) - 1
		} else if m.historyIdx > 0 {
			m.historyIdx--
		}
		m.setInputFromHistory(m.inputHistory[m.historyIdx])
		return true
	}
	if delta > 0 {
		if m.historyIdx >= len(m.inputHistory) {
			return false
		}
		m.historyIdx++
		if m.historyIdx >= len(m.inputHistory) {
			m.historyIdx = len(m.inputHistory)
			draft := m.historyDraft
			m.historyDraft = ""
			m.setInputFromHistory(draft)
		} else {
			m.setInputFromHistory(m.inputHistory[m.historyIdx])
		}
		return true
	}
	return false
}

func (m *model) Init() tea.Cmd { return textarea.Blink }

func (m *model) sideW() int {
	if m.width < 100 {
		return 0 // hide the sidebar on narrow terminals
	}
	return sideWidth
}

// mainW is the chat column, minus a two cell margin on each side.
func (m *model) mainW() int { return max(m.width-m.sideW()-4, 20) }

func commandMatches(input string) []commandInfo {
	v := strings.ToLower(input)
	if !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \t\n") {
		return nil
	}
	var matches []commandInfo
	for _, c := range slashCommands {
		if strings.HasPrefix(c.name, v) {
			matches = append(matches, c)
		}
	}
	return matches
}

func (m *model) completions() []commandInfo {
	if m.completeDismissed {
		return nil
	}
	matches := commandMatches(m.input.Value())
	if len(matches) == 0 {
		return nil
	}
	if m.completeIdx >= len(matches) {
		m.completeIdx = len(matches) - 1
	}
	if m.completeIdx < 0 {
		m.completeIdx = 0
	}
	return matches
}

func (m *model) applyCompletion(c commandInfo, keepMenu bool) {
	val := c.name
	if c.takesArg {
		val += " "
	}
	m.input.SetValue(val)
	m.input.MoveToEnd()
	m.completeIdx = 0
	m.completeDismissed = !keepMenu
	m.render()
}

func (m *model) completionView() string {
	matches := m.completions()
	if len(matches) == 0 {
		return ""
	}
	idx := m.completeIdx
	if idx < 0 || idx >= len(matches) {
		idx = 0
	}
	nameW := 10
	for _, c := range matches {
		if len(c.name) > nameW {
			nameW = len(c.name)
		}
	}
	selected := lipgloss.NewStyle().
		Background(lipgloss.Color("#2b4a7a")).
		Foreground(fg).
		Bold(true).
		Width(m.mainW())
	lines := make([]string, 0, len(matches))
	for i, c := range matches {
		name := fmt.Sprintf("%-*s", nameW, c.name)
		if i == idx {
			lines = append(lines, selected.Render(" "+name+"  "+c.desc))
		} else {
			lines = append(lines, text.Render(" "+name)+muted.Render("  "+c.desc))
		}
	}
	return strings.Join(lines, "\n")
}

func (m *model) maxPromptHeight() int {
	return max(m.height-12, 4)
}

func (m *model) updateViewHeight() {
	extra := 0
	if m.statusDetail() != "" {
		extra = 1
		if m.toolTail != "" {
			extra = 2
		}
	}
	if promptExtra := m.input.Height() - 2; promptExtra > 0 {
		extra += promptExtra
	}
	h := max(m.height-9-extra, 1)
	if n := len(m.completions()); n > 0 {
		h = max(m.height-9-extra-n, 1)
	}
	m.view.SetHeight(h)
}

func (m *model) queuedStart() int {
	i := len(m.blocks)
	for i > 0 && m.blocks[i-1].kind == "user" && m.blocks[i-1].queued {
		i--
	}
	return i
}

func (m *model) insertBlockAt(idx int, b block) {
	m.blocks = append(m.blocks, block{})
	copy(m.blocks[idx+1:], m.blocks[idx:])
	m.blocks[idx] = b
}

func (m *model) add(kind, s string) {
	s = clean(s)
	cut := m.queuedStart()
	if kind == "assistant" && cut > 0 && m.blocks[cut-1].kind == kind {
		m.blocks[cut-1].text += s
	} else if kind == "user" {
		m.blocks = append(m.blocks, block{kind: kind, text: s})
	} else if cut < len(m.blocks) {
		m.insertBlockAt(cut, block{kind: kind, text: s})
	} else {
		m.blocks = append(m.blocks, block{kind: kind, text: s})
	}
	m.render()
}

func (m *model) appendThought(s string) {
	s = clean(s)
	if s == "" {
		return
	}
	cut := m.queuedStart()
	if cut > 0 && m.blocks[cut-1].kind == "thought" && !m.blocks[cut-1].started.IsZero() {
		m.blocks[cut-1].text += s
	} else if cut < len(m.blocks) {
		m.insertBlockAt(cut, block{kind: "thought", text: s, started: time.Now()})
	} else {
		m.blocks = append(m.blocks, block{kind: "thought", text: s, started: time.Now()})
	}
	m.render()
}

func (m *model) finalizeThought() {
	idx := m.queuedStart() - 1
	if idx < 0 {
		return
	}
	b := &m.blocks[idx]
	if b.kind != "thought" || b.started.IsZero() {
		return
	}
	b.duration = time.Since(b.started)
	b.started = time.Time{}
}

// render rebuilds the transcript. Runs of tool calls and thoughts fold into
// one "+ 16 commands, 4 thoughts" line unless expanded.
func (m *model) render() {
	m.clearSelection()
	follow := m.view.AtBottom()
	var out []string
	var tools, thoughts int
	flush := func() {
		var parts []string
		if tools > 0 {
			if tools == 1 {
				parts = append(parts, "1 command")
			} else {
				parts = append(parts, fmt.Sprintf("%d commands", tools))
			}
		}
		if thoughts > 0 {
			if thoughts == 1 {
				parts = append(parts, "1 thought")
			} else {
				parts = append(parts, fmt.Sprintf("%d thoughts", thoughts))
			}
		}
		if len(parts) > 0 {
			out = append(out, muted.Render("  + "+strings.Join(parts, ", ")))
		}
		tools, thoughts = 0, 0
	}
	for _, b := range m.blocks {
		switch {
		case b.kind == "tool" && !m.expanded:
			tools++
			continue
		case b.kind == "thought" && !m.expanded:
			thoughts++
			continue
		}
		flush()
		switch b.kind {
		case "user":
			accent := blue
			if b.queued {
				accent = orange
			}
			out = append(out, leftBar("#161616", m.mainW(), accent).Padding(1, 2).Foreground(fg).Render(b.text))
		case "tool":
			out = append(out, muted.Render("  $ "+b.text))
		case "meta":
			out = append(out, muted.Render("  "+b.text))
		case "runmeta":
			accent := red
			if b.mode == "Plan" {
				accent = blue
			}
			label := lipgloss.NewStyle().Foreground(accent).Render(b.mode)
			out = append(out, muted.Render("  ")+label+muted.Render(" · "+b.text))
		case "thought":
			header := "Thought"
			if b.duration > 0 {
				header += ": " + b.duration.Round(time.Millisecond).String()
			}
			box := lipgloss.NewStyle().
				Border(lipgloss.NormalBorder(), false, false, false, true).
				BorderForeground(lipgloss.Color("#3a3a3a")).
				PaddingLeft(1).
				Width(max(m.mainW()-3, 10)).
				Render(muted.Render(header) + "\n" + muted.Render(b.text))
			out = append(out, box)
		case "assistant":
			formatted := renderAssistantMarkdown(b.text, max(m.mainW()-4, 20))
			out = append(out, lipgloss.NewStyle().PaddingLeft(2).Width(m.mainW()).Render(formatted))
		case "warn":
			out = append(out, warn.Render("  "+b.text))
		default:
			out = append(out, text.PaddingLeft(2).Width(m.mainW()).Render(b.text))
		}
	}
	flush()
	if m.pending != nil {
		out = append(out, m.approvalView())
	}
	m.updateViewHeight()
	m.view.SetContent(strings.Join(out, "\n\n"))
	if follow {
		m.view.GotoBottom()
	}
}
