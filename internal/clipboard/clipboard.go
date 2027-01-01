package clipboard

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func WriteSystemClipboard(text string) error {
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

func ReadSystemClipboard() (string, error) {
	cmds := clipboardReadCommands()
	if len(cmds) == 0 {
		return "", errors.New("no clipboard utility found")
	}
	var lastErr error
	for _, args := range cmds {
		out, err := exec.Command(args[0], args[1:]...).Output()
		if err != nil {
			lastErr = err
			continue
		}
		return string(out), nil
	}
	return "", lastErr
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

func clipboardReadCommands() [][]string {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates, []string{"pbpaste"})
	case "windows":
		candidates = append(candidates, []string{"powershell.exe", "-NoProfile", "-Command", "Get-Clipboard"})
	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			candidates = append(candidates, []string{"wl-paste", "--no-newline"})
		}
		candidates = append(candidates,
			[]string{"xclip", "-out", "-selection", "clipboard"},
			[]string{"xsel", "--output", "--clipboard"},
			[]string{"wl-paste", "--no-newline"},
			[]string{"termux-clipboard-get"},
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
