package main

import (
	tea "charm.land/bubbletea/v2"

	"github.com/josuebrunel/jokod/internal/clipboard"
)

// clipboardWrite/read access the system clipboard. Tests replace them.
var (
	clipboardWrite = clipboard.WriteSystemClipboard
	clipboardRead  = clipboard.ReadSystemClipboard
)

type clipboardReadErrMsg struct{ err error }

func pasteFromClipboard() tea.Cmd {
	return func() tea.Msg {
		text, err := clipboardRead()
		if err != nil {
			return clipboardReadErrMsg{err: err}
		}
		return tea.PasteMsg{Content: text}
	}
}

func copyToClipboard(text string) tea.Cmd {
	return func() tea.Msg {
		if err := clipboardWrite(text); err != nil {
			// Fall back to OSC 52 through the TUI renderer.
			return tea.SetClipboard(text)()
		}
		return nil
	}
}
