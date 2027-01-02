//go:build windows

package main

import "os"

func headlessSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
