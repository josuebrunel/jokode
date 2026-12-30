package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxFilteredOutput = 8000

var (
	ansiRegex     = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	progressRegex = regexp.MustCompile(`\r.*`)
)

func filterOutput(cmd, output string, exitCode int) (string, string) {
	raw := output

	// Strip ANSI codes
	output = ansiRegex.ReplaceAllString(output, "")

	// Collapse repeated lines (keep max 3 consecutive identical lines)
	lines := strings.Split(output, "\n")
	var filtered []string
	var prev string
	count := 0
	for _, line := range lines {
		if line == prev {
			count++
			if count <= 3 {
				filtered = append(filtered, line)
			}
		} else {
			filtered = append(filtered, line)
			prev = line
			count = 1
		}
	}
	output = strings.Join(filtered, "\n")

	// For go test, keep failures and package summary
	if strings.HasPrefix(strings.TrimSpace(cmd), "go test") {
		output = filterGoTest(output)
	}

	// Keep exit status and error lines
	if exitCode != 0 {
		output = ensureExitStatus(output, exitCode)
	}
	output = keepErrorLines(output)

	// Cap at 8000 chars, keeping head and tail
	if len(output) > maxFilteredOutput {
		savedPath := saveRawOutput(cmd, raw)
		half := maxFilteredOutput / 2
		head := output[:half]
		tail := output[len(output)-half:]
		output = head + "\n\n[... output truncated, full output saved to " + savedPath + " ...]\n\n" + tail
	}

	return output, ""
}

func filterGoTest(output string) string {
	lines := strings.Split(output, "\n")
	var kept []string
	inFailure := false
	for _, line := range lines {
		if strings.Contains(line, "FAIL") || strings.Contains(line, "--- FAIL") ||
			strings.Contains(line, "panic:") || strings.Contains(line, "Error:") ||
			strings.Contains(line, "error:") || strings.HasPrefix(line, "ok ") ||
			strings.HasPrefix(line, "FAIL\t") {
			kept = append(kept, line)
			inFailure = strings.Contains(line, "FAIL") || strings.Contains(line, "panic:")
		} else if inFailure {
			kept = append(kept, line)
			if strings.TrimSpace(line) == "" {
				inFailure = false
			}
		}
	}
	if len(kept) == 0 {
		return output
	}
	return strings.Join(kept, "\n")
}

func ensureExitStatus(output string, exitCode int) string {
	if !strings.Contains(output, fmt.Sprintf("exit status %d", exitCode)) &&
		!strings.Contains(output, fmt.Sprintf("exited with code %d", exitCode)) {
		return output + fmt.Sprintf("\n[exit status: %d]", exitCode)
	}
	return output
}

func keepErrorLines(output string) string {
	lines := strings.Split(output, "\n")
	var kept []string
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "error") || strings.Contains(lower, "fail") ||
			strings.Contains(lower, "panic") || strings.Contains(lower, "fatal") {
			kept = append(kept, line)
		}
	}
	if len(kept) > 0 && len(kept) < len(lines) {
		// Append error summary if we filtered
		return output + "\n\n[errors detected: " + strings.Join(kept[:Min(len(kept), 5)], "; ") + "]"
	}
	return output
}

func Min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func saveRawOutput(cmd, output string) string {
	dir := ".jokod/out"
	os.MkdirAll(dir, 0o755)
	hash := sha256.Sum256([]byte(cmd + output))
	name := fmt.Sprintf("%x.txt", hash[:8])
	path := filepath.Join(dir, name)
	os.WriteFile(path, []byte(output), 0o644)
	return path
}

func ensureGitignore() {
	gitignore := ".gitignore"
	entry := ".jokod/\n"
	content, _ := os.ReadFile(gitignore)
	if !strings.Contains(string(content), ".jokod/") {
		f, _ := os.OpenFile(gitignore, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		defer f.Close()
		if len(content) > 0 && !strings.HasSuffix(string(content), "\n") {
			f.WriteString("\n")
		}
		f.WriteString(entry)
	}
}