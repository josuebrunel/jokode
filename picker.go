package main

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type modelChoice struct {
	Provider      string
	ProviderLabel string
	Model         string
	Name          string
	Favorite      bool
}

type modelPicker struct {
	open           bool
	query          string
	providerFilter string
	all            []modelChoice
	items          []modelChoice
	selected       int
	variant        string
	err            string
}

func providerLabel(name string) string {
	switch name {
	case "openai":
		return "OpenAI"
	case "claude":
		return "Anthropic"
	case "google":
		return "Google"
	case "deepseek":
		return "DeepSeek"
	case "opencode":
		return "OpenCode"
	case "nvidia":
		return "NVIDIA"
	case "openrouter":
		return "OpenRouter"
	case "groq":
		return "Groq"
	case "mistral":
		return "Mistral"
	case "xai":
		return "xAI"
	default:
		return name
	}
}

func buildModelChoices(store *SessionStore, providerFilter string) ([]modelChoice, error) {
	providers, err := store.ListProviders()
	if err != nil {
		return nil, err
	}
	favorites := make(map[string]bool)
	for _, f := range store.FavoriteModels() {
		favorites[f.Provider+"\x00"+f.Model] = true
	}
	filter := strings.ToLower(strings.TrimSpace(providerFilter))
	var choices []modelChoice
	for _, p := range providers {
		if !p.Enabled {
			continue
		}
		if filter != "" && p.Name != filter {
			continue
		}
		models, err := store.ListModelInfo(p.Name)
		if err != nil {
			return nil, err
		}
		for _, model := range models {
			name := strings.TrimSpace(model.Name)
			if name == "" {
				name = model.ID
			}
			choices = append(choices, modelChoice{
				Provider:      p.Name,
				ProviderLabel: providerLabel(p.Name),
				Model:         model.ID,
				Name:          name,
				Favorite:      favorites[p.Name+"\x00"+model.ID],
			})
		}
	}
	return choices, nil
}

func newModelPicker(store *SessionStore, providerFilter, variant string) (*modelPicker, error) {
	choices, err := buildModelChoices(store, providerFilter)
	if err != nil {
		return nil, err
	}
	p := &modelPicker{
		open:           true,
		providerFilter: strings.ToLower(strings.TrimSpace(providerFilter)),
		all:            choices,
		variant:        variant,
	}
	p.refresh()
	return p, nil
}

func (p *modelPicker) matches(c modelChoice) bool {
	q := strings.ToLower(strings.TrimSpace(p.query))
	if q == "" {
		return true
	}
	haystack := strings.ToLower(c.Name + " " + c.Model + " " + c.Provider + " " + c.ProviderLabel)
	for _, term := range strings.Fields(q) {
		if !strings.Contains(haystack, term) {
			return false
		}
	}
	return true
}

func (p *modelPicker) refresh() {
	var fav, rest []modelChoice
	for _, c := range p.all {
		if !p.matches(c) {
			continue
		}
		if c.Favorite {
			fav = append(fav, c)
		} else {
			rest = append(rest, c)
		}
	}
	p.items = append(fav, rest...)
	if len(p.items) == 0 {
		p.selected = 0
	} else if p.selected >= len(p.items) {
		p.selected = len(p.items) - 1
	} else if p.selected < 0 {
		p.selected = 0
	}
}

func (p *modelPicker) current() (modelChoice, bool) {
	if p == nil || p.selected < 0 || p.selected >= len(p.items) {
		return modelChoice{}, false
	}
	return p.items[p.selected], true
}

func (p *modelPicker) move(delta int) {
	n := len(p.items)
	if n == 0 {
		return
	}
	p.selected = (p.selected + delta + n) % n
}

func (p *modelPicker) appendText(s string) {
	if s == "" {
		return
	}
	p.query += s
	p.selected = 0
	p.err = ""
	p.refresh()
}

func (p *modelPicker) backspace() {
	r := []rune(p.query)
	if len(r) == 0 {
		return
	}
	p.query = string(r[:len(r)-1])
	p.selected = 0
	p.err = ""
	p.refresh()
}

func (p *modelPicker) clearQuery() {
	p.query = ""
	p.selected = 0
	p.err = ""
	p.refresh()
}

func (p *modelPicker) cycleVariant() {
	idx := -1
	for i, v := range variantOptions {
		if v == p.variant {
			idx = i
			break
		}
	}
	if idx < 0 {
		p.variant = variantOptions[1]
		return
	}
	p.variant = variantOptions[(idx+1)%len(variantOptions)]
}

func (p *modelPicker) toggleFavorite(store *SessionStore) {
	c, ok := p.current()
	if !ok {
		return
	}
	favorite, err := store.ToggleFavorite(c.Provider, c.Model)
	if err != nil {
		p.err = err.Error()
		return
	}
	p.err = ""
	for i := range p.all {
		if p.all[i].Provider == c.Provider && p.all[i].Model == c.Model {
			p.all[i].Favorite = favorite
		}
	}
	p.refresh()
	for i, item := range p.items {
		if item.Provider == c.Provider && item.Model == c.Model {
			p.selected = i
			break
		}
	}
}

func applyModelChoice(store *SessionStore, agent *Agent, c modelChoice, variant string) error {
	if err := store.SelectModel(c.Provider, c.Model); err != nil {
		return err
	}
	if err := store.SetVariant(variant); err != nil {
		return err
	}
	prov, err := store.GetProvider(c.Provider)
	if err != nil {
		return err
	}
	agent.provider = prov.Name
	agent.baseURL = effectiveBaseURL(prov, "")
	agent.key = resolveAPIKey(prov)
	agent.model = c.Model
	agent.effort = variant
	spec, _ := store.ModelSpec(c.Provider, c.Model)
	agent.applyCatalogSpec(spec)
	return nil
}

