//go:build windows

package main

import "os/exec"

func configureProcessGroup(cmd *exec.Cmd) {
	// Windows uses the default CommandContext termination behaviour.
}
