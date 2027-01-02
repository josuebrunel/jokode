package clipboard

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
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

var imageMimeTypes = []struct {
	mime string
	ext  string
}{
	{"image/png", "png"},
	{"image/jpeg", "jpg"},
	{"image/webp", "webp"},
	{"image/gif", "gif"},
	{"image/bmp", "bmp"},
	{"image/tiff", "tiff"},
}

func parseClipboardTypes(raw string) []string {
	var types []string
	for _, line := range strings.Split(raw, "\n") {
		for _, field := range strings.Fields(line) {
			if field != "" {
				types = append(types, field)
			}
		}
	}
	return types
}

// pickImageMime chooses the most compatible image type from a clipboard type
// list and returns its MIME type and file extension.
func pickImageMime(types []string) (mime, ext string, ok bool) {
	seen := make(map[string]bool, len(types))
	for _, item := range types {
		key := strings.ToLower(strings.TrimSpace(strings.Split(item, ";")[0]))
		if key != "" {
			seen[key] = true
		}
	}
	for _, candidate := range imageMimeTypes {
		if seen[candidate.mime] {
			return candidate.mime, candidate.ext, true
		}
	}
	for key := range seen {
		if !strings.HasPrefix(key, "image/") {
			continue
		}
		sub := strings.TrimPrefix(key, "image/")
		switch sub {
		case "x-icon", "vnd.microsoft.icon":
			sub = "ico"
		case "pjpeg", "jpeg":
			sub = "jpg"
		}
		sub = strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return -1
		}, sub)
		if sub == "" {
			sub = "png"
		}
		return key, sub, true
	}
	return "", "", false
}

func runClipboardCommand(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s timed out", name)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return nil, err
	}
	return out, nil
}

// ReadSystemClipboardImage reads an image from the system clipboard when one
// is available, returning the raw bytes and file extension (for example png).
func ReadSystemClipboardImage() ([]byte, string, error) {
	switch runtime.GOOS {
	case "darwin":
		return readMacClipboardImage()
	case "windows":
		return readWindowsClipboardImage()
	}
	var attempts []string
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		data, ext, err := readWaylandClipboardImage()
		if err == nil {
			return data, ext, nil
		}
		attempts = append(attempts, err.Error())
	}
	if os.Getenv("DISPLAY") != "" {
		data, ext, err := readXclipImage()
		if err == nil {
			return data, ext, nil
		}
		attempts = append(attempts, err.Error())
	}
	if len(attempts) == 0 {
		return nil, "", errors.New("no clipboard display available")
	}
	return nil, "", errors.New(strings.Join(attempts, "; "))
}

func readWaylandClipboardImage() ([]byte, string, error) {
	wlPaste, err := exec.LookPath("wl-paste")
	if err != nil {
		return nil, "", err
	}
	typesOut, err := runClipboardCommand(2*time.Second, wlPaste, "--list-types")
	if err != nil {
		return nil, "", err
	}
	mime, ext, ok := pickImageMime(parseClipboardTypes(string(typesOut)))
	if !ok {
		return nil, "", errors.New("no image in clipboard")
	}
	data, err := runClipboardCommand(3*time.Second, wlPaste, "--no-newline", "--type", mime)
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("image clipboard is empty")
	}
	return data, ext, nil
}

func readXclipImage() ([]byte, string, error) {
	xclip, err := exec.LookPath("xclip")
	if err != nil {
		return nil, "", err
	}
	targetsOut, err := runClipboardCommand(2*time.Second, xclip, "-selection", "clipboard", "-target", "TARGETS", "-out")
	if err != nil {
		return nil, "", err
	}
	mime, ext, ok := pickImageMime(parseClipboardTypes(string(targetsOut)))
	if !ok {
		return nil, "", errors.New("no image in clipboard")
	}
	data, err := runClipboardCommand(3*time.Second, xclip, "-selection", "clipboard", "-target", mime, "-out")
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("image clipboard is empty")
	}
	return data, ext, nil
}

func readMacClipboardImage() ([]byte, string, error) {
	if pngpaste, err := exec.LookPath("pngpaste"); err == nil {
		if data, err := runClipboardCommand(3*time.Second, pngpaste, "-"); err == nil && len(data) > 0 {
			return data, "png", nil
		}
	}
	osascript, err := exec.LookPath("osascript")
	if err != nil {
		return nil, "", errors.New("image paste requires pngpaste or osascript on macOS")
	}
	tmp, err := os.CreateTemp("", "jokod-clipboard-*.png")
	if err != nil {
		return nil, "", err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	escaped := strings.ReplaceAll(tmpPath, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	script := fmt.Sprintf("set f to (open for access POSIX file \"%s\" with write permission)\ntry\n  write (the clipboard as «class PNGf») to f\non error errMsg\n  close access f\n  error errMsg\nend try\nclose access f", escaped)
	if _, err := runClipboardCommand(3*time.Second, osascript, "-e", script); err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("no image in clipboard")
	}
	return data, "png", nil
}

func readWindowsClipboardImage() ([]byte, string, error) {
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		return nil, "", err
	}
	script := `Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; $img = [System.Windows.Forms.Clipboard]::GetImage(); if ($null -eq $img) { exit 1 }; $ms = New-Object System.IO.MemoryStream; $img.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png); [Console]::Out.Write([Convert]::ToBase64String($ms.ToArray()))`
	out, err := runClipboardCommand(5*time.Second, ps, "-NoProfile", "-STA", "-Command", script)
	if err != nil {
		return nil, "", err
	}
	encoded := strings.TrimSpace(string(out))
	if encoded == "" {
		return nil, "", errors.New("no image in clipboard")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", errors.New("image clipboard is empty")
	}
	return data, "png", nil
}
