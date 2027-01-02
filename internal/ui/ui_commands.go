package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/format"
	"github.com/josuebrunel/jokod/internal/infra/mcp"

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
		m.blocks = append(m.blocks, block{kind: "user", text: format.Clean(prompt), queued: true})
		m.view.GotoBottom()
		m.Render()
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
		m.title = format.Clean(prompt)
		if m.agent != nil {
			m.agent.Title = m.title
		}
	}

	// Add mode note to user message
	planMode := m.planMode
	fullPrompt := fmt.Sprintf("[%s]\n%s", m.modeNote(), prompt)
	m.Add("user", prompt)
	m.view.GotoBottom()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.started, m.chars, m.runOutput, m.runCost = cancel, time.Now(), 0, 0, 0
	m.phase, m.toolAction, m.toolDetail, m.toolTail = app.PhaseWaiting, "", "", ""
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
		m.agent.History = []domain.Message{m.agent.History[0]} // Keep system prompt
		m.agent.ResetSessionUsage()
		m.usage = app.UsageMsg{}
		m.sessionUsage = app.UsageMsg{}
		m.runCost = 0
		m.title = "New session"
		if m.agent != nil {
			m.agent.Title = m.title
		}
		m.inputHistory = nil
		m.resetHistoryNavigation()
		m.Add("meta", "History cleared")
		return nil
	case "/compact":
		if m.agent == nil {
			m.Add("warn", "app.Agent is not available")
			return nil
		}
		res := m.agent.CompactHistory(context.Background())
		m.Add("meta", res.Message())
		return nil
	case "/copy":
		text := m.lastAssistantText()
		if text == "" {
			m.Add("warn", "Nothing to copy")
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
		prev := m.agent.Effort
		m.agent.Effort = value
		if m.store != nil {
			if err := m.store.SetVariant(value); err != nil {
				m.agent.Effort = prev
				m.Add("warn", fmt.Sprintf("Failed to save variant: %v", err))
				return nil
			}
		}
		m.Add("meta", fmt.Sprintf("Variant changed to %s", variantLabel(value)))
		return nil
	case "/provider":
		if len(parts) < 2 {
			return m.openProviderPicker()
		}
		return m.switchProvider(strings.ToLower(parts[1]))
	case "/models":
		providerName := ""
		if len(parts) > 1 {
			providerName = strings.ToLower(parts[1])
		}
		return m.openModelPicker(providerName)
	case "/mcp":
		return m.handleMCPCommand(parts[1:])
	case "/sessions":
		return m.showSessionList()
	case "/resume":
		if len(parts) < 2 {
			return m.openSessionPicker()
		}
		return m.resumeSession(parts[1])
	case "/search":
		if len(parts) < 2 {
			m.Add("warn", "Usage: /search <words>")
			return nil
		}
		query := strings.Join(parts[1:], " ")
		return m.searchMessages(query)
	case "/quit":
		return tea.Quit
	case "/exit":
		return tea.Quit
	case "/undo":
		if m.agent == nil || m.agent.Root == nil {
			m.Add("warn", "Workspace checkpoint is not available")
			return nil
		}
		meta, err := m.agent.UndoLastCheckpoint()
		if err != nil {
			if errors.Is(err, app.ErrNoCheckpoint) {
				m.Add("meta", "No checkpoint to undo")
			} else {
				m.Add("warn", "Undo failed: "+err.Error())
			}
			return nil
		}
		m.Add("meta", fmt.Sprintf("Restored checkpoint %s (turn %d, %d files)", meta.ID, meta.Turn, meta.Files))
		return nil
	case "/init":
		m.blocks = nil
		m.agent.History = []domain.Message{m.agent.History[0]} // Keep system prompt
		m.agent.ResetSessionUsage()
		m.usage = app.UsageMsg{}
		m.sessionUsage = app.UsageMsg{}
		m.runCost = 0
		m.title = "New session"
		if m.agent != nil {
			m.agent.Title = m.title
		}
		m.inputHistory = nil
		m.resetHistoryNavigation()
		m.Add("meta", "domain.Session initialized")
		return nil
	default:
		m.Add("warn", fmt.Sprintf("Unknown command: %s", parts[0]))
		return nil
	}
}

func (m *model) showProviders() {
	_ = m.openProviderPicker()
}

