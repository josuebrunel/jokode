package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/project"
)

// ---------------------------------------------------------------- main

func newAgentSessionID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func resolveSession(store *SessionStore, sessionID string, continueLast bool) (*Session, error) {
	if sessionID != "" {
		return store.LoadSession(sessionID)
	}
	if continueLast {
		sessions, err := store.ListSessions(1)
		if err != nil {
			return nil, err
		}
		if len(sessions) == 0 {
			return nil, nil
		}
		return store.LoadSession(sessions[0].ID)
	}
	return nil, nil
}

func applySessionToAgent(agent *Agent, session *Session) {
	agent.history = session.Messages
	agent.sessionID = session.ID
	agent.title = session.Title
	agent.createdAt = session.CreatedAt
	agent.sessionPromptTokens = session.PromptTokens
	agent.sessionCachedTokens = session.CachedTokens
	agent.sessionOutputTokens = session.OutputTokens
}

func prepareRuntime(store *SessionStore, overrides RuntimeOverrides) (*Agent, *os.Root, error) {
	cfg, err := store.ResolveConfigWithOverrides(overrides)
	if err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, nil, err
	}
	limit, _ := strconv.Atoi(os.Getenv("CONTEXT"))
	if limit <= 0 {
		limit = 128_000
	}
	agentsMD := project.LoadAgentsMD(root, store.DefaultAgentsMD())
	systemPrompt := "You are a concise coding agent. Read files before editing them. Use the tools to do the work."
	if agentsMD != "" {
		systemPrompt += "\n\nProject notes (AGENTS.md):\n" + agentsMD
	}
	agent := &Agent{
		provider:     cfg.Provider.Name,
		baseURL:      cfg.BaseURL,
		key:          cfg.APIKey,
		model:        cfg.Model,
		effort:       cfg.Variant,
		root:         root,
		contextLimit: limit,
		history:      []Message{{Role: "system", Content: systemPrompt}},
		store:        store,
	}
	return agent, root, nil
}

func sessionHasExchange(history []Message) bool {
	hasUser, hasAssistant := false, false
	for _, msg := range history {
		switch msg.Role {
		case "user":
			hasUser = true
		case "assistant":
			hasAssistant = true
		}
	}
	return hasUser && hasAssistant
}

func saveAgentSession(store *SessionStore, agent *Agent) error {
	if !sessionHasExchange(agent.history) {
		return nil
	}
	session := &Session{
		ID:           agent.sessionID,
		Title:        agent.title,
		Model:        agent.model,
		CreatedAt:    agent.createdAt,
		Messages:     agent.history,
		PromptTokens: agent.sessionPromptTokens,
		CachedTokens: agent.sessionCachedTokens,
		OutputTokens: agent.sessionOutputTokens,
	}
	if err := store.SaveSession(session); err != nil {
		return err
	}
	agent.createdAt = session.CreatedAt
	return nil
}

func runTUI(opts cliOptions) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	resumed, err := resolveSession(store, opts.sessionID, opts.continueLast)
	if err != nil {
		return err
	}
	agent, root, err := prepareRuntime(store, opts.overrides)
	if err != nil {
		return err
	}
	agent.permissionOverrides = opts.permissions
	defer root.Close()

	agent.sessionID = newAgentSessionID()
	m := newModel(agent)
	if resumed != nil {
		m.applySession(resumed)
		m.add("meta", fmt.Sprintf("Resumed session %s (%s)", resumed.ID, resumed.Title))
		m.render()
	}
	p := tea.NewProgram(m)
	agent.send = p.Send
	_, err = p.Run()

	if saveErr := saveAgentSession(store, agent); saveErr != nil && err == nil {
		err = saveErr
	}
	return err
}

func runHeadless(opts cliOptions, stdout, stderr io.Writer, stdin io.Reader) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	resumed, err := resolveSession(store, opts.sessionID, opts.continueLast)
	if err != nil {
		return err
	}
	agent, root, err := prepareRuntime(store, opts.overrides)
	if err != nil {
		return err
	}
	agent.permissionOverrides = opts.permissions
	defer root.Close()

	agent.sessionID = newAgentSessionID()
	if resumed != nil {
		applySessionToAgent(agent, resumed)
	}
	if agent.title == "" {
		agent.title = clean(opts.runMessage)
	}

	var runErr error
	reader := bufio.NewReader(stdin)
	agent.send = func(msg tea.Msg) {
		switch m := msg.(type) {
		case deltaMsg:
			fmt.Fprint(stdout, string(m))
		case toolMsg:
			fmt.Fprintf(stderr, "\n[tool] %s\n", string(m))
		case thoughtMsg:
			fmt.Fprintln(stderr, "[thinking]")
		case approvalMsg:
			if opts.autoApprove {
				m.reply <- true
				return
			}
			m.reply <- promptHeadlessApproval(&m, reader, stderr, store)
		case warnMsg:
			fmt.Fprintf(stderr, "\n[warn] %s\n", string(m))
		case doneMsg:
			if m.err != nil {
				runErr = m.err
			}
		}
	}

	agent.Run(context.Background(), opts.runMessage, false)
	fmt.Fprintln(stdout)
	saveErr := saveAgentSession(store, agent)
	if runErr != nil {
		return runErr
	}
	return saveErr
}

func runInit() error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	providers, err := store.ListProviders()
	if err != nil {
		return err
	}
	active, err := store.ActiveProviderName()
	if err != nil {
		return err
	}

	cfgPath := store.ConfigPath()
	fmt.Println("jokod initialized")
	fmt.Printf("  database:  ~/.jokod/jokod.db\n")
	if store.configCreated {
		fmt.Printf("  config:    %s (created)\n", cfgPath)
	} else {
		fmt.Printf("  config:    %s\n", cfgPath)
	}
	fmt.Println("  providers:")
	for _, p := range providers {
		marker := " "
		if p.Name == active {
			marker = "*"
		}
		keyState := "missing api_key (" + p.APIKeyEnv + ")"
		if resolveAPIKey(&p) != "" {
			keyState = "key set"
		}
		fmt.Printf("    %s %-10s %-50s %s\n", marker, p.Name, p.BaseURL, keyState)
	}
	fmt.Println()
	fmt.Printf("Set providers.<name>.api_key in %s (or the matching env var) and run: jokod\n", cfgPath)
	return nil
}
