package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/josuebrunel/jokod/internal/app"
	"github.com/josuebrunel/jokod/internal/domain"
	"github.com/josuebrunel/jokod/internal/format"
	"github.com/josuebrunel/jokod/internal/infra/mcp"
	"github.com/josuebrunel/jokod/internal/infra/store"
	"github.com/josuebrunel/jokod/internal/ui"

	tea "charm.land/bubbletea/v2"
	"github.com/josuebrunel/jokod/internal/project"
)

// ---------------------------------------------------------------- main

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func resolveSession(store *store.SessionStore, sessionID string, continueLast bool) (*domain.Session, error) {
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

func prepareRuntime(store *store.SessionStore, overrides domain.RuntimeOverrides) (*app.Agent, *os.Root, *domain.RuntimeConfig, error) {
	cfg, err := store.ResolveConfigWithOverrides(overrides)
	if err != nil {
		return nil, nil, nil, err
	}
	bashGuard, err := domain.NewBashGuard(cfg.DangerousBashAction, cfg.DangerousBashPatterns)
	if err != nil {
		return nil, nil, nil, err
	}
	mcpCfg, err := store.LoadMCPConfig()
	if err != nil {
		return nil, nil, nil, err
	}
	mcpMgr := mcp.NewManager(*mcpCfg)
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
	agent := &app.Agent{
		Provider:            cfg.Provider.Name,
		BaseURL:             cfg.BaseURL,
		Key:                 cfg.APIKey,
		Model:               cfg.Model,
		Effort:              cfg.Variant,
		Root:                root,
		ContextLimit:        cfg.ContextLimit,
		OutputLimit:         cfg.OutputLimit,
		ContextLocked:       cfg.ContextLocked,
		OutputLocked:        cfg.OutputLocked,
		Pricing:             cfg.Pricing,
		TokenBudget:         cfg.TokenBudget,
		CostBudget:          cfg.CostBudget,
		History:             []domain.Message{{Role: "system", Content: systemPrompt}},
		Store:               store,
		RequestTimeout:      cfg.RequestTimeout,
		TurnTimeout:         cfg.TurnTimeout,
		BashTimeout:         cfg.BashTimeout,
		BashGuard:           bashGuard,
		CompactionThreshold: cfg.CompactionThreshold,
		MaxTurns:            cfg.MaxTurns,
		MaxRetries:          cfg.MaxRetries,
	}
	if mcpMgr.HasServers() {
		agent.MCP = mcpMgr
	} else {
		_ = mcpMgr.Close()
	}
	return agent, root, cfg, nil
}

func runTUI(opts cliOptions) error {
	store, err := store.NewSessionStore()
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
	agent.PermissionOverrides = opts.permissions
	if opts.maxTurns > 0 {
		agent.MaxTurns = opts.maxTurns
	}
	defer root.Close()
	defer agent.StopBashJobs()
	defer agent.CloseMCP()

	logger, closeLog, _, err := openTraceLogger("tui", opts, cfg, os.Stderr, agent.Key)
	if err != nil {
		return err
	}
	defer closeLog()
	agent.Trace = logger
	agent.Trace.Log("run.start", map[string]any{
		"mode": "tui", "provider": agent.Provider, "model": agent.Model,
		"session_id": opts.sessionID, "continue": opts.continueLast,
	})

	agent.SessionID = app.NewSessionID()
	m := ui.NewModel(agent, store)
	if resumed != nil {
		m.ApplySession(resumed)
		m.Add("meta", fmt.Sprintf("Resumed session %s (%s)", resumed.ID, resumed.Title))
		m.Render()
	}
	p := tea.NewProgram(m)
	agent.Send = p.Send
	_, err = p.Run()
	agent.Trace.Log("run.end", map[string]any{"mode": "tui", "session_id": agent.SessionID, "error": errorString(err)})

	if saveErr := app.SaveAgentSession(store, agent); saveErr != nil && err == nil {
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

	store, err := store.NewSessionStore()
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
	agent.PermissionOverrides = opts.permissions
	if opts.maxTurns > 0 {
		agent.MaxTurns = opts.maxTurns
	}
	defer root.Close()
	defer agent.StopBashJobs()
	defer agent.CloseMCP()

	logger, closeLog, _, err := openTraceLogger("headless", opts, cfg, stderr, agent.Key)
	if err != nil {
		return err
	}
	defer closeLog()
	agent.Trace = logger

	agent.SessionID = app.NewSessionID()
	if resumed != nil {
		app.ApplySessionToAgent(agent, resumed)
	}
	planMode := opts.runMode == "plan"
	modeName := "build"
	if planMode {
		modeName = "plan"
	}
	if agent.Title == "" {
		agent.Title = format.Clean(message)
	}
	var emitter *ndjsonEmitter
	if opts.jsonOutput {
		emitter = newNDJSONEmitter(stdout)
	}
	startFields := map[string]any{
		"session_id": agent.SessionID, "provider": agent.Provider, "model": agent.Model,
		"mode": modeName, "resumed": resumed != nil, "auto": opts.autoApprove,
		"context_limit": agent.ContextLimit,
	}
	if agent.OutputLimit > 0 {
		startFields["output_limit"] = agent.OutputLimit
	}
	if agent.TokenBudget > 0 {
		startFields["token_budget"] = agent.TokenBudget
	}
	if agent.CostBudget > 0 {
		startFields["cost_budget"] = agent.CostBudget
	}
	emitter.emit("run_start", startFields)
	agent.Trace.Log("run.start", map[string]any{
		"mode": "headless", "provider": agent.Provider, "model": agent.Model,
		"session_id": agent.SessionID, "resumed": resumed != nil, "auto": opts.autoApprove,
		"plan_mode": planMode, "max_turns": agent.EffectiveMaxTurns(), "timeout": opts.timeout.String(),
		"json": opts.jsonOutput,
	})

	var runErr error
	reader := bufio.NewReader(approvalInput)
	agent.Send = func(msg tea.Msg) {
		switch m := msg.(type) {
		case app.DeltaMsg:
			if emitter != nil {
				emitter.emit("delta", map[string]any{"text": string(m)})
			} else {
				fmt.Fprint(stdout, string(m))
			}
		case app.ThoughtDeltaMsg:
			if emitter != nil {
				emitter.emit("reasoning_delta", map[string]any{"text": string(m)})
			}
		case app.ToolMsg:
			if emitter != nil {
				emitter.emit("tool_call", map[string]any{"summary": string(m)})
			} else {
				fmt.Fprintf(stderr, "\n[tool] %s\n", string(m))
			}
		case app.ToolStartMsg:
			if emitter != nil {
				emitter.emit("tool_start", map[string]any{"name": m.Name, "detail": m.Detail})
			}
		case app.ToolOutputMsg:
			if emitter != nil {
				emitter.emit("tool_output", map[string]any{"name": m.Name, "line": m.Line})
			} else {
				fmt.Fprintf(stderr, "[%s] %s\n", m.Name, m.Line)
			}
		case app.CompactionMsg:
			if emitter != nil {
				emitter.emit("compaction", map[string]any{
					"before_tokens": m.Result.BeforeTokens, "after_tokens": m.Result.AfterTokens,
					"threshold_tokens": m.Result.ThresholdTokens, "source": m.Result.Source,
					"summarized_messages": m.Result.SummarizedMessages, "kept_messages": m.Result.KeptMessages,
					"message": m.Result.Message(),
				})
			} else {
				fmt.Fprintf(stderr, "[compact] %s\n", m.Result.Message())
			}
		case app.ToolEndMsg:
			if emitter != nil {
				fields := map[string]any{
					"name": m.Name, "target": m.Target, "status": "ok", "output_chars": m.OutputChars,
				}
				if m.Err != nil {
					fields["status"] = "error"
					fields["error"] = m.Err.Error()
				}
				emitter.emit("tool_end", fields)
			}
		case app.ThoughtMsg:
			if emitter != nil {
				emitter.emit("thought_start", map[string]any{})
			} else {
				fmt.Fprintln(stderr, "[thinking]")
			}
		case app.ApprovalMsg:
			if emitter != nil {
				emitter.emit("approval", map[string]any{"tool": m.Tool, "target": m.Target, "prompt": m.Prompt})
			}
			if opts.autoApprove {
				if ctx.Err() != nil {
					return
				}
				m.Reply <- true
				if emitter != nil {
					emitter.emit("approval_result", map[string]any{"tool": m.Tool, "target": m.Target, "approved": true})
				}
				return
			}
			approvedCh := make(chan bool, 1)
			go func() { approvedCh <- promptHeadlessApproval(&m, reader, stderr, store) }()
			select {
			case approved := <-approvedCh:
				if emitter != nil {
					emitter.emit("approval_result", map[string]any{"tool": m.Tool, "target": m.Target, "approved": approved})
				}
				m.Reply <- approved
			case <-ctx.Done():
				if emitter != nil {
					emitter.emit("approval_result", map[string]any{
						"tool": m.Tool, "target": m.Target, "approved": false, "cancelled": true,
					})
				}
			}
		case app.WarnMsg:
			if emitter != nil {
				emitter.emit("warning", map[string]any{"message": string(m)})
			} else {
				fmt.Fprintf(stderr, "\n[warn] %s\n", string(m))
			}
		case app.UsageMsg:
			if emitter != nil {
				contextUsed := agent.ContextTokens()
				est := agent.SessionCostEstimate()
				emitter.emit("usage", map[string]any{
					"total": m.Total, "prompt": m.Prompt, "cached": m.Cached,
					"cache_write": m.CacheWrite, "output": m.Output,
					"cost_usd": m.Cost, "session_cost_usd": est.Total,
					"context_used": contextUsed, "context_limit": agent.ContextLimit,
					"context_percent": format.Pct(contextUsed, agent.ContextLimit),
				})
			}
		case app.DoneMsg:
			if m.Err != nil {
				runErr = m.Err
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
	saveErr := app.SaveAgentSession(store, agent)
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
	contextUsed := agent.ContextTokens()
	costEstimate := agent.SessionCostEstimate()
	if emitter != nil {
		fields := map[string]any{
			"status": status, "session_id": agent.SessionID, "content": lastAssistantContent(agent.History),
			"prompt_tokens": agent.SessionPromptTokens, "cached_tokens": agent.SessionCachedTokens,
			"cache_write_tokens": agent.SessionCacheWriteTokens,
			"output_tokens":      agent.SessionOutputTokens,
			"total_tokens":       agent.SessionTotalTokens(),
			"cost_usd":           costEstimate.Total,
			"context_used":       contextUsed,
			"context_limit":      agent.ContextLimit,
			"context_percent":    format.Pct(contextUsed, agent.ContextLimit),
		}
		if agent.OutputLimit > 0 {
			fields["output_limit"] = agent.OutputLimit
		}
		if agent.TokenBudget > 0 {
			fields["token_budget"] = agent.TokenBudget
		}
		if agent.CostBudget > 0 {
			fields["cost_budget"] = agent.CostBudget
		}
		if finalErr != nil {
			fields["error"] = finalErr.Error()
		}
		emitter.emit("result", fields)
	} else {
		fmt.Fprintln(stdout)
		fmt.Fprintf(stderr, "[usage] context %d%% (%s) · %s in / %s out · %s\n",
			format.Pct(contextUsed, agent.ContextLimit), domain.FormatContextUsage(contextUsed, agent.ContextLimit),
			format.Kilo(agent.SessionPromptTokens), format.Kilo(agent.SessionOutputTokens), domain.FormatCost(costEstimate.Total))
	}
	agent.Trace.Log("run.end", map[string]any{
		"mode": "headless", "session_id": agent.SessionID, "error": errorString(finalErr),
		"prompt_tokens": agent.SessionPromptTokens, "output_tokens": agent.SessionOutputTokens,
		"cost_usd": costEstimate.Total, "context_used": contextUsed, "context_limit": agent.ContextLimit,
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
	meta, err := app.UndoLatestCheckpoint(root, cwd)
	if errors.Is(err, app.ErrNoCheckpoint) {
		return fmt.Errorf("no checkpoints to undo")
	}
	if err != nil {
		return err
	}
	fmt.Printf("Restored checkpoint %s (turn %d, %d files)\n", meta.ID, meta.Turn, meta.Files)
	return nil
}

func runInit() error {
	store, err := store.NewSessionStore()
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
	if store.ConfigCreated() {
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
		if domain.ResolveAPIKey(&p) != "" {
			keyState = "key set"
		}
		fmt.Printf("    %s %-10s %-50s %s\n", marker, p.Name, p.BaseURL, keyState)
	}
	fmt.Println()
	fmt.Printf("Set providers.<name>.api_key in %s (or the matching env var) and run: jokod\n", cfgPath)
	return nil
}
