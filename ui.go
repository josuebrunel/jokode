package main

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// ---------------------------------------------------------------- theme

var (
	panel    = lipgloss.Color("#161616")
	field    = lipgloss.Color("#1f1f1f")
	fg       = lipgloss.Color("#e6e6e6")
	dim      = lipgloss.Color("#808080")
	blue     = lipgloss.Color("#7aa2f7")
	green    = lipgloss.Color("#9ece6a")
	red      = lipgloss.Color("#f7768e")
	orange   = lipgloss.Color("#ffaa44")
	selectBg = lipgloss.Color("#2b4a7a")

	text           = lipgloss.NewStyle().Foreground(fg)
	muted          = lipgloss.NewStyle().Foreground(dim)
	strong         = lipgloss.NewStyle().Foreground(fg).Bold(true)
	warn           = lipgloss.NewStyle().Foreground(orange).Bold(true)
	selectionStyle = lipgloss.NewStyle().Background(selectBg).Foreground(fg)
)

const sideWidth = 40

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// leftBar is the opencode look: a thick coloured bar on a filled panel.
func leftBar(bg string, width int, accent color.Color) lipgloss.Style {
	c := lipgloss.Color(bg)
	return lipgloss.NewStyle().
		Border(lipgloss.ThickBorder(), false, false, false, true).
		BorderForeground(accent).
		Background(c).
		Width(width)
}

// clean strips control characters so model text cannot send escape
// sequences to your terminal or hide part of a command you approve.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.In(r, unicode.Cc, unicode.Cf) {
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\t", "    "))
}

