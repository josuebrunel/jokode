//go:build windows

package cli

import "os"

func headlessSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
