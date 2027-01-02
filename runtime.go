package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/project"
)

// ---------------------------------------------------------------- main

func newAgentSessionID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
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
	agent.sessionCacheWriteTokens = 0
	agent.lastContextTokens = 0
	agent.contextBaselineEstimate = 0
}

func prepareRuntime(store *SessionStore, overrides RuntimeOverrides) (*Agent, *os.Root, *RuntimeConfig, error) {
	cfg, err := store.ResolveConfigWithOverrides(overrides)
	if err != nil {
		return nil, nil, nil, err
	}
	bashGuard, err := newBashGuard(cfg.DangerousBashAction, cfg.DangerousBashPatterns)
	if err != nil {
		return nil, nil, nil, err
	}
	mcpMgr, err := NewMCPManager(store)
	if err != nil {
		return nil, nil, nil, err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		_ = mcpMgr.Close()
		return nil, nil, nil, err
	}
	agentsMD := project.LoadAgentsMD(root, store.DefaultAgentsMD())
	systemPrompt := "You are a concise coding agent. Read files before editing them. Use the tools to do the work."
	if agentsMD != "" {
		systemPrompt += "\n\nProject notes (AGENTS.md):\n" + agentsMD
	}
	agent := &Agent{
		provider:            cfg.Provider.Name,
		baseURL:             cfg.BaseURL,
		key:                 cfg.APIKey,
		model:               cfg.Model,
		effort:              cfg.Variant,
		root:                root,
		contextLimit:        cfg.ContextLimit,
		outputLimit:         cfg.OutputLimit,
		contextLocked:       cfg.ContextLocked,
		outputLocked:        cfg.OutputLocked,
		pricing:             cfg.Pricing,
		tokenBudget:         cfg.TokenBudget,
		costBudget:          cfg.CostBudget,
		history:             []Message{{Role: "system", Content: systemPrompt}},
		store:               store,
		requestTimeout:      cfg.RequestTimeout,
		turnTimeout:         cfg.TurnTimeout,
		bashTimeout:         cfg.BashTimeout,
		bashGuard:           bashGuard,
		compactionThreshold: cfg.CompactionThreshold,
		maxTurns:            cfg.MaxTurns,
		maxRetries:          cfg.MaxRetries,
	}
	if mcpMgr.HasServers() {
		agent.mcp = mcpMgr
	} else {
		_ = mcpMgr.Close()
	}
	return agent, root, cfg, nil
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
	agent, root, cfg, err := prepareRuntime(store, opts.overrides)
	if err != nil {
		return err
	}
	agent.permissionOverrides = opts.permissions
	if opts.maxTurns > 0 {
		agent.maxTurns = opts.maxTurns
	}
	defer root.Close()
	defer agent.stopBashJobs()
	defer agent.closeMCP()

	logger, closeLog, _, err := openTraceLogger("tui", opts, cfg, os.Stderr, agent.key)
	if err != nil {
		return err
	}
	defer closeLog()
	agent.trace = logger
	agent.trace.Log("run.start", map[string]any{
		"mode": "tui", "provider": agent.provider, "model": agent.model,
		"session_id": opts.sessionID, "continue": opts.continueLast,
	})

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
	agent.trace.Log("run.end", map[string]any{"mode": "tui", "session_id": agent.sessionID, "error": errorString(err)})

	if saveErr := saveAgentSession(store, agent); saveErr != nil && err == nil {
		err = saveErr
	}
	return err
}

func runHeadless(opts cliOptions, stdout, stderr io.Writer, stdin io.Reader) error {
	return runHeadlessWithContext(context.Background(), opts, stdout, stderr, stdin)
}

func resolveHeadlessMessage(opts cliOptions, stdin io.Reader) (string, io.Reader, error) {
	message := strings.TrimSpace(opts.runMessage)
	if opts.promptFile != "" {
		b, err := os.ReadFile(opts.promptFile)
		if err != nil {
			return "", stdin, fmt.Errorf("read prompt file: %w", err)
		}
		message = strings.TrimSpace(string(b))
		if message == "" {
			return "", stdin, fmt.Errorf("prompt file %s is empty", opts.promptFile)
		}
		return message, stdin, nil
	}
	if opts.stdinPrompt {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return "", stdin, fmt.Errorf("read prompt from stdin: %w", err)
		}
		message = strings.TrimSpace(string(b))
		if message == "" {
			return "", stdin, fmt.Errorf("stdin prompt is empty")
		}
		return message, strings.NewReader(""), nil
	}
	if message == "" {
		return "", stdin, fmt.Errorf("run requires a message")
	}
	return message, stdin, nil
}

