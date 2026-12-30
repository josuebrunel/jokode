package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/aymanbagabas/go-udiff"
	"charm.land/lipgloss/v2"
)

// DiffLine represents a single line in a diff
type DiffLine struct {
	Type    string // "add", "del", "ctx"
	Number  int    // Line number (for context lines, this is the new file line number)
	OldNum  int    // Line number in old file (for context lines)
	Content string
}

// DiffHunk represents a hunk in a diff
type DiffHunk struct {
	OldStart int
	OldLines int
	NewStart int
	NewLines int
	Lines    []DiffLine
}

// DiffResult represents a complete diff between two files
type DiffResult struct {
	OldFile string
	NewFile string
	Hunks   []DiffHunk
}

// GenerateDiff creates a diff between old and new content using go-udiff
func GenerateDiff(oldContent, newContent, filename string) DiffResult {
	// Use go-udiff to compute unified diff
	unifiedDiff := udiff.Unified(filename, filename, oldContent, newContent)
	if unifiedDiff == "" {
		return DiffResult{OldFile: filename, NewFile: filename, Hunks: []DiffHunk{}}
	}

	// Parse the unified diff output
	return parseUnifiedDiff(unifiedDiff, filename)
}

func parseUnifiedDiff(diffStr, filename string) DiffResult {
	result := DiffResult{
		OldFile: filename,
		NewFile: filename,
		Hunks:   []DiffHunk{},
	}

	lines := strings.Split(diffStr, "\n")
	var currentHunk *DiffHunk
	oldLineNum := 0
	newLineNum := 0

	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			// Parse hunk header: @@ -oldStart,oldLines +newStart,newLines @@
			if currentHunk != nil {
				result.Hunks = append(result.Hunks, *currentHunk)
			}
			currentHunk = &DiffHunk{Lines: []DiffLine{}}

			// Parse hunk header
			// Format: @@ -start,count +start,count @@
			header := strings.TrimPrefix(line, "@@ ")
			header = strings.TrimSuffix(header, " @@")
			parts := strings.Split(header, " ")
			if len(parts) == 2 {
				oldPart := strings.TrimPrefix(parts[0], "-")
				newPart := strings.TrimPrefix(parts[1], "+")
				oldStart, oldLines := parseLineRange(oldPart)
				newStart, newLines := parseLineRange(newPart)
				currentHunk.OldStart = oldStart
				currentHunk.OldLines = oldLines
				currentHunk.NewStart = newStart
				currentHunk.NewLines = newLines
				oldLineNum = oldStart
				newLineNum = newStart
			}
		} else if currentHunk != nil && len(line) > 0 {
			dl := DiffLine{Content: line[1:]}
			prefix := line[0]
			switch prefix {
			case '-':
				dl.Type = "del"
				dl.Number = oldLineNum
				dl.OldNum = oldLineNum
				oldLineNum++
			case '+':
				dl.Type = "add"
				dl.Number = newLineNum
				dl.OldNum = oldLineNum - 1
				newLineNum++
			case ' ':
				dl.Type = "ctx"
				dl.Number = newLineNum
				dl.OldNum = oldLineNum
				oldLineNum++
				newLineNum++
			}
			currentHunk.Lines = append(currentHunk.Lines, dl)
		}
	}

	if currentHunk != nil {
		result.Hunks = append(result.Hunks, *currentHunk)
	}

	return result
}

func parseLineRange(s string) (start, count int) {
	parts := strings.Split(s, ",")
	fmt.Sscanf(parts[0], "%d", &start)
	if len(parts) > 1 {
		fmt.Sscanf(parts[1], "%d", &count)
	} else {
		count = 1
	}
	return start, count
}

// RenderDiffUnified renders a diff in unified format with colors
func RenderDiffUnified(diff DiffResult, width int) string {
	var b strings.Builder

	delStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff6b6b")).Background(lipgloss.Color("#3d1a1a"))
	addStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#98fb98")).Background(lipgloss.Color("#1a3d1a"))
	ctxStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888"))
	numStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#666666"))
	hunkStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#ffaa44")).Bold(true)

	// File header
	b.WriteString(fmt.Sprintf("--- %s\n", diff.OldFile))
	b.WriteString(fmt.Sprintf("+++ %s\n", diff.NewFile))

	for _, hunk := range diff.Hunks {
		// Hunk header
		b.WriteString(hunkStyle.Render(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)))

		for _, line := range hunk.Lines {
			numStr := fmt.Sprintf("%6d", line.Number)
			if line.Type == "del" {
				numStr = fmt.Sprintf("%6d", line.OldNum)
			}

			content := line.Content
			if len(content) > width-10 {
				content = content[:width-13] + "..."
			}

			switch line.Type {
			case "del":
				b.WriteString(numStyle.Render(numStr) + " " + delStyle.Render("-"+content) + "\n")
			case "add":
				b.WriteString(numStyle.Render(numStr) + " " + addStyle.Render("+"+content) + "\n")
			case "ctx":
				b.WriteString(numStyle.Render(numStr) + " " + ctxStyle.Render(" "+content) + "\n")
			}
		}
	}

	return b.String()
}