func short(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= n || n < 1 {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

func kilo(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%.1fK", float64(n)/1000)
}

func pct(n, of int) int {
	if of <= 0 {
		return 0
	}
	return n * 100 / of
}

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
	{name: "/provider", desc: "List or switch providers"},
	{name: "/models", desc: "Open model picker"},
	{name: "/variant", desc: "Set reasoning variant", takesArg: true},
	{name: "/sessions", desc: "List saved sessions"},
	{name: "/resume", desc: "Resume a session", takesArg: true},
	{name: "/search", desc: "Search message history", takesArg: true},
	{name: "/exit", desc: "Exit the application"},
	{name: "/quit", desc: "Exit the application"},
}

type model struct {
	agent        *Agent
	store        *SessionStore
	view         viewport.Model
	input        textarea.Model
	blocks       []block
	pending      *approvalMsg
	approvalIdx  int
	cancel       context.CancelFunc // non-nil while the agent is running
	expanded     bool               // show tool calls instead of a summary
	planMode     bool               // plan mode: read-only, no write/edit
	phase        string             // current run activity for the status line
	toolAction   string             // status text for the active tool call
	toolDetail   string             // active shell command shown under the status line
	modelName    string             // display name of the active model
	runOutput    int                // output tokens accumulated this run
	showSessions bool               // showing session list
	showSearch   bool               // showing search results
	picker       *modelPicker
	keyPrompt    *apiKeyPrompt
	sel          textSelection
	notice       string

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

	limit, err := strconv.Atoi(os.Getenv("CONTEXT"))
	if err != nil || limit <= 0 {
		limit = 128_000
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

func (m *model) approvalView() string {
	p := m.pending
	if p == nil {
		return ""
	}
	header := "  Permission required"
	if p.tool != "" {
		header += " · " + p.tool
	}
	prompt := p.prompt
	if p.diffInfo != nil {
		prompt = FormatDiffForApproval(*p.diffInfo, m.mainW())
	}
	lines := []string{
		warn.Render(header),
		"",
		text.PaddingLeft(2).Width(m.mainW()).Render(clean(prompt)),
		"",
	}
	selected := lipgloss.NewStyle().
		Background(selectBg).
		Foreground(fg).
		Bold(true).
		Width(max(m.mainW()-2, 10))
	for i, choice := range approvalChoices {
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
	n := len(approvalChoices)
	switch key {
	case "up", "k":
		m.approvalIdx = (m.approvalIdx - 1 + n) % n
		m.render()
	case "down", "j", "tab":
		m.approvalIdx = (m.approvalIdx + 1) % n
		m.render()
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
	if decision < 0 || decision >= len(approvalChoices) {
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
		if m.store != nil && p.tool != "" {
			saveErr = m.store.SetPermissionRule(p.tool, p.target, "allow")
		}
	}
	if p.reply != nil {
		p.reply <- approved
	}
	m.render()
	if saveErr != nil {
		m.add("warn", "Failed to save permission: "+saveErr.Error())
	}
}

// ---------------------------------------------------------------- update

func (m *model) tick() tea.Cmd {
	run := m.run
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return tickMsg(run) })
}

func (m *model) modeNote() string {
	if m.planMode {
		return "Plan mode (read-only)"
	}
	return "Build mode"
}

func (m *model) submit() tea.Cmd {
	prompt := strings.TrimSpace(m.input.Value())
	if prompt == "" {
		return nil
	}
	if m.cancel != nil {
		if strings.HasPrefix(prompt, "/") {
			return nil
		}
		m.input.Reset()
		m.completeIdx = 0
		m.completeDismissed = false
		m.updateViewHeight()
		m.recordInputHistory(prompt)
		fullPrompt := fmt.Sprintf("[%s]\n%s", m.modeNote(), prompt)
		m.blocks = append(m.blocks, block{kind: "user", text: clean(prompt), queued: true})
		m.view.GotoBottom()
		m.render()
		if m.agent != nil {
			m.agent.Steer(fullPrompt)
		}
		return nil
	}
	m.input.Reset()
	m.completeIdx = 0
	m.completeDismissed = false
	m.updateViewHeight()

	// Handle slash commands
	if strings.HasPrefix(prompt, "/") {
		return m.handleCommand(prompt)
	}

	m.recordInputHistory(prompt)

	if len(m.blocks) == 0 {
		m.title = clean(prompt)
	}

	// Add mode note to user message
	planMode := m.planMode
	fullPrompt := fmt.Sprintf("[%s]\n%s", m.modeNote(), prompt)
	m.add("user", prompt)
	m.view.GotoBottom()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.started, m.chars, m.runOutput = cancel, time.Now(), 0, 0
	m.phase, m.toolAction, m.toolDetail = phaseWaiting, "", ""
	m.run++
	agent := func() tea.Msg { m.agent.Run(ctx, fullPrompt, planMode); return nil }
	return tea.Batch(agent, m.tick())
}

func (m *model) handleCommand(cmd string) tea.Cmd {
	parts := strings.Fields(cmd)
	if len(parts) == 0 {
		return nil
	}
	switch parts[0] {
	case "/clear":
		m.blocks = nil
		m.agent.history = []Message{m.agent.history[0]} // Keep system prompt
		m.agent.resetSessionUsage()
		m.usage = usageMsg{}
		m.sessionUsage = usageMsg{}
		m.title = "New session"
		m.inputHistory = nil
		m.resetHistoryNavigation()
		m.add("meta", "History cleared")
		return nil
	case "/compact":
		m.agent.pruneHistory()
		m.add("meta", "History compacted")
		return nil
	case "/copy":
		text := m.lastAssistantText()
		if text == "" {
			m.add("warn", "Nothing to copy")
			return nil
		}
		m.notice = "Copied last response to clipboard"
		return copyToClipboard(text)
	case "/variant":
		if len(parts) < 2 {
			m.add("warn", "Usage: /variant <name>")
			return nil
		}
		m.agent.effort = parts[1]
		if m.store != nil {
			if err := m.store.SetVariant(parts[1]); err != nil {
				m.add("warn", fmt.Sprintf("Failed to save variant: %v", err))
				return nil
			}
		}
		m.add("meta", fmt.Sprintf("Variant changed to %s", parts[1]))
		return nil
	case "/provider":
		if len(parts) < 2 {
			m.showProviders()
			return nil
		}
		return m.switchProvider(strings.ToLower(parts[1]))
	case "/models":
		providerName := ""
		if len(parts) > 1 {
			providerName = strings.ToLower(parts[1])
		}
		return m.openModelPicker(providerName)
	case "/sessions":
		return m.showSessionList()
	case "/resume":
		if len(parts) < 2 {
			m.add("warn", "Usage: /resume <session-id>")
			return nil
		}
		return m.resumeSession(parts[1])
	case "/search":
		if len(parts) < 2 {
			m.add("warn", "Usage: /search <words>")
			return nil
		}
		query := strings.Join(parts[1:], " ")
		return m.searchMessages(query)
	case "/quit":
		return tea.Quit
	case "/exit":
		return tea.Quit
	case "/init":
		m.blocks = nil
		m.agent.history = []Message{m.agent.history[0]} // Keep system prompt
		m.agent.resetSessionUsage()
		m.usage = usageMsg{}
		m.sessionUsage = usageMsg{}
		m.title = "New session"
		m.inputHistory = nil
		m.resetHistoryNavigation()
		m.add("meta", "Session initialized")
		return nil
	default:
		m.add("warn", fmt.Sprintf("Unknown command: %s", parts[0]))
		return nil
	}
}

func (m *model) showProviders() {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return
	}
	providers, err := m.store.ListProviders()
	if err != nil {
		m.add("warn", fmt.Sprintf("Failed to list providers: %v", err))
		return
	}
	active, _ := m.store.ActiveProviderName()
	lines := []string{"Providers:"}
	for _, p := range providers {
		marker := "  "
		if p.Name == active {
			marker = "* "
		}
		keyState := "missing " + p.APIKeyEnv
		if resolveAPIKey(&p) != "" {
			keyState = "key set"
		}
		lines = append(lines, fmt.Sprintf("%s%-10s %-50s %s (model %s)",
			marker, p.Name, p.BaseURL, keyState, p.DefaultModel))
	}
	lines = append(lines, "\nUse /provider <name> to switch")
	m.blocks = []block{{kind: "meta", text: strings.Join(lines, "\n")}}
	m.render()
}

func (m *model) switchProvider(name string) tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	p, err := m.store.GetProvider(name)
	if err != nil {
		m.add("warn", err.Error())
		return nil
	}
	if !p.Enabled {
		m.add("warn", fmt.Sprintf("Provider %s is disabled", p.Name))
		return nil
	}
	if err := m.store.SetActiveProvider(p.Name); err != nil {
		m.add("warn", fmt.Sprintf("Failed to save provider preference: %v", err))
		return nil
	}
	key := resolveAPIKey(p)
	m.agent.provider = p.Name
	m.agent.baseURL = effectiveBaseURL(p, "")
	m.agent.key = key
	m.agent.model = p.DefaultModel
	m.refreshModelName()
	if key == "" {
		m.add("warn", fmt.Sprintf("Provider changed to %s (model %s), but providers.%s.api_key is not set in %s (or %s)",
			p.Name, p.DefaultModel, p.Name, m.store.ConfigPath(), p.APIKeyEnv))
	} else {
		m.add("meta", fmt.Sprintf("Provider changed to %s (model %s)", p.Name, p.DefaultModel))
	}
	return nil
}

func (m *model) showSessionList() tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	sessions, err := m.store.ListSessions(20)
	if err != nil {
		m.add("warn", fmt.Sprintf("Failed to list sessions: %v", err))
		return nil
	}
	if len(sessions) == 0 {
		m.add("meta", "No sessions found")
		return nil
	}
	m.showSessions = true
	var lines []string
	lines = append(lines, "Sessions (most recent first):")
	for _, s := range sessions {
		lines = append(lines, fmt.Sprintf("  %s  %s  %s  %s  (%s in / %s out)",
			s.ID, s.FormatTime(s.UpdatedAt), s.Model, s.Title,
			kilo(s.PromptTokens), kilo(s.OutputTokens)))
	}
	lines = append(lines, "\nUse /resume <id> to resume a session")
	m.blocks = []block{{kind: "meta", text: strings.Join(lines, "\n")}}
	m.render()
	return nil
}

