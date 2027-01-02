package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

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
		if m.agent != nil {
			m.agent.title = m.title
		}
	}

	// Add mode note to user message
	planMode := m.planMode
	fullPrompt := fmt.Sprintf("[%s]\n%s", m.modeNote(), prompt)
	m.add("user", prompt)
	m.view.GotoBottom()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.started, m.chars, m.runOutput, m.runCost = cancel, time.Now(), 0, 0, 0
	m.phase, m.toolAction, m.toolDetail, m.toolTail = phaseWaiting, "", "", ""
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
		m.runCost = 0
		m.title = "New session"
		if m.agent != nil {
			m.agent.title = m.title
		}
		m.inputHistory = nil
		m.resetHistoryNavigation()
		m.add("meta", "History cleared")
		return nil
	case "/compact":
		if m.agent == nil {
			m.add("warn", "Agent is not available")
			return nil
		}
		res := m.agent.compactHistory(context.Background())
		m.add("meta", res.Message())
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
			return m.openVariantPicker(false)
		}
		value := parts[1]
		if strings.EqualFold(value, "default") {
			value = ""
		}
		prev := m.agent.effort
		m.agent.effort = value
		if m.store != nil {
			if err := m.store.SetVariant(value); err != nil {
				m.agent.effort = prev
				m.add("warn", fmt.Sprintf("Failed to save variant: %v", err))
				return nil
			}
		}
		m.add("meta", fmt.Sprintf("Variant changed to %s", variantLabel(value)))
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
	case "/undo":
		if m.agent == nil || m.agent.root == nil {
			m.add("warn", "Workspace checkpoint is not available")
			return nil
		}
		meta, err := m.agent.undoLastCheckpoint()
		if err != nil {
			if errors.Is(err, errNoCheckpoint) {
				m.add("meta", "No checkpoint to undo")
			} else {
				m.add("warn", "Undo failed: "+err.Error())
			}
			return nil
		}
		m.add("meta", fmt.Sprintf("Restored checkpoint %s (turn %d, %d files)", meta.ID, meta.Turn, meta.Files))
		return nil
	case "/init":
		m.blocks = nil
		m.agent.history = []Message{m.agent.history[0]} // Keep system prompt
		m.agent.resetSessionUsage()
		m.usage = usageMsg{}
		m.sessionUsage = usageMsg{}
		m.runCost = 0
		m.title = "New session"
		if m.agent != nil {
			m.agent.title = m.title
		}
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
	spec, _ := m.store.ModelSpec(p.Name, p.DefaultModel)
	m.agent.applyCatalogSpec(spec)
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
	m.runCost = 0
	m.sessionUsage.prompt = session.PromptTokens
	m.sessionUsage.cached = session.CachedTokens
	m.sessionUsage.cacheWrite = 0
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
