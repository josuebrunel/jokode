package main

import (
	"fmt"
	"os"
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
	case cmdHelp:
		printUsage(os.Stdout)
	case cmdRun:
		runErr = runHeadless(opts, os.Stdout, os.Stderr, os.Stdin)
	default:
		runErr = runTUI(opts)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "jokod:", runErr)
		os.Exit(1)
	}
}