func (m *model) switchProvider(name string) tea.Cmd {
	if m.store == nil {
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	p, err := m.store.GetProvider(name)
	if err != nil {
		m.Add("warn", err.Error())
		return nil
	}
	if !p.Enabled {
		m.Add("warn", fmt.Sprintf("domain.Provider %s is disabled", p.Name))
		return nil
	}
	if err := m.store.SetActiveProvider(p.Name); err != nil {
		m.Add("warn", fmt.Sprintf("Failed to save provider preference: %v", err))
		return nil
	}
	key := domain.ResolveAPIKey(p)
	m.agent.Provider = p.Name
	m.agent.BaseURL = domain.EffectiveBaseURL(p, "")
	m.agent.Key = key
	m.agent.Model = p.DefaultModel
	spec, _ := m.store.ModelSpec(p.Name, p.DefaultModel)
	m.agent.ApplyCatalogSpec(spec)
	m.refreshModelName()
	if key == "" {
		m.Add("warn", fmt.Sprintf("domain.Provider changed to %s (model %s), but providers.%s.api_key is not set in %s (or %s)",
			p.Name, p.DefaultModel, p.Name, m.store.ConfigPath(), p.APIKeyEnv))
	} else {
		m.Add("meta", fmt.Sprintf("domain.Provider changed to %s (model %s)", p.Name, p.DefaultModel))
	}
	return nil
}

func (m *model) showSessionList() tea.Cmd {
	return m.openSessionPicker()
}

func (m *model) ApplySession(session *domain.Session) {
	app.ApplySessionToAgent(m.agent, session)
	m.usage = app.UsageMsg{}
	m.runCost = 0
	m.sessionUsage.Prompt = session.PromptTokens
	m.sessionUsage.Cached = session.CachedTokens
	m.sessionUsage.CacheWrite = 0
	m.sessionUsage.Output = session.OutputTokens
	m.sessionUsage.Total = session.PromptTokens + session.OutputTokens
	m.title = session.Title
	m.inputHistory = userPromptsFromMessages(session.Messages)
	m.resetHistoryNavigation()
	m.blocks = []block{}
}

func (m *model) handleMCPCommand(args []string) tea.Cmd {
	if m.store == nil {
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	if len(args) == 0 {
		return m.openMCPPicker()
	}
	cmd, err := app.ParseMCPCommand(args)
	if err != nil {
		m.Add("warn", err.Error())
		return nil
	}
	switch cmd.Action {
	case "list":
		return m.openMCPPicker()
	case "add":
		existed, err := m.store.SetMCPServer(cmd.Name, cmd.Server)
		if err != nil {
			m.Add("warn", fmt.Sprintf("Failed to save MCP server: %v", err))
			return nil
		}
		m.reloadMCP()
		verb := "Added"
		if existed {
			verb = "Updated"
		}
		m.Add("meta", fmt.Sprintf("%s MCP server %s (%s)", verb, cmd.Name, app.MCPServerSummary(cmd.Server)))
	case "remove":
		if err := m.store.DeleteMCPServer(cmd.Name); err != nil {
			m.Add("warn", fmt.Sprintf("Failed to remove MCP server: %v", err))
			return nil
		}
		m.reloadMCP()
		m.Add("meta", fmt.Sprintf("Removed MCP server %s", cmd.Name))
	}
	return nil
}

// reloadMCP swaps the agent's MCP manager after a config change so new or
// removed servers take effect without restarting the TUI.
func (m *model) reloadMCP() {
	if m.agent == nil || m.store == nil {
		return
	}
	cfg, err := m.store.LoadMCPConfig()
	if err != nil {
		m.Add("warn", fmt.Sprintf("Failed to reload MCP configuration: %v", err))
		return
	}
	mgr := mcp.NewManager(*cfg)
	old := m.agent.MCP
	if mgr.HasServers() {
		m.agent.MCP = mgr
	} else {
		_ = mgr.Close()
		m.agent.MCP = nil
	}
	if old != nil {
		_ = old.Close()
	}
}

// startFreshSession clears the live transcript and rotates the session id so
// a deleted current session is not recreated on the next save.
func (m *model) startFreshSession() {
	m.blocks = nil
	if m.agent != nil {
		m.agent.SessionID = app.NewSessionID()
		if len(m.agent.History) > 0 {
			m.agent.History = []domain.Message{m.agent.History[0]}
		} else {
			m.agent.History = nil
		}
		m.agent.ResetSessionUsage()
		m.agent.CreatedAt = 0
		m.agent.Title = "New session"
	}
	m.usage = app.UsageMsg{}
	m.sessionUsage = app.UsageMsg{}
	m.runCost = 0
	m.title = "New session"
	m.inputHistory = nil
	m.resetHistoryNavigation()
}

func (m *model) resumeSession(id string) tea.Cmd {
	if m.store == nil {
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	session, err := m.store.LoadSession(id)
	if err != nil {
		m.Add("warn", fmt.Sprintf("Failed to load session: %v", err))
		return nil
	}
	m.ApplySession(session)
	m.Add("meta", fmt.Sprintf("Resumed session %s (%s)", id, session.Title))
	m.Render()
	return nil
}

func (m *model) searchMessages(query string) tea.Cmd {
	if m.store == nil {
		m.Add("warn", "domain.Session store not available")
		return nil
	}
	results, err := m.store.SearchMessages(query, 20)
	if err != nil {
		m.Add("warn", fmt.Sprintf("Search failed: %v", err))
		return nil
	}
	if len(results) == 0 {
		m.Add("meta", fmt.Sprintf("No results for: %s", query))
		return nil
	}
	return m.openSearchPicker(query, results)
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
		for i := len(m.agent.History) - 1; i >= 0; i-- {
			if m.agent.History[i].Role == "assistant" {
				if text := strings.TrimSpace(m.agent.History[i].Content); text != "" {
					return text
				}
			}
		}
	}
	return ""
}
