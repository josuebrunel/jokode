package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
)

var version = "dev"

func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "jokod:", err)
		os.Exit(2)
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
	case cmdUndo:
		runErr = runUndo()
	case cmdHelp:
		printUsage(os.Stdout)
	case cmdRun:
		ctx, stop := signal.NotifyContext(context.Background(), headlessSignals()...)
		runErr = runHeadlessWithContext(ctx, opts, os.Stdout, os.Stderr, os.Stdin)
		stop()
	default:
		runErr = runTUI(opts)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "jokod:", runErr)
		os.Exit(exitCodeForError(runErr))
	}
}
