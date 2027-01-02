//go:build !windows

package cli

import (
	"os"
	"syscall"
)

func headlessSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}
