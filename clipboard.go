package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// clipboardWrite writes text to the system clipboard. Tests replace it.
var clipboardWrite = writeSystemClipboard

func copyToClipboard(text string) tea.Cmd {
	return func() tea.Msg {
		if err := clipboardWrite(text); err != nil {
			// Fall back to OSC 52 through the TUI renderer.
			return tea.SetClipboard(text)()
		}
		return nil
	}
}

func writeSystemClipboard(text string) error {
	cmds := clipboardCommands()
	if len(cmds) == 0 {
		return errors.New("no clipboard utility found")
	}
	var lastErr error
	for _, args := range cmds {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	return lastErr
}

func clipboardCommands() [][]string {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates, []string{"pbcopy"})
	case "windows":
		candidates = append(candidates, []string{"clip"})
	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			candidates = append(candidates, []string{"wl-copy"})
		}
		candidates = append(candidates,
			[]string{"xclip", "-in", "-selection", "clipboard"},
			[]string{"xsel", "--input", "--clipboard"},
			[]string{"wl-copy"},
			[]string{"termux-clipboard-set"},
		)
	}
	var cmds [][]string
	for _, args := range candidates {
		if _, err := exec.LookPath(args[0]); err == nil {
			cmds = append(cmds, args)
		}
	}
	return cmds
}