func (m *model) openModelPicker(providerFilter string) tea.Cmd {
	if m.store == nil {
		m.add("warn", "Session store not available")
		return nil
	}
	picker, err := newModelPicker(m.store, providerFilter, m.agent.effort)
	if err != nil {
		m.add("warn", fmt.Sprintf("Failed to load models: %v", err))
		return nil
	}
	if len(picker.all) == 0 {
		if providerFilter != "" {
			m.add("warn", fmt.Sprintf("No models found for provider %s", providerFilter))
		} else {
			m.add("warn", "No models found")
		}
		return nil
	}
	m.completeDismissed = true
	m.picker = picker
	return nil
}

func (m *model) handlePickerKey(key string, text string) tea.Cmd {
	p := m.picker
	if p == nil {
		return nil
	}
	switch key {
	case "esc":
		m.picker = nil
	case "up":
		p.move(-1)
	case "down":
		p.move(1)
	case "ctrl+f":
		if m.store != nil {
			p.toggleFavorite(m.store)
		}
	case "ctrl+v":
		return m.openVariantPicker(true)
	case "ctrl+u":
		p.clearQuery()
	case "backspace":
		p.backspace()
	case "enter":
		m.selectPickerModel()
	default:
		if text != "" {
			p.appendText(clean(text))
		}
	}
	return nil
}

func (m *model) selectPickerModel() {
	p := m.picker
	if p == nil {
		return
	}
	c, ok := p.current()
	if !ok {
		return
	}
	if m.store == nil {
		m.add("warn", "Session store not available")
		m.picker = nil
		return
	}
	prov, err := m.store.GetProvider(c.Provider)
	if err != nil {
		p.err = err.Error()
		return
	}
	if resolveAPIKey(prov) == "" {
		m.picker = nil
		m.completeDismissed = true
		m.keyPrompt = &apiKeyPrompt{choice: c, variant: p.variant}
		return
	}
	if err := applyModelChoice(m.store, m.agent, c, p.variant); err != nil {
		p.err = err.Error()
		return
	}
	m.refreshModelName()
	m.picker = nil
	m.completeDismissed = false
	meta := fmt.Sprintf("Model changed to %s (%s)", c.Model, c.ProviderLabel)
	if p.variant != "" {
		meta += fmt.Sprintf(" · %s", p.variant)
	}
	m.add("meta", meta)
}

func (m *model) pickerView() string {
	p := m.picker
	if p == nil {
		return ""
	}
	contentW := min(max(m.mainW()-20, 26), 60)
	panelW := contentW + 6
	on := lipgloss.NewStyle().Background(panel)
	textOn := on.Foreground(fg)
	mutedOn := on.Foreground(dim)
	strongOn := on.Foreground(fg).Bold(true)
	fieldOn := lipgloss.NewStyle().Background(field)

	searchText := "Search models"
	searchStyle := mutedOn
	if p.query != "" {
		searchText = p.query + "▌"
		searchStyle = textOn
	}
	searchLeft := mutedOn.Render("⌕ ") + searchStyle.Render(searchText)
	searchRight := mutedOn.Render("esc")
	gap := max(contentW-lipgloss.Width(searchLeft)-lipgloss.Width(searchRight), 1)
	searchLine := fieldOn.Render(searchLeft + strings.Repeat(" ", gap) + searchRight)

	lines := []string{searchLine, ""}

	maxItems := min(max(m.height-21, 3), 10)
	total := len(p.items)
	if total == 0 {
		lines = append(lines, mutedOn.Render("  No models match"))
		if p.query != "" {
			lines[len(lines)-1] = mutedOn.Render(fmt.Sprintf("  No models match %q", p.query))
		}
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
		lastSection := ""
		for i := start; i < end; i++ {
			c := p.items[i]
			section := "Models"
			if c.Favorite {
				section = "Favorites"
			}
			if section != lastSection {
				if lastSection != "" {
					lines = append(lines, "")
				}
				lines = append(lines, strongOn.Render(section))
				lastSection = section
			}
			lines = append(lines, p.renderChoiceOn(c, i == p.selected, contentW, on, textOn, mutedOn))
		}
		if end < total {
			lines = append(lines, mutedOn.Render("  ↓ more"))
		}
	}

	variantLabel := p.variant
	if variantLabel == "" {
		variantLabel = "default"
	}
	lines = append(lines,
		"",
		mutedOn.Render(" enter select  ·  ctrl+f favorite  ·  esc close"),
		mutedOn.Render(" ctrl+v variant: ")+lipgloss.NewStyle().Background(panel).Foreground(orange).Bold(true).Render(variantLabel),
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

func (p *modelPicker) renderChoiceOn(c modelChoice, selected bool, width int, on, textOn, mutedOn lipgloss.Style) string {
	star := "☆"
	if c.Favorite {
		star = "★"
	}
	starWidth := lipgloss.Width(star)
	display := strings.TrimSpace(c.Name)
	if display == "" {
		display = c.Model
	}
	left := " " + display + "  " + c.ProviderLabel
	left = short(left, max(width-starWidth-3, 1))
	pad := max(width-lipgloss.Width(left)-starWidth-1, 1)
	if selected {
		row := left + strings.Repeat(" ", pad) + star
		return lipgloss.NewStyle().
			Background(lipgloss.Color("#2b4a7a")).
			Foreground(fg).
			Bold(true).
			Width(width).
			Render(row)
	}
	starText := mutedOn.Render(star)
	if c.Favorite {
		starText = on.Foreground(orange).Render(star)
	}
	return textOn.Render(left) + on.Render(strings.Repeat(" ", pad)) + starText
}
