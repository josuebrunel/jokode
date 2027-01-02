package cli

import (
	"context"
	"fmt"
	"io"
	"os/signal"
)

// Main runs the jokod CLI with args (without argv[0]) and returns an exit code.
func Main(args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	opts, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(stderr, "jokod:", err)
		return 2
	}
	var runErr error
	switch opts.command {
	case cmdInit:
		runErr = runInit()
	case cmdSessions:
		runErr = runSessions(opts.limit)
	case cmdModels:
		runErr = runModels(opts.modelsProvider)
	case cmdSync:
		runErr = runSyncModels(opts.syncSource)
	case cmdPermissions:
		runErr = runPermissions(opts)
	case cmdMCP:
		runErr = runMCP(opts)
	case cmdUndo:
		runErr = runUndo()
	case cmdHelp:
		printUsage(stdout)
	case cmdRun:
		ctx, stop := signal.NotifyContext(context.Background(), headlessSignals()...)
		runErr = runHeadlessWithContext(ctx, opts, stdout, stderr, stdin)
		stop()
	default:
		runErr = runTUI(opts)
	}
	if runErr != nil {
		fmt.Fprintln(stderr, "jokod:", runErr)
		return exitCodeForError(runErr)
	}
	return 0
}
