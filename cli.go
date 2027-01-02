package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/josuebrunel/jokod/internal/permissions"
)

type cliCommand int

const (
	cmdTUI cliCommand = iota
	cmdInit
	cmdSessions
	cmdModels
	cmdSync
	cmdPermissions
	cmdUndo
	cmdRun
	cmdHelp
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
	permissions    map[string]string
	permissionAct  string
	permissionRule string
	debug          bool
	logFile        string
	jsonOutput     bool
	runMode        string
	maxTurns       int
	timeout        time.Duration
	promptFile     string
	stdinPrompt    bool
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("value cannot be empty")
	}
	*s = append(*s, v)
	return nil
}

func parseArgs(args []string) (cliOptions, error) {
	opts := cliOptions{limit: 50}
	task := ""
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "init", "sessions", "resume", "continue", "models", "sync", "sync-models", "permissions", "undo", "run", "help":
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
	fs.BoolVar(&opts.jsonOutput, "json", false, "write NDJSON events during run")
	fs.StringVar(&opts.runMode, "mode", "", "run mode: plan or build")
	fs.IntVar(&opts.maxTurns, "max-turns", 0, "maximum model turns per run")
	fs.DurationVar(&opts.timeout, "timeout", 0, "overall timeout for run")
	fs.DurationVar(&opts.overrides.BashTimeout, "bash-timeout", 0, "timeout for bash commands (e.g. 2m)")
	fs.StringVar(&opts.promptFile, "prompt-file", "", "read run prompt from a file")
	fs.StringVar(&opts.promptFile, "f", "", "read run prompt from a file")
	fs.BoolVar(&opts.stdinPrompt, "stdin", false, "read run prompt from stdin")
	fs.BoolVar(&opts.debug, "debug", false, "write structured debug logs")
	fs.BoolVar(&opts.debug, "verbose", false, "write structured debug logs")
	fs.StringVar(&opts.logFile, "log-file", "", "debug log destination (stderr, off, or a file path)")
	var helpFlag bool
	fs.BoolVar(&helpFlag, "h", false, "show help")
	fs.BoolVar(&helpFlag, "help", false, "show help")
	var allowFlags, denyFlags stringListFlag
	fs.Var(&allowFlags, "allow", "allow tool or tool:target for this run (repeatable)")
	fs.Var(&denyFlags, "deny", "deny tool or tool:target for this run (repeatable)")
	fs.IntVar(&opts.limit, "limit", 50, "maximum sessions to list")
	fs.IntVar(&opts.limit, "n", 50, "maximum sessions to list")
	fs.StringVar(&opts.overrides.Provider, "provider", "", "provider for this run (not saved)")
	fs.StringVar(&opts.overrides.Model, "model", "", "model for this run (not saved)")
	fs.StringVar(&opts.overrides.Variant, "variant", "", "reasoning variant for this run (not saved)")
	fs.StringVar(&opts.overrides.BaseURL, "base-url", "", "API base URL for this run (not saved)")
	fs.IntVar(&opts.overrides.ContextLimit, "context-limit", 0, "context window override for this run")
	fs.IntVar(&opts.overrides.ContextLimit, "context", 0, "context window override for this run")
	fs.IntVar(&opts.overrides.OutputLimit, "output-limit", 0, "output token limit override for this run")
	fs.IntVar(&opts.overrides.TokenBudget, "token-budget", 0, "maximum session tokens for this run")
	fs.IntVar(&opts.overrides.CompactionThreshold, "compact-threshold", 0, "auto-compaction threshold as percent of context limit (default 70)")
	fs.Float64Var(&opts.overrides.CostBudget, "cost-budget", 0, "maximum estimated cost (USD) for this run")
	fs.StringVar(&opts.syncSource, "source", "", "catalog URL or local file for sync")
	fs.StringVar(&opts.syncSource, "catalog", "", "catalog URL or local file for sync")
	fs.StringVar(&opts.syncSource, "url", "", "catalog URL for sync")
	if err := fs.Parse(rest); err != nil {
		return opts, err
	}
	if helpFlag || task == "help" {
		opts.command = cmdHelp
		return opts, nil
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
	if len(allowFlags) > 0 || len(denyFlags) > 0 {
		opts.permissions = make(map[string]string, len(allowFlags)+len(denyFlags))
		for _, raw := range allowFlags {
			key, err := permissions.ParseRuleFlag(raw)
			if err != nil {
				return opts, err
			}
			if prev, ok := opts.permissions[key]; ok && prev != "allow" {
				return opts, fmt.Errorf("conflicting permission for %s", key)
			}
			opts.permissions[key] = "allow"
		}
		for _, raw := range denyFlags {
			key, err := permissions.ParseRuleFlag(raw)
			if err != nil {
				return opts, err
			}
			if prev, ok := opts.permissions[key]; ok && prev != "deny" {
				return opts, fmt.Errorf("conflicting permission for %s", key)
			}
			opts.permissions[key] = "deny"
		}
	}
	argsLeft := fs.Args()
	if task == "permissions" {
		opts.command = cmdPermissions
		opts.permissionAct = "list"
		switch len(argsLeft) {
		case 0:
		case 1:
			if strings.ToLower(argsLeft[0]) != "list" {
				return opts, fmt.Errorf("usage: jokod permissions [list | allow|deny|ask <tool[:target]>]")
			}
		case 2:
			action := strings.ToLower(argsLeft[0])
			if action != "allow" && action != "deny" && action != "ask" {
				return opts, fmt.Errorf("unknown permission action: %s", argsLeft[0])
			}
			key, err := permissions.ParseRuleFlag(argsLeft[1])
			if err != nil {
				return opts, err
			}
			opts.permissionAct = action
			opts.permissionRule = key
		default:
			return opts, fmt.Errorf("usage: jokod permissions [list | allow|deny|ask <tool[:target]>]")
		}
		argsLeft = nil
	}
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
	case "permissions":
		// parsed above
	case "undo":
		opts.command = cmdUndo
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
	case "help":
		opts.command = cmdHelp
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
	opts.runMode = strings.ToLower(strings.TrimSpace(opts.runMode))
	if opts.runMode != "" && opts.runMode != "plan" && opts.runMode != "build" {
		return opts, fmt.Errorf("mode must be plan or build")
	}
	if opts.maxTurns < 0 {
		return opts, fmt.Errorf("max-turns must be positive")
	}
	if opts.timeout < 0 {
		return opts, fmt.Errorf("timeout must be positive")
	}
	if opts.overrides.ContextLimit < 0 {
		return opts, fmt.Errorf("context-limit must be positive")
	}
	if opts.overrides.OutputLimit < 0 {
		return opts, fmt.Errorf("output-limit must be positive")
	}
	if opts.overrides.TokenBudget < 0 {
		return opts, fmt.Errorf("token-budget must be positive")
	}
	if opts.overrides.CostBudget < 0 {
		return opts, fmt.Errorf("cost-budget must be positive")
	}
	if opts.overrides.BashTimeout < 0 {
		return opts, fmt.Errorf("bash-timeout must be positive")
	}
	if opts.overrides.CompactionThreshold < 0 || opts.overrides.CompactionThreshold > 100 {
		return opts, fmt.Errorf("compact-threshold must be between 1 and 100")
	}
	if opts.promptFile != "" && opts.stdinPrompt {
		return opts, fmt.Errorf("prompt-file and stdin cannot be combined")
	}
	if strings.TrimSpace(opts.runMessage) != "" && (opts.promptFile != "" || opts.stdinPrompt) {
		return opts, fmt.Errorf("message provided more than once")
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
	case cmdInit, cmdSessions, cmdModels, cmdSync, cmdPermissions, cmdUndo:
		if opts.sessionID != "" || opts.continueLast || runFlagSet {
			return opts, fmt.Errorf("command cannot be combined with resume, continue or run")
		}
		if opts.command == cmdModels && opts.modelsProvider == "" {
			opts.modelsProvider = opts.overrides.Provider
		}
	case cmdRun:
		if strings.TrimSpace(opts.runMessage) == "" && opts.promptFile == "" && !opts.stdinPrompt {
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

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "jokod %s\n\n", version)
	fmt.Fprintln(w, "Usage: jokod [command] [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	commands := []struct{ name, desc string }{
		{"init", "Create config and database, seed providers"},
		{"sessions", "List saved sessions (use -n/--limit)"},
		{"resume <id>", "Resume a saved session in the TUI"},
		{"continue", "Continue the most recent session"},
		{"models [provider]", "List available provider/model pairs"},
		{"run [flags] <message>", "Run headlessly; asks for tool permissions unless --auto"},
		{"sync [source]", "Sync catalog.json from a URL or local path into SQLite"},
		{"permissions [list]", "List saved permission rules"},
		{"permissions allow|deny|ask <tool[:target]>", "Save a permission rule"},
		{"undo", "Restore the most recent workspace checkpoint"},
		{"help", "Show this help"},
	}
	for _, c := range commands {
		fmt.Fprintf(tw, "  %s\t%s\n", c.name, c.desc)
	}
	tw.Flush()
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Flags:")
	flags := []struct{ name, desc string }{
		{"-h, --help", "Show this help"},
		{"--init", "Initialize config and database"},
		{"--sessions, --list-sessions", "List saved sessions"},
		{"--models", "List available models"},
		{"--resume, --session, -s <id>", "Resume a session by ID"},
		{"--continue, -c", "Continue the last session"},
		{"--run, -p, --prompt <message>", "Run headlessly with a message"},
		{"--auto", "Auto-approve tool calls during headless run"},
		{"--json", "Write NDJSON events during headless run"},
		{"--mode plan|build", "Headless run mode (default build)"},
		{"--max-turns <n>", "Maximum model turns per run (default 25)"},
		{"--timeout <duration>", "Overall timeout for headless run (e.g. 30s, 5m)"},
		{"--bash-timeout <duration>", "Timeout for bash commands (default 2m)"},
		{"--prompt-file, -f <path>", "Read headless run prompt from a file"},
		{"--stdin", "Read headless run prompt from stdin"},
		{"--debug, --verbose", "Write structured, redacted debug logs"},
		{"--log-file <dest>", "Debug log destination: stderr, off, or a file path"},
		{"--allow <tool[:target]>", "Allow a tool for this run (repeatable)"},
		{"--deny <tool[:target]>", "Deny a tool for this run (repeatable)"},
		{"--provider <name>", "Provider override for this run"},
		{"--model <name>", "Model override for this run"},
		{"--variant <name>", "Reasoning variant override for this run"},
		{"--base-url <url>", "Base URL override for this run"},
		{"--context-limit <n>", "Context window override for this run (alias --context)"},
		{"--output-limit <n>", "Output token limit override for this run"},
		{"--token-budget <n>", "Stop the run/session after this many tokens"},
		{"--compact-threshold <percent>", "Auto-compaction threshold as percent of context limit (default 70)"},
		{"--cost-budget <usd>", "Stop the run/session after this estimated cost (USD)"},
		{"--sync [--source|--catalog|--url <source>]", "Sync the model catalog"},
		{"-n, --limit <count>", "Maximum sessions to list"},
	}
	for _, f := range flags {
		fmt.Fprintf(tw, "  %s\t%s\n", f.name, f.desc)
	}
	tw.Flush()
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

func promptHeadlessApproval(msg *approvalMsg, reader *bufio.Reader, stderr io.Writer, store *SessionStore) bool {
	if msg.tool != "" {
		fmt.Fprintf(stderr, "\nPermission required: %s\n", msg.tool)
	} else {
		fmt.Fprintln(stderr)
	}
	fmt.Fprintln(stderr, msg.prompt)
	for i, choice := range approvalChoices {
		fmt.Fprintf(stderr, "  %d) %s\n", i+1, choice)
	}
	for {
		fmt.Fprint(stderr, "Select [1-3]: ")
		line, err := reader.ReadString('\n')
		if err != nil && strings.TrimSpace(line) == "" {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "1", "y", "yes", "allow", "once":
			return true
		case "2", "a", "always", "always allow":
			if store != nil && msg.tool != "" {
				if saveErr := store.SetPermissionRule(msg.tool, msg.target, "allow"); saveErr != nil {
					fmt.Fprintf(stderr, "Failed to save permission: %v\n", saveErr)
				}
			}
			return true
		case "3", "n", "no", "deny", "d", "":
			return false
		default:
			fmt.Fprintln(stderr, "Enter 1, 2, or 3")
		}
	}
}

func writePermissions(w io.Writer, store *SessionStore) error {
	rules := store.PermissionRules()
	keys := make([]string, 0, len(rules))
	for key := range rules {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		fmt.Fprintln(w, "No custom permission rules (explicit rules override mode defaults)")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "RULE\tACTION")
	for _, key := range keys {
		fmt.Fprintf(tw, "%s\t%s\n", key, rules[key])
	}
	return tw.Flush()
}

func runPermissions(opts cliOptions) error {
	store, err := NewSessionStore()
	if err != nil {
		return fmt.Errorf("session store: %w", err)
	}
	defer store.Close()
	if opts.permissionAct == "" || opts.permissionAct == "list" {
		return writePermissions(os.Stdout, store)
	}
	tool, target := permissions.SplitKey(opts.permissionRule)
	if err := store.SetPermissionRule(tool, target, opts.permissionAct); err != nil {
		return err
	}
	fmt.Printf("Permission %s: %s\n", opts.permissionRule, opts.permissionAct)
	return nil
}
