package main

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestPromptCtrlVPastesImageAsPath(t *testing.T) {
	t.Chdir(t.TempDir())
	imageBytes := []byte("\x89PNG\r\n\x1a\nfake-image")
	oldImage, oldRead := clipboardReadImage, clipboardRead
	clipboardReadImage = func() ([]byte, string, error) { return imageBytes, "png", nil }
	clipboardRead = func() (string, error) { return "should-not-paste-text", nil }
	t.Cleanup(func() {
		clipboardReadImage, clipboardRead = oldImage, oldRead
	})

	m := newUITestModel(120, 35)
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("ctrl+v should schedule clipboard read")
	}
	msg := cmd()
	imageMsg, ok := msg.(imagePasteMsg)
	if !ok {
		t.Fatalf("ctrl+v returned %T, want imagePasteMsg", msg)
	}
	if imageMsg.err != nil {
		t.Fatalf("image paste error: %v", imageMsg.err)
	}
	if !strings.HasPrefix(imageMsg.path, ".jokod/images/pasted-") || !strings.HasSuffix(imageMsg.path, ".png") {
		t.Fatalf("image path = %q", imageMsg.path)
	}
	data, err := os.ReadFile(imageMsg.path)
	if err != nil {
		t.Fatalf("read pasted image: %v", err)
	}
	if string(data) != string(imageBytes) {
		t.Errorf("pasted image bytes = %q, want %q", data, imageBytes)
	}
	if data, err := os.ReadFile(".gitignore"); err != nil || !strings.Contains(string(data), ".jokod/") {
		t.Errorf(".gitignore = %q, err=%v", data, err)
	}

	m.Update(msg)
	value := m.input.Value()
	if !strings.Contains(value, imageMsg.path) || strings.Contains(value, "should-not-paste-text") {
		t.Errorf("prompt value = %q, want image path", value)
	}
	if !strings.Contains(m.notice, "Pasted image") {
		t.Errorf("notice = %q, want Pasted image", m.notice)
	}
}

func TestPromptCtrlVFallsBackToText(t *testing.T) {
	oldImage, oldRead := clipboardReadImage, clipboardRead
	clipboardReadImage = func() ([]byte, string, error) { return nil, "", errors.New("no image") }
	clipboardRead = func() (string, error) { return "pasted text", nil }
	t.Cleanup(func() {
		clipboardReadImage, clipboardRead = oldImage, oldRead
	})

	m := newUITestModel(120, 35)
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("ctrl+v should schedule clipboard read")
	}
	msg := cmd()
	if _, ok := msg.(tea.PasteMsg); !ok {
		t.Fatalf("fallback msg = %T, want tea.PasteMsg", msg)
	}
	m.Update(msg)
	if got := m.input.Value(); got != "pasted text" {
		t.Errorf("prompt value = %q, want pasted text", got)
	}
}

func TestImagePasteFailureNotice(t *testing.T) {
	m := newUITestModel(120, 35)
	m.Update(imagePasteMsg{err: errors.New("clipboard unavailable")})
	if !strings.Contains(m.notice, "Image paste failed") || !strings.Contains(m.notice, "clipboard unavailable") {
		t.Errorf("notice = %q", m.notice)
	}
}