// RenderDiffSideBySide renders a diff in side-by-side format
func RenderDiffSideBySide(diff DiffResult, width int) string {
	var b strings.Builder

	colWidth := (width - 6) / 2
	if colWidth < 40 {
		colWidth = 40
	}

	delStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff6b6b")).Background(lipgloss.Color("#3d1a1a"))
	addStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#98fb98")).Background(lipgloss.Color("#1a3d1a"))
	ctxStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888"))
	numStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#666666"))
	hunkStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#ffaa44")).Bold(true)
	sepStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#444444"))

	for _, hunk := range diff.Hunks {
		header := fmt.Sprintf("@@ -%d,%d +%d,%d @@ ", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		b.WriteString(hunkStyle.Render(header) + "\n")

		oldLineNum := hunk.OldStart
		newLineNum := hunk.NewStart

		for _, line := range hunk.Lines {
			var leftNum, rightNum string
			var leftContent, rightContent string
			var leftStyle, rightStyle lipgloss.Style

			switch line.Type {
			case "del":
				leftNum = fmt.Sprintf("%6d", oldLineNum)
				leftContent = "-" + truncateForWidth(line.Content, colWidth-1)
				leftStyle = delStyle
				rightNum = "      "
				rightContent = ""
				rightStyle = ctxStyle
				oldLineNum++
			case "add":
				leftNum = "      "
				leftContent = ""
				leftStyle = ctxStyle
				rightNum = fmt.Sprintf("%6d", newLineNum)
				rightContent = "+" + truncateForWidth(line.Content, colWidth-1)
				rightStyle = addStyle
				newLineNum++
			case "ctx":
				leftNum = fmt.Sprintf("%6d", oldLineNum)
				leftContent = " " + truncateForWidth(line.Content, colWidth-1)
				leftStyle = ctxStyle
				rightNum = fmt.Sprintf("%6d", newLineNum)
				rightContent = " " + truncateForWidth(line.Content, colWidth-1)
				rightStyle = ctxStyle
				oldLineNum++
				newLineNum++
			}

			b.WriteString(numStyle.Render(leftNum) + " ")
			b.WriteString(leftStyle.Render(padRight(leftContent, colWidth)))
			b.WriteString(" " + sepStyle.Render("│") + " ")
			b.WriteString(numStyle.Render(rightNum) + " ")
			b.WriteString(rightStyle.Render(padRight(rightContent, colWidth)))
			b.WriteString("\n")
		}
	}

	return b.String()
}

func truncateForWidth(s string, width int) string {
	if width <= 3 {
		return ""
	}
	if len(s) <= width {
		return s
	}
	return s[:width-3] + "..."
}

func padRight(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}

// RenderDiffAuto automatically chooses unified or side-by-side based on width
func RenderDiffAuto(diff DiffResult, width int) string {
	if width >= 120 {
		return RenderDiffSideBySide(diff, width)
	}
	return RenderDiffUnified(diff, width)
}

// HighlightCode applies syntax highlighting to code using chroma
func HighlightCode(code, filename string) string {
	lexer := lexers.Match(filename)
	if lexer == nil {
		lexer = lexers.Fallback
	}
	lexer = chroma.Coalesce(lexer)

	iterator, err := lexer.Tokenise(nil, code)
	if err != nil {
		return code
	}

	style := styles.Get("monokai")
	if style == nil {
		style = styles.Fallback
	}

	formatter := formatters.Get("terminal256")
	if formatter == nil {
		formatter = formatters.Fallback
	}

	var buf strings.Builder
	err = formatter.Format(&buf, style, iterator)
	if err != nil {
		return code
	}

	return buf.String()
}

// DiffInfo holds the diff and metadata for display
type DiffInfo struct {
	Diff       DiffResult
	ToolName   string
	Path       string
	StartTime  time.Time
	IsNewFile  bool // For write operations
}

// FormatDiffForApproval formats a diff for the approval prompt
func FormatDiffForApproval(info DiffInfo, width int) string {
	var b strings.Builder

	elapsed := time.Since(info.StartTime).Round(time.Millisecond)
	b.WriteString(fmt.Sprintf("Tool: %s %s\n", info.ToolName, info.Path))
	b.WriteString(fmt.Sprintf("Duration: %s\n\n", elapsed))

	if info.IsNewFile {
		b.WriteString(fmt.Sprintf("New file: %s\n\n", info.Path))
		// Show new file content with syntax highlighting
		if len(info.Diff.Hunks) > 0 && len(info.Diff.Hunks[0].Lines) > 0 {
			code := ""
			for _, line := range info.Diff.Hunks[0].Lines {
				code += line.Content + "\n"
			}
			b.WriteString(HighlightCode(code, info.Path))
		}
	} else {
		b.WriteString(RenderDiffAuto(info.Diff, width))
	}

	// Count changes
	addCount, delCount := countChanges(info.Diff)
	b.WriteString(fmt.Sprintf("\nChanges: %d additions, %d deletions\n", addCount, delCount))

	return b.String()
}

func countChanges(diff DiffResult) (add, del int) {
	for _, hunk := range diff.Hunks {
		for _, line := range hunk.Lines {
			if line.Type == "add" {
				add++
			} else if line.Type == "del" {
				del++
			}
		}
	}
	return
}

// FormatReasoning formats reasoning content for display
func FormatReasoning(reasoning string, startTime time.Time) string {
	if reasoning == "" {
		return ""
	}
	elapsed := time.Since(startTime).Round(time.Millisecond)
	firstLine := reasoning
	if idx := strings.Index(reasoning, "\n"); idx != -1 {
		firstLine = reasoning[:idx]
	}
	return fmt.Sprintf("Thought: %s — %s", elapsed, firstLine)
}