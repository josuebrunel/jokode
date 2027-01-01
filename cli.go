package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
)

type cliCommand int

const (
	cmdTUI cliCommand = iota
	cmdInit
	cmdSessions
	cmdModels
	cmdSync
	cmdRun
)

type cliOptions struct {
	command        cliCommand
	overrides      RuntimeOverrides
	sessionID      string
	continueLast   bool
	runMessage     string
	modelsProvider string
	syncSource     string
	limit          int
	autoApprove    bool
}

func parseArgs(args []string) (cliOptions, error) {
	opts := cliOptions{limit: 50}
	task := ""
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "init", "sessions", "resume", "continue", "models", "sync", "sync-models", "run":
			task = args[0]
			if task == "sync-models" {
				task = "sync"
			}
			rest = args[1:]
		default:
			return opts, fmt.Errorf("unexpected argument: %s", args[0])
		}
	}

	var positional string
	if (task == "resume" || task == "models" || task == "sync") && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		positional = rest[0]
		rest = rest[1:]
	}

	fs := flag.NewFlagSet("jokod", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var initFlag, sessionsFlag, modelsFlag, syncFlag bool
	var resumeFlag string
	fs.BoolVar(&initFlag, "init", false, "initialize config and database")
	fs.BoolVar(&sessionsFlag, "sessions", false, "list saved sessions")
	fs.BoolVar(&sessionsFlag, "list-sessions", false, "list saved sessions")
	fs.BoolVar(&modelsFlag, "models", false, "list available models")
	fs.BoolVar(&syncFlag, "sync", false, "sync the provider/model catalog")
	fs.StringVar(&resumeFlag, "resume", "", "resume a session by ID")
	fs.StringVar(&resumeFlag, "session", "", "resume a session by ID")
	fs.StringVar(&resumeFlag, "s", "", "resume a session by ID")
	fs.BoolVar(&opts.continueLast, "continue", false, "continue the last session")
	fs.BoolVar(&opts.continueLast, "c", false, "continue the last session")
	fs.StringVar(&opts.runMessage, "run", "", "run a message headlessly")
	fs.StringVar(&opts.runMessage, "p", "", "run a message headlessly")
	fs.StringVar(&opts.runMessage, "prompt", "", "run a message headlessly")
	fs.BoolVar(&opts.autoApprove, "auto", false, "auto-approve tool calls during run")
	fs.IntVar(&opts.limit, "limit", 50, "maximum sessions to list")
	fs.IntVar(&opts.limit, "n", 50, "maximum sessions to list")
	fs.StringVar(&opts.overrides.Provider, "provider", "", "provider for this run (not saved)")
	fs.StringVar(&opts.overrides.Model, "model", "", "model for this run (not saved)")
	fs.StringVar(&opts.overrides.Variant, "variant", "", "reasoning variant for this run (not saved)")
	fs.StringVar(&opts.overrides.BaseURL, "base-url", "", "API base URL for this run (not saved)")
	fs.StringVar(&opts.syncSource, "source", "", "catalog URL or local file for sync")
	fs.StringVar(&opts.syncSource, "catalog", "", "catalog URL or local file for sync")
	fs.StringVar(&opts.syncSource, "url", "", "catalog URL for sync")
	if err := fs.Parse(rest); err != nil {
		return opts, err
	}
	runFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "run" || f.Name == "p" || f.Name == "prompt" {
			runFlagSet = true
		}
	})

	if resumeFlag != "" {
		if opts.sessionID != "" && opts.sessionID != resumeFlag {
			return opts, fmt.Errorf("session ID provided more than once")
		}
		opts.sessionID = resumeFlag
	}
	argsLeft := fs.Args()
	switch task {
	case "init":
		opts.command = cmdInit
	case "sessions":
		opts.command = cmdSessions
	case "models":
		opts.command = cmdModels
		if positional != "" {
			opts.modelsProvider = positional
		}
		if opts.modelsProvider == "" && len(argsLeft) > 0 {
			opts.modelsProvider = argsLeft[0]
			argsLeft = argsLeft[1:]
		}
	case "sync":
		opts.command = cmdSync
		if positional != "" {
			if opts.syncSource != "" && opts.syncSource != positional {
				return opts, fmt.Errorf("catalog source provided more than once")
			}
			opts.syncSource = positional
		}
		if opts.syncSource == "" && len(argsLeft) > 0 {
			opts.syncSource = argsLeft[0]
			argsLeft = argsLeft[1:]
		}
	case "resume":
		if positional != "" {
			opts.sessionID = positional
		}
		if opts.sessionID == "" && len(argsLeft) > 0 {
			opts.sessionID = argsLeft[0]
			argsLeft = argsLeft[1:]
		}
		if opts.sessionID == "" {
			return opts, fmt.Errorf("resume requires a session ID")
		}
		if opts.continueLast {
			return opts, fmt.Errorf("resume and continue cannot be combined")
		}
		opts.command = cmdTUI
	case "continue":
		if opts.sessionID != "" {
			return opts, fmt.Errorf("continue and resume cannot be combined")
		}
		opts.continueLast = true
		opts.command = cmdTUI
	case "run":
		opts.command = cmdRun
	}
	if len(argsLeft) > 0 {
		switch task {
		case "run":
			msg := strings.TrimSpace(strings.Join(argsLeft, " "))
			if opts.runMessage != "" && msg != "" {
				return opts, fmt.Errorf("message provided more than once")
			}
			if opts.runMessage == "" {
				opts.runMessage = msg
			}
		case "resume", "models", "sync":
			return opts, fmt.Errorf("unexpected argument: %s", argsLeft[0])
		default:
			return opts, fmt.Errorf("unexpected argument: %s", argsLeft[0])
		}
	}
	if opts.limit <= 0 {
		return opts, fmt.Errorf("limit must be positive")
	}

	// Top-level flag commands.
	flagCommands := 0
	if initFlag {
		flagCommands++
	}
	if sessionsFlag {
		flagCommands++
	}
	if modelsFlag {
		flagCommands++
	}
	if syncFlag {
		flagCommands++
	}
	if flagCommands > 1 {
		return opts, fmt.Errorf("init, sessions, models and sync flags cannot be combined")
	}
	if task == "" {
		switch {
		case initFlag:
			opts.command = cmdInit
		case sessionsFlag:
			opts.command = cmdSessions
		case modelsFlag:
			opts.command = cmdModels
		case syncFlag:
			opts.command = cmdSync
		default:
			if opts.sessionID != "" && opts.continueLast {
				return opts, fmt.Errorf("continue and resume cannot be combined")
			}
			if runFlagSet {
				opts.command = cmdRun
			} else {
				opts.command = cmdTUI
			}
		}
	} else {
		if initFlag || sessionsFlag || modelsFlag || syncFlag {
			return opts, fmt.Errorf("%s cannot be combined with other commands", task)
		}
	}

	switch opts.command {
	case cmdInit, cmdSessions, cmdModels, cmdSync:
		if opts.sessionID != "" || opts.continueLast || runFlagSet {
			return opts, fmt.Errorf("command cannot be combined with resume, continue or run")
		}
		if opts.command == cmdModels && opts.modelsProvider == "" {
			opts.modelsProvider = opts.overrides.Provider
		}
	case cmdRun:
		if strings.TrimSpace(opts.runMessage) == "" {
			return opts, fmt.Errorf("run requires a message")
		}
		if opts.sessionID != "" && opts.continueLast {
			return opts, fmt.Errorf("continue and resume cannot be combined")
		}
	case cmdTUI:
		if opts.sessionID != "" && opts.continueLast {
			return opts, fmt.Errorf("continue and resume cannot be combined")
		}
	}
	return opts, nil
}

func printSessions(w io.Writer, sessions []SessionSummary) {
	if len(sessions) == 0 {
		fmt.Fprintln(w, "No sessions found")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tUPDATED\tMODEL\tTOKENS\tTITLE")
	for _, session := range sessions {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s/%s\t%s\n",
			session.ID, session.FormatTime(session.UpdatedAt), session.Model,
			kilo(session.PromptTokens), kilo(session.OutputTokens), session.Title)
	}
	tw.Flush()
}

func runSessions(limit int) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()
	sessions, err := store.ListSessions(limit)
	if err != nil {
		return err
	}
	printSessions(os.Stdout, sessions)
	return nil
}

func writeModels(w io.Writer, store *SessionStore, providerFilter string) error {
	filter := strings.ToLower(strings.TrimSpace(providerFilter))
	if filter != "" {
		if _, err := store.GetProvider(filter); err != nil {
			return err
		}
	}
	providers, err := store.ListProviders()
	if err != nil {
		return err
	}
	for _, p := range providers {
		if filter != "" && p.Name != filter {
			continue
		}
		if !p.Enabled && filter == "" {
			continue
		}
		models, err := store.ListModels(p.Name)
		if err != nil {
			return err
		}
		for _, model := range models {
			fmt.Fprintf(w, "%s/%s\n", p.Name, model)
		}
	}
	return nil
}

func runModels(providerFilter string) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()
	return writeModels(os.Stdout, store, providerFilter)
}