func runHeadlessWithContext(parent context.Context, opts cliOptions, stdout, stderr io.Writer, stdin io.Reader) error {
	message, approvalInput, err := resolveHeadlessMessage(opts, stdin)
	if err != nil {
		return err
	}
	ctx := parent
	var cancel context.CancelFunc
	if opts.timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, opts.timeout)
		defer cancel()
	}

	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()

	resumed, err := resolveSession(store, opts.sessionID, opts.continueLast)
	if err != nil {
		return err
	}
	agent, root, cfg, err := prepareRuntime(store, opts.overrides)
	if err != nil {
		return err
	}
	agent.permissionOverrides = opts.permissions
	if opts.maxTurns > 0 {
		agent.maxTurns = opts.maxTurns
	}
	defer root.Close()
	defer agent.stopBashJobs()
	defer agent.closeMCP()

	logger, closeLog, _, err := openTraceLogger("headless", opts, cfg, stderr, agent.key)
	if err != nil {
		return err
	}
	defer closeLog()
	agent.trace = logger

	agent.sessionID = newAgentSessionID()
	if resumed != nil {
		applySessionToAgent(agent, resumed)
	}
	planMode := opts.runMode == "plan"
	modeName := "build"
	if planMode {
		modeName = "plan"
	}
	if agent.title == "" {
		agent.title = clean(message)
	}
	var emitter *ndjsonEmitter
	if opts.jsonOutput {
		emitter = newNDJSONEmitter(stdout)
	}
	startFields := map[string]any{
		"session_id": agent.sessionID, "provider": agent.provider, "model": agent.model,
		"mode": modeName, "resumed": resumed != nil, "auto": opts.autoApprove,
		"context_limit": agent.contextLimit,
	}
	if agent.outputLimit > 0 {
		startFields["output_limit"] = agent.outputLimit
	}
	if agent.tokenBudget > 0 {
		startFields["token_budget"] = agent.tokenBudget
	}
	if agent.costBudget > 0 {
		startFields["cost_budget"] = agent.costBudget
	}
	emitter.emit("run_start", startFields)
	agent.trace.Log("run.start", map[string]any{
		"mode": "headless", "provider": agent.provider, "model": agent.model,
		"session_id": agent.sessionID, "resumed": resumed != nil, "auto": opts.autoApprove,
		"plan_mode": planMode, "max_turns": agent.effectiveMaxTurns(), "timeout": opts.timeout.String(),
		"json": opts.jsonOutput,
	})

	var runErr error
	reader := bufio.NewReader(approvalInput)
	agent.send = func(msg tea.Msg) {
		switch m := msg.(type) {
		case deltaMsg:
			if emitter != nil {
				emitter.emit("delta", map[string]any{"text": string(m)})
			} else {
				fmt.Fprint(stdout, string(m))
			}
		case thoughtDeltaMsg:
			if emitter != nil {
				emitter.emit("reasoning_delta", map[string]any{"text": string(m)})
			}
		case toolMsg:
			if emitter != nil {
				emitter.emit("tool_call", map[string]any{"summary": string(m)})
			} else {
				fmt.Fprintf(stderr, "\n[tool] %s\n", string(m))
			}
		case toolStartMsg:
			if emitter != nil {
				emitter.emit("tool_start", map[string]any{"name": m.name, "detail": m.detail})
			}
		case toolOutputMsg:
			if emitter != nil {
				emitter.emit("tool_output", map[string]any{"name": m.name, "line": m.line})
			} else {
				fmt.Fprintf(stderr, "[%s] %s\n", m.name, m.line)
			}
		case compactionMsg:
			if emitter != nil {
				emitter.emit("compaction", map[string]any{
					"before_tokens": m.result.BeforeTokens, "after_tokens": m.result.AfterTokens,
					"threshold_tokens": m.result.ThresholdTokens, "source": m.result.Source,
					"summarized_messages": m.result.SummarizedMessages, "kept_messages": m.result.KeptMessages,
					"message": m.result.Message(),
				})
			} else {
				fmt.Fprintf(stderr, "[compact] %s\n", m.result.Message())
			}
		case toolEndMsg:
			if emitter != nil {
				fields := map[string]any{
					"name": m.name, "target": m.target, "status": "ok", "output_chars": m.outputChars,
				}
				if m.err != nil {
					fields["status"] = "error"
					fields["error"] = m.err.Error()
				}
				emitter.emit("tool_end", fields)
			}
		case thoughtMsg:
			if emitter != nil {
				emitter.emit("thought_start", map[string]any{})
			} else {
				fmt.Fprintln(stderr, "[thinking]")
			}
		case approvalMsg:
			if emitter != nil {
				emitter.emit("approval", map[string]any{"tool": m.tool, "target": m.target, "prompt": m.prompt})
			}
			if opts.autoApprove {
				if ctx.Err() != nil {
					return
				}
				m.reply <- true
				if emitter != nil {
					emitter.emit("approval_result", map[string]any{"tool": m.tool, "target": m.target, "approved": true})
				}
				return
			}
			approvedCh := make(chan bool, 1)
			go func() { approvedCh <- promptHeadlessApproval(&m, reader, stderr, store) }()
			select {
			case approved := <-approvedCh:
				if emitter != nil {
					emitter.emit("approval_result", map[string]any{"tool": m.tool, "target": m.target, "approved": approved})
				}
				m.reply <- approved
			case <-ctx.Done():
				if emitter != nil {
					emitter.emit("approval_result", map[string]any{
						"tool": m.tool, "target": m.target, "approved": false, "cancelled": true,
					})
				}
			}
		case warnMsg:
			if emitter != nil {
				emitter.emit("warning", map[string]any{"message": string(m)})
			} else {
				fmt.Fprintf(stderr, "\n[warn] %s\n", string(m))
			}
		case usageMsg:
			if emitter != nil {
				contextUsed := agent.contextTokens()
				est := agent.sessionCostEstimate()
				emitter.emit("usage", map[string]any{
					"total": m.total, "prompt": m.prompt, "cached": m.cached,
					"cache_write": m.cacheWrite, "output": m.output,
					"cost_usd": m.cost, "session_cost_usd": est.Total,
					"context_used": contextUsed, "context_limit": agent.contextLimit,
					"context_percent": pct(contextUsed, agent.contextLimit),
				})
			}
		case doneMsg:
			if m.err != nil {
				runErr = m.err
			}
		}
	}

	agent.Run(ctx, message, planMode)

	finalErr := runErr
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			if opts.timeout > 0 {
				finalErr = fmt.Errorf("run timed out after %s: %w", opts.timeout, ctxErr)
			} else {
				finalErr = fmt.Errorf("run timed out: %w", ctxErr)
			}
		} else {
			finalErr = fmt.Errorf("run cancelled: %w", ctxErr)
		}
	}
	saveErr := saveAgentSession(store, agent)
	if finalErr == nil && saveErr != nil {
		finalErr = saveErr
	}
	status := "ok"
	switch {
	case errors.Is(finalErr, context.Canceled):
		status = "cancelled"
	case errors.Is(finalErr, context.DeadlineExceeded):
		status = "timeout"
	case finalErr != nil:
		status = "error"
	}
	contextUsed := agent.contextTokens()
	costEstimate := agent.sessionCostEstimate()
	if emitter != nil {
		fields := map[string]any{
			"status": status, "session_id": agent.sessionID, "content": lastAssistantContent(agent.history),
			"prompt_tokens": agent.sessionPromptTokens, "cached_tokens": agent.sessionCachedTokens,
			"cache_write_tokens": agent.sessionCacheWriteTokens,
			"output_tokens":      agent.sessionOutputTokens,
			"total_tokens":       agent.sessionTotalTokens(),
			"cost_usd":           costEstimate.Total,
			"context_used":       contextUsed,
			"context_limit":      agent.contextLimit,
			"context_percent":    pct(contextUsed, agent.contextLimit),
		}
		if agent.outputLimit > 0 {
			fields["output_limit"] = agent.outputLimit
		}
		if agent.tokenBudget > 0 {
			fields["token_budget"] = agent.tokenBudget
		}
		if agent.costBudget > 0 {
			fields["cost_budget"] = agent.costBudget
		}
		if finalErr != nil {
			fields["error"] = finalErr.Error()
		}
		emitter.emit("result", fields)
	} else {
		fmt.Fprintln(stdout)
		fmt.Fprintf(stderr, "[usage] context %d%% (%s) · %s in / %s out · %s\n",
			pct(contextUsed, agent.contextLimit), formatContextUsage(contextUsed, agent.contextLimit),
			kilo(agent.sessionPromptTokens), kilo(agent.sessionOutputTokens), formatCost(costEstimate.Total))
	}
	agent.trace.Log("run.end", map[string]any{
		"mode": "headless", "session_id": agent.sessionID, "error": errorString(finalErr),
		"prompt_tokens": agent.sessionPromptTokens, "output_tokens": agent.sessionOutputTokens,
		"cost_usd": costEstimate.Total, "context_used": contextUsed, "context_limit": agent.contextLimit,
	})
	return finalErr
}

func runUndo() error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	meta, err := undoLatestCheckpoint(root, cwd)
	if errors.Is(err, errNoCheckpoint) {
		return fmt.Errorf("no checkpoints to undo")
	}
	if err != nil {
		return err
	}
	fmt.Printf("Restored checkpoint %s (turn %d, %d files)\n", meta.ID, meta.Turn, meta.Files)
	return nil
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
