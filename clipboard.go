package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/josuebrunel/jokod/internal/clipboard"
	"github.com/josuebrunel/jokod/internal/output"
)

// clipboardWrite/read access the system clipboard. Tests replace them.
var (
	clipboardWrite     = clipboard.WriteSystemClipboard
	clipboardRead      = clipboard.ReadSystemClipboard
	clipboardReadImage = clipboard.ReadSystemClipboardImage
)

type clipboardReadErrMsg struct{ err error }

type imagePasteMsg struct {
	path string
	err  error
}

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

// pastePromptFromClipboard reads an image from the clipboard first and saves
// it under .jokod/images, returning its path to insert into the prompt. If no
// image is present it falls back to pasting clipboard text.
func pastePromptFromClipboard() tea.Cmd {
	return func() tea.Msg {
		if data, ext, err := clipboardReadImage(); err == nil && len(data) > 0 {
			path, saveErr := savePastedImage(data, ext)
			if saveErr != nil {
				return imagePasteMsg{err: saveErr}
			}
			return imagePasteMsg{path: path}
		}
		text, err := clipboardRead()
		if err != nil {
			return clipboardReadErrMsg{err: err}
		}
		return tea.PasteMsg{Content: text}
	}
}

func savePastedImage(data []byte, ext string) (string, error) {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if ext == "" {
		ext = "png"
	}
	ext = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, ext)
	if ext == "" {
		ext = "png"
	}
	dir := filepath.Join(".jokod", "images")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "pasted-*."+ext)
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	output.EnsureGitignore()
	return filepath.ToSlash(name), nil
}

func imagePasteFailure(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("Image paste failed: %v", err)
}