func (m *model) applySession(session *Session) {
	applySessionToAgent(m.agent, session)
	m.usage = usageMsg{}
	m.sessionUsage.prompt = session.PromptTokens
	m.sessionUsage.cached = session.CachedTokens
	m.sessionUsage.output = session.OutputTokens
	m.sessionUsage.total = session.PromptTokens + session.OutputTokens
	m.title = session.Title
	m.inputHistory = userPromptsFromMessages(session.Messages)
	m.resetHistoryNavigation()
	m.showSessions = false
	m.blocks = []block{}
}

func (m *model) resumeSession(id string) tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	session, err := m.store.LoadSession(id)
	if err != nil {
		m.add("warn", fmt.Sprintf("Failed to load session: %v", err))
		return nil
	}
	m.applySession(session)
	m.add("meta", fmt.Sprintf("Resumed session %s (%s)", id, session.Title))
	m.render()
	return nil
}

func (m *model) searchMessages(query string) tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	results, err := m.store.SearchMessages(query, 10)
	if err != nil {
		m.add("warn", fmt.Sprintf("Search failed: %v", err))
		return nil
	}
	if len(results) == 0 {
		m.add("meta", fmt.Sprintf("No results for: %s", query))
		return nil
	}
	m.showSearch = true
	var lines []string
	lines = append(lines, fmt.Sprintf("Search results for: %s", query))
	for _, r := range results {
		snippet := r.Snippet
		if snippet == "" {
			snippet = r.Content
			if len(snippet) > 100 {
				snippet = snippet[:100] + "..."
			}
		}
		lines = append(lines, fmt.Sprintf("  [%s] %s: %s", r.SessionID[:8], r.SessionTitle, snippet))
	}
	m.blocks = []block{{kind: "meta", text: strings.Join(lines, "\n")}}
	m.render()
	return nil
}

