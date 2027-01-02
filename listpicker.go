package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type listPickerItem struct {
	id     string
	title  string
	detail string
	meta   string
	badge  string
	extra  string
	search string
}

type listPicker struct {
	kind        string // providers, sessions, search
	title       string
	queryLabel  string
	hints       string
	all         []listPickerItem
	items       []listPickerItem
	selected    int
	query       string
	err         string
	initialItem string
}

func newListPicker(kind, title, queryLabel, hints string, items []listPickerItem, initialID string) *listPicker {
	p := &listPicker{
		kind:        kind,
		title:       title,
		queryLabel:  queryLabel,
		hints:       hints,
		all:         items,
		initialItem: initialID,
	}
	p.refresh()
	for i, item := range p.items {
		if item.id == initialID {
			p.selected = i
			break
		}
	}
	return p
}

func (p *listPicker) matches(item listPickerItem) bool {
	q := strings.ToLower(strings.TrimSpace(p.query))
	if q == "" {
		return true
	}
	haystack := strings.ToLower(strings.Join([]string{item.title, item.detail, item.meta, item.badge, item.extra, item.search}, " "))
	for _, term := range strings.Fields(q) {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

func (p *listPicker) refresh() {
	p.items = p.items[:0]
	for _, item := range p.all {
		if p.matches(item) {
			p.items = append(p.items, item)
		}
	}
	if len(p.items) == 0 {
		p.selected = 0
	} else if p.selected >= len(p.items) {
		p.selected = len(p.items) - 1
	} else if p.selected < 0 {
		p.selected = 0
	}
}

func (p *listPicker) current() (listPickerItem, bool) {
	if p == nil || p.selected < 0 || p.selected >= len(p.items) {
		return listPickerItem{}, false
	}
	return p.items[p.selected], true
}

func (p *listPicker) move(delta int) {
	n := len(p.items)
	if n == 0 {
		return
	}
	p.selected = (p.selected + delta + n) % n
}

func (p *listPicker) appendText(s string) {
	if s == "" {
		return
	}
	p.query += s
	p.selected = 0
	p.err = ""
	p.refresh()
}

func (p *listPicker) backspace() {
	r := []rune(p.query)
	if len(r) == 0 {
		return
	}
	p.query = string(r[:len(r)-1])
	p.selected = 0
	p.err = ""
	p.refresh()
}

func (p *listPicker) clearQuery() {
	p.query = ""
	p.selected = 0
	p.err = ""
	p.refresh()
}

func (m *model) openProviderPicker() tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	providers, err := m.store.ListProviders()
	if err != nil {
		m.add("warn", fmt.Sprintf("Failed to list providers: %v", err))
		return nil
	}
	if len(providers) == 0 {
		m.add("meta", "No providers configured")
		return nil
	}
	active, _ := m.store.ActiveProviderName()
	items := make([]listPickerItem, 0, len(providers))
	for _, p := range providers {
		keyState := "key set"
		extra := p.BaseURL
		if resolveAPIKey(&p) == "" {
			keyState = "no key"
			extra += " · missing " + p.APIKeyEnv
		}
		badge := ""
		if p.Name == active {
			badge = "active"
		}
		if !p.Enabled {
			if badge != "" {
				badge += " · disabled"
			} else {
				badge = "disabled"
			}
		}
		label := providerLabel(p.Name)
		detail := p.Name + " · " + p.DefaultModel
		if label == p.Name {
			detail = p.DefaultModel
		}
		items = append(items, listPickerItem{
			id:     p.Name,
			title:  label,
			detail: detail,
			meta:   keyState,
			badge:  badge,
			extra:  extra,
			search: p.Name + " " + label + " " + p.BaseURL + " " + p.DefaultModel + " " + p.APIKeyEnv,
		})
	}
	m.completeDismissed = true
	m.listPicker = newListPicker("providers", "Providers", "Search providers", "enter switch", items, active)
	return nil
}

func (m *model) openSessionPicker() tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	sessions, err := m.store.ListSessions(50)
	if err != nil {
		m.add("warn", fmt.Sprintf("Failed to list sessions: %v", err))
		return nil
	}
	if len(sessions) == 0 {
		m.add("meta", "No sessions found")
		return nil
	}
	items := make([]listPickerItem, 0, len(sessions))
	current := ""
	if m.agent != nil {
		current = m.agent.sessionID
	}
	for _, s := range sessions {
		badge := ""
		if current != "" && s.ID == current {
			badge = "current"
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = "Untitled session"
		}
		items = append(items, listPickerItem{
			id:     s.ID,
			title:  title,
			detail: shortID(s.ID) + " · " + s.Model,
			meta:   s.FormatTime(s.UpdatedAt),
			badge:  badge,
			extra:  fmt.Sprintf("%s in / %s out · updated %s", kilo(s.PromptTokens), kilo(s.OutputTokens), s.FormatTime(s.UpdatedAt)),
			search: s.ID + " " + s.Title + " " + s.Model,
		})
	}
	m.completeDismissed = true
	m.listPicker = newListPicker("sessions", "Sessions", "Search sessions", "enter resume", items, current)
	return nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (m *model) openSearchPicker(query string, results []SearchResult) tea.Cmd {
	items := make([]listPickerItem, 0, len(results))
	for _, r := range results {
		snippet := r.Snippet
		if snippet == "" {
			snippet = r.Content
			if len(snippet) > 100 {
				snippet = snippet[:100] + "..."
			}
		}
		title := strings.TrimSpace(r.SessionTitle)
		if title == "" {
			title = "Untitled session"
		}
		role := strings.TrimSpace(r.Role)
		detail := snippet
		if role != "" {
			detail = role + ": " + snippet
		}
		items = append(items, listPickerItem{
			id:     r.SessionID,
			title:  title,
			detail: detail,
			meta:   shortID(r.SessionID) + " · " + r.SessionModel,
			extra:  snippet,
			search: r.SessionID + " " + r.SessionTitle + " " + r.SessionModel + " " + r.Role + " " + r.Snippet + " " + r.Content,
		})
	}
	m.completeDismissed = true
	m.listPicker = newListPicker("search", fmt.Sprintf("Search results: %s", query), "Filter results", "enter resume session", items, "")
	return nil
}

func (m *model) handleListPickerKey(key string, text string) tea.Cmd {
	p := m.listPicker
	if p == nil {
		return nil
	}
	switch key {
	case "esc":
		m.listPicker = nil
	case "up":
		p.move(-1)
	case "down", "tab":
		p.move(1)
	case "ctrl+u":
		p.clearQuery()
	case "backspace":
		p.backspace()
	case "enter":
		return m.confirmListPicker()
	default:
		if text != "" {
			p.appendText(clean(text))
		}
	}
	return nil
}

func (m *model) confirmListPicker() tea.Cmd {
	p := m.listPicker
	if p == nil {
		return nil
	}
	item, ok := p.current()
	if !ok {
		return nil
	}
	kind := p.kind
	m.listPicker = nil
	m.completeDismissed = false
	switch kind {
	case "providers":
		return m.switchProvider(item.id)
	case "sessions", "search":
		return m.resumeSession(item.id)
	}
	return nil
}

func (m *model) listPickerView() string {
	p := m.listPicker
	if p == nil {
		return ""
	}
	contentW := min(max(m.mainW()-16, 42), 76)
	panelW := contentW + 6
	on := lipgloss.NewStyle().Background(panel)
	textOn := on.Foreground(fg)
	mutedOn := on.Foreground(dim)
	strongOn := on.Foreground(fg).Bold(true)
	fieldOn := lipgloss.NewStyle().Background(field)

	searchText := p.queryLabel
	searchStyle := mutedOn
	if p.query != "" {
		searchText = p.query + "▌"
		searchStyle = textOn
	}
	searchLeft := mutedOn.Render("⌕ ") + searchStyle.Render(searchText)
	searchRight := mutedOn.Render("esc")
	gap := max(contentW-lipgloss.Width(searchLeft)-lipgloss.Width(searchRight), 1)
	searchLine := fieldOn.Render(searchLeft + strings.Repeat(" ", gap) + searchRight)

	lines := []string{
		strongOn.Render(p.title),
		searchLine,
		"",
	}
	maxItems := min(max(m.height-24, 3), 10)
	total := len(p.items)
	if total == 0 {
		msg := "  No matches"
		if p.query != "" {
			msg = fmt.Sprintf("  No matches for %q", p.query)
		}
		lines = append(lines, mutedOn.Render(msg))
	} else {
		start := 0
		if p.selected >= maxItems {
			start = p.selected - maxItems + 1
		}
		if start+maxItems > total {
			start = max(total-maxItems, 0)
		}
		end := min(start+maxItems, total)
		if start > 0 {
			lines = append(lines, mutedOn.Render("  ↑ more"))
		}
		for i := start; i < end; i++ {
			lines = append(lines, renderListPickerRow(p.items[i], i == p.selected, contentW, on, textOn, mutedOn))
		}
		if end < total {
			lines = append(lines, mutedOn.Render("  ↓ more"))
		}
	}
	if item, ok := p.current(); ok && item.extra != "" {
		lines = append(lines, "", mutedOn.Render(" "+short(item.extra, max(contentW-2, 10))))
	}
	lines = append(lines,
		"",
		mutedOn.Render(" ↑/↓ · "+p.hints+" · type filter · esc close"),
	)
	if p.err != "" {
		lines = append(lines, warn.Render(" "+p.err))
	}
	box := lipgloss.NewStyle().
		Background(panel).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#3a3a3a")).
		Padding(1, 2).
		Width(panelW)
	return box.Render(strings.Join(lines, "\n"))
}

func renderListPickerRow(item listPickerItem, selected bool, width int, on, textOn, mutedOn lipgloss.Style) string {
	right := item.meta
	if item.badge != "" {
		if right != "" {
			right = item.badge + " · " + right
		} else {
			right = item.badge
		}
	}
	right = short(right, max(width/2, 12))
	leftWidth := max(width-lipgloss.Width(right)-3, 10)
	left := item.title
	if item.detail != "" {
		left += " · " + item.detail
	}
	left = short(left, leftWidth)
	pad := max(width-lipgloss.Width(left)-lipgloss.Width(right)-2, 1)
	row := " " + left + strings.Repeat(" ", pad) + right + " "
	if selected {
		return lipgloss.NewStyle().
			Background(lipgloss.Color("#2b4a7a")).
			Foreground(fg).
			Bold(true).
			Width(width).
			Render(row)
	}
	return textOn.Render(" "+left) + on.Render(strings.Repeat(" ", pad)) + mutedOn.Render(right)
}
