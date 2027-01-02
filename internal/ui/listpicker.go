package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/format"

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
	kind          string // providers, sessions, search
	title         string
	queryLabel    string
	hints         string
	all           []listPickerItem
	items         []listPickerItem
	selected      int
	query         string
	err           string
	confirmDelete string // session id waiting for delete confirmation
	initialItem   string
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
	if s == "" || p.confirmDelete != "" {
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
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	providers, err := m.store.ListProviders()
	if err != nil {
		m.Add("warn", fmt.Sprintf("Failed to list providers: %v", err))
		return nil
	}
	if len(providers) == 0 {
		m.Add("meta", "No providers configured")
		return nil
	}
	active, _ := m.store.ActiveProviderName()
	items := make([]listPickerItem, 0, len(providers))
	for _, p := range providers {
		keyState := "key set"
		extra := p.BaseURL
		if domain.ResolveAPIKey(&p) == "" {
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
		label := domain.ProviderLabel(p.Name)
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
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	sessions, err := m.store.ListSessions(50)
	if err != nil {
		m.Add("warn", fmt.Sprintf("Failed to list sessions: %v", err))
		return nil
	}
	if len(sessions) == 0 {
		m.Add("meta", "No sessions found")
		return nil
	}
	items := make([]listPickerItem, 0, len(sessions))
	current := ""
	if m.agent != nil {
		current = m.agent.SessionID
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
			extra:  fmt.Sprintf("%s in / %s out · updated %s", format.Kilo(s.PromptTokens), format.Kilo(s.OutputTokens), s.FormatTime(s.UpdatedAt)),
			search: s.ID + " " + s.Title + " " + s.Model,
		})
	}
	m.completeDismissed = true
	m.listPicker = newListPicker("sessions", "Sessions", "Search sessions", "enter resume · ctrl+d delete", items, current)
	return nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (m *model) openMCPPicker() tea.Cmd {
	if m.store == nil {
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	cfg, err := m.store.LoadMCPConfig()
	if err != nil {
		m.Add("warn", fmt.Sprintf("Failed to load MCP servers: %v", err))
		return nil
	}
	names := make([]string, 0, len(cfg.Servers))
	for name := range cfg.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		m.Add("meta", "No MCP servers configured. Add one with: /mcp add <name> <command> [args...]")
		return nil
	}
	items := make([]listPickerItem, 0, len(names))
	for _, name := range names {
		sc := cfg.Servers[name]
		right := "all tools"
		if len(sc.AllowedTools) > 0 {
			right = fmt.Sprintf("%d allowed", len(sc.AllowedTools))
		}
		search := name + " " + app.MCPServerSummary(sc)
		for k := range sc.Env {
			search += " " + k
		}
		items = append(items, listPickerItem{
			id:     name,
			title:  name,
			detail: app.MCPServerCommandLine(sc),
			meta:   right,
			extra:  app.MCPServerSummary(sc),
			search: search,
		})
	}
	m.completeDismissed = true
	m.listPicker = newListPicker("mcp", "MCP servers", "Search MCP servers", "enter details · ctrl+d remove", items, "")
	return nil
}

func (m *model) openSearchPicker(query string, results []domain.SearchResult) tea.Cmd {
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
	if p.confirmDelete != "" {
		m.handleDeleteConfirmKey(key)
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
	case "ctrl+d":
		m.requestRemoveSelected()
	case "backspace":
		p.backspace()
	case "enter":
		return m.confirmListPicker()
	default:
		if text != "" {
			p.appendText(format.Clean(text))
		}
	}
	return nil
}

// requestRemoveSelected asks for confirmation before deleting the selected
// session or MCP server from its picker.
func (m *model) requestRemoveSelected() {
	p := m.listPicker
	if p == nil || (p.kind != "sessions" && p.kind != "mcp") {
		return
	}
	item, ok := p.current()
	if !ok {
		return
	}
	p.confirmDelete = item.id
	p.err = ""
}

func (m *model) handleDeleteConfirmKey(key string) {
	p := m.listPicker
	if p == nil {
		return
	}
	switch key {
	case "y", "Y":
		m.deleteConfirmedItem()
	case "n", "N", "esc":
		p.confirmDelete = ""
	}
}

func (m *model) deleteConfirmedItem() {
	p := m.listPicker
	if p == nil || p.confirmDelete == "" {
		return
	}
	id := p.confirmDelete
	title := shortID(id)
	if item, ok := p.current(); ok && item.id == id {
		title = item.title
	}
	p.confirmDelete = ""
	if m.store == nil {
		p.err = "domain.Session store not available"
		return
	}
	switch p.kind {
	case "sessions":
		if err := m.store.DeleteSession(id); err != nil {
			p.err = fmt.Sprintf("Failed to delete session: %v", err)
			return
		}
		if m.agent != nil && m.agent.SessionID == id {
			m.startFreshSession()
		}
		p.remove(id)
		m.Add("meta", fmt.Sprintf("Deleted session %s (%s)", shortID(id), title))
	case "mcp":
		if err := m.store.DeleteMCPServer(id); err != nil {
			p.err = fmt.Sprintf("Failed to remove MCP server: %v", err)
			return
		}
		m.reloadMCP()
		p.remove(id)
		m.Add("meta", fmt.Sprintf("Removed MCP server %s", title))
	}
}

// remove drops an item from both the full and filtered lists.
func (p *listPicker) remove(id string) {
	p.all = dropListItem(p.all, id)
	p.items = dropListItem(p.items, id)
	p.refresh()
}

func dropListItem(items []listPickerItem, id string) []listPickerItem {
	out := make([]listPickerItem, 0, len(items))
	for _, item := range items {
		if item.id != id {
			out = append(out, item)
		}
	}
	return out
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
	case "mcp":
		m.Add("meta", fmt.Sprintf("MCP server %s: %s", item.title, item.extra))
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
		lines = append(lines, "", mutedOn.Render(" "+format.Short(item.extra, max(contentW-2, 10))))
	}
	lines = append(lines, "")
	if p.confirmDelete != "" {
		title := shortID(p.confirmDelete)
		for _, item := range p.items {
			if item.id == p.confirmDelete {
				title = item.title
				break
			}
		}
		verb := "Delete "
		if p.kind == "mcp" {
			verb = "Remove "
		}
		lines = append(lines, on.Foreground(orange).Bold(true).Render(
			" "+verb+format.Short(title, max(contentW-34, 12))+"?  y delete · n/esc cancel"))
	} else {
		lines = append(lines, mutedOn.Render(" ↑/↓ · "+p.hints+" · type filter · esc close"))
	}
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
	right = format.Short(right, max(width/2, 12))
	leftWidth := max(width-lipgloss.Width(right)-3, 10)
	left := item.title
	if item.detail != "" {
		left += " · " + item.detail
	}
	left = format.Short(left, leftWidth)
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