func (m *model) lastAssistantText() string {
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].kind == "assistant" {
			if text := strings.TrimSpace(m.blocks[i].text); text != "" {
				return text
			}
		}
	}
	if m.agent != nil {
		for i := len(m.agent.history) - 1; i >= 0; i-- {
			if m.agent.history[i].Role == "assistant" {
				if text := strings.TrimSpace(m.agent.history[i].Content); text != "" {
					return text
				}
			}
		}
	}
	return ""
}

func (m *model) clearSelection() {
	m.sel = textSelection{}
}

func (m *model) pointInViewport(x, y int) bool {
	if m.width == 0 || m.height == 0 || m.view.Height() == 0 {
		return false
	}
	return x >= 2 && x < 2+m.mainW() && y >= 0 && y < m.view.Height()
}

func (m *model) clampViewportPoint(x, y int) selectionPos {
	col := x - 2
	if col < 0 {
		col = 0
	}
	if w := m.mainW(); col >= w {
		col = max(w-1, 0)
	}
	row := y
	if row < 0 {
		row = 0
	}
	if h := m.view.Height(); h > 0 && row >= h {
		row = h - 1
	}
	return selectionPos{row: row, col: col}
}

func (m *model) selectionBounds() (selectionPos, selectionPos, bool) {
	if !m.sel.active {
		return selectionPos{}, selectionPos{}, false
	}
	start, end := m.sel.anchor, m.sel.cursor
	if start.row > end.row || (start.row == end.row && start.col > end.col) {
		start, end = end, start
	}
	return start, end, true
}

func (m *model) selectionText() string {
	start, end, ok := m.selectionBounds()
	if !ok || start == end {
		return ""
	}
	rows := strings.Split(ansi.Strip(m.view.View()), "\n")
	var parts []string
	for row := start.row; row <= end.row && row < len(rows); row++ {
		if row < 0 {
			continue
		}
		plain := strings.TrimRight(rows[row], " ")
		width := ansi.StringWidth(plain)
		startCol, endCol := 0, width
		if row == start.row {
			startCol = start.col
		}
		if row == end.row {
			endCol = end.col + 1
		}
		if startCol < 0 {
			startCol = 0
		}
		if endCol > width {
			endCol = width
		}
		if endCol <= startCol || startCol >= width {
			parts = append(parts, "")
			continue
		}
		parts = append(parts, strings.TrimRight(ansi.Cut(plain, startCol, endCol), " "))
	}
	return strings.TrimRight(strings.Join(parts, "\n"), "\n")
}

