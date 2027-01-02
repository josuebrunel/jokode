//go:build !windows

package main

import (
	"os"
	"syscall"
)

func headlessSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}