func (m *model) highlightSelection(content string) string {
	start, end, ok := m.selectionBounds()
	if !ok || start == end {
		return content
	}
	lines := strings.Split(content, "\n")
	for row := start.row; row <= end.row && row < len(lines); row++ {
		if row < 0 {
			continue
		}
		plain := strings.TrimRight(ansi.Strip(lines[row]), " ")
		width := ansi.StringWidth(plain)
		if width == 0 {
			continue
		}
		startCol, endCol := 0, width
		if row == start.row {
			startCol = start.col
		}
		if row == end.row {
			endCol = end.col + 1
		}
		if startCol < 0 {
			startCol = 0
		}
		if endCol > width {
			endCol = width
		}
		if endCol <= startCol || startCol >= width {
			continue
		}
		lines[row] = lipgloss.StyleRanges(lines[row], lipgloss.NewRange(startCol, endCol, selectionStyle))
	}
	return strings.Join(lines, "\n")
}

func (m *model) modeLabelColor() (string, color.Color) {
	if m.planMode {
		return "Plan", blue
	}
	return "Build", red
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
			m.toolAction, m.toolDetail = "", ""
		}
		m.updateViewHeight()
		return m, nil
	case toolMsg:
		m.phase = phaseTool
		m.toolAction = toolStatusAction(string(msg))
		m.toolDetail = ""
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
		if msg.prompt != 0 || msg.cached != 0 || msg.output != 0 {
			m.sessionUsage.prompt += msg.prompt
			m.sessionUsage.cached += msg.cached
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
	case doneMsg:
		m.finalizeThought()
		m.cancel()
		m.cancel, m.pending = nil, nil
		m.toolDetail = ""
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
		detail := m.displayModelName() + " · " + formatRunStats(elapsed, tokens)
		m.blocks = append(m.blocks, block{kind: "runmeta", text: detail, mode: modeLabel})
		m.render()
		return m, nil
	case tea.MouseWheelMsg:
		m.clearSelection()
		m.notice = ""
		m.view, cmd = m.view.Update(msg)
		return m, cmd
	case tea.MouseClickMsg:
		if (m.picker != nil && m.picker.open) || m.keyPrompt != nil {
			return m, nil
		}
		m.notice = ""
		if msg.Button == tea.MouseLeft && m.pointInViewport(msg.X, msg.Y) {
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
		if m.keyPrompt != nil {
			m.pasteAPIKey(msg.Content)
			return m, nil
		}
		if m.picker != nil && m.picker.open {
			m.picker.appendText(strings.ReplaceAll(clean(msg.Content), "\n", " "))
			return m, nil
		}
	case clipboardReadErrMsg:
		if m.keyPrompt != nil {
			m.keyPrompt.err = "Clipboard paste failed: " + msg.err.Error()
		} else if m.picker != nil && m.picker.open {
			m.picker.err = "Clipboard paste failed: " + msg.err.Error()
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
		if m.picker != nil && m.picker.open {
			if msg.String() == "ctrl+c" {
				if m.cancel != nil {
					m.cancel()
				}
				return m, tea.Quit
			}
			return m, m.handlePickerKey(msg.String(), msg.Text)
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

func (m *model) waiting() string {
	switch {
	case m.pending != nil:
		return warn.Render("Waiting for your decision: ↑/↓ select · enter confirm")
	case m.cancel != nil:
		line := lipgloss.NewStyle().Foreground(blue).Render(spinner[m.frame%len(spinner)]) +
			text.Render(" "+m.statusText()) +
			muted.Render(fmt.Sprintf(" (%ds · ↓ ~%s tokens · esc to interrupt)",
				int(time.Since(m.started).Seconds()), kilo(m.chars/4)))
		if detail := m.statusDetail(); detail != "" {
			line += "\n" + muted.Render("$ "+short(detail, max(m.mainW()-2, 10)))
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
		return m.agent.model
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
	if m.phase != phaseTool || m.toolDetail == "" {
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
	case phaseThinking:
		return "Thinking…"
	case phaseResponding:
		return "Generating response…"
	case phaseTool:
		if m.toolAction != "" {
			return m.toolAction
		}
		return "Preparing tool call…"
	default:
		return "Waiting for " + short(m.displayModelName(), m.mainW()/2) + "…"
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

func (m *model) prompt() string {
	on := lipgloss.NewStyle().Background(field)
	modeLabel, modeColor := m.modeLabelColor()
	meta := on.Foreground(modeColor).Bold(true).Render(modeLabel) + on.Foreground(dim).Render(" · ") +
		on.Foreground(fg).Render(short(m.agent.model, m.mainW()-30))
	if m.agent.effort != "" {
		meta += on.Foreground(dim).Render(" · ") + on.Foreground(orange).Bold(true).Render(m.agent.effort)
	}
	return leftBar("#1f1f1f", m.mainW(), modeColor).Padding(1, 2, 0, 2).Render(m.input.View() + "\n" + meta)
}

func (m *model) status() string {
	left := muted.Render("ready")
	if m.cancel != nil {
		// A three cell block bouncing along a short track.
		pos := m.frame % 10
		if pos > 5 {
			pos = 10 - pos
		}
		left = lipgloss.NewStyle().Foreground(blue).Render(
			strings.Repeat("·", pos)+"■■■"+strings.Repeat("·", 5-pos)) +
			text.Render("  esc") + muted.Render(" interrupt")
	}
	// Show turn tokens and session tokens
	turn := fmt.Sprintf("turn: %s/%s", kilo(m.usage.prompt), kilo(m.usage.output))
	sess := fmt.Sprintf("session: %s/%s", kilo(m.sessionUsage.prompt), kilo(m.sessionUsage.output))
	cache := fmt.Sprintf("%d%% cached", pct(m.sessionUsage.cached, m.sessionUsage.prompt))
	right := muted.Render(fmt.Sprintf("%s · %s · %s  ", turn, sess, cache)) +
		text.Render("ctrl+o") + muted.Render(" details")
	gap := max(m.mainW()-lipgloss.Width(left)-lipgloss.Width(right), 1)
	return left + strings.Repeat(" ", gap) + right
}

func (m *model) sidebar() string {
	on := lipgloss.NewStyle().Background(panel)
	head, body := on.Foreground(fg).Bold(true), on.Foreground(dim)
	w := sideWidth - 4
	lines := []string{
		head.Render(short(m.title, w)), "",
		head.Render("Context"),
		body.Render(fmt.Sprintf("Turn: %s in / %s out", kilo(m.usage.prompt), kilo(m.usage.output))),
		body.Render(fmt.Sprintf("Session: %s in / %s out", kilo(m.sessionUsage.prompt), kilo(m.sessionUsage.output))),
		body.Render(fmt.Sprintf("%d%% used, %d%% cached", pct(m.sessionUsage.total, m.limit), pct(m.sessionUsage.cached, m.sessionUsage.prompt))), "",
		head.Render("Tools"),
	}
	for _, t := range []struct{ name, note string }{
		{"read", "auto"}, {"write", "asks"}, {"edit", "asks"}, {"bash", "asks"},
	} {
		lines = append(lines, on.Foreground(green).Render("• ")+head.Render(t.name)+body.Render(" "+t.note))
	}
	// Pin the directory and branch to the bottom.
	for len(lines) < m.height-4 {
		lines = append(lines, "")
	}
	lines = append(lines, body.Render(short(m.where, w)))
	return on.Width(sideWidth).Height(m.height-1).MaxHeight(m.height-1).Padding(1, 2).
		Render(strings.Join(lines, "\n"))
}

func (m *model) View() tea.View {
	var screen string
	if m.width > 0 {
		mainView := m.view.View()
		if m.sel.active {
			mainView = m.highlightSelection(mainView)
		}
		pickerOpen := m.picker != nil && m.picker.open
		keyPromptOpen := m.keyPrompt != nil
		switch {
		case keyPromptOpen:
			mainView = lipgloss.Place(m.mainW(), max(m.height-9, 1), lipgloss.Center, lipgloss.Center, m.keyPromptView())
		case pickerOpen:
			mainView = lipgloss.Place(m.mainW(), max(m.height-9, 1), lipgloss.Center, lipgloss.Center, m.pickerView())
		}
		parts := []string{mainView, "", m.waiting()}
		if !pickerOpen && !keyPromptOpen {
			if c := m.completionView(); c != "" {
				parts = append(parts, "", c)
			}
		}
		parts = append(parts, "", m.prompt(), m.status())
		screen = lipgloss.NewStyle().Width(m.width - m.sideW()).PaddingLeft(2).Render(strings.Join(parts, "\n"))
		if m.sideW() > 0 {
			screen = lipgloss.JoinHorizontal(lipgloss.Top, screen, m.sidebar())
		}
	}
	v := tea.NewView(screen)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
