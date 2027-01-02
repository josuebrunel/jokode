package main

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

var (
	mdBase      = lipgloss.NewStyle().Foreground(fg)
	mdBold      = lipgloss.NewStyle().Foreground(fg).Bold(true)
	mdItalic    = lipgloss.NewStyle().Foreground(fg).Italic(true)
	mdCode      = lipgloss.NewStyle().Foreground(orange)
	mdLink      = lipgloss.NewStyle().Foreground(blue).Underline(true)
	mdStrike    = lipgloss.NewStyle().Foreground(dim).Strikethrough(true)
	mdH1        = lipgloss.NewStyle().Foreground(blue).Bold(true)
	mdH2        = lipgloss.NewStyle().Foreground(orange).Bold(true)
	mdH3        = lipgloss.NewStyle().Foreground(fg).Bold(true)
	mdTableHead = lipgloss.NewStyle().Foreground(blue).Bold(true)
	mdBullet    = lipgloss.NewStyle().Foreground(blue).Bold(true)
	mdNested    = lipgloss.NewStyle().Foreground(orange).Bold(true)
	mdOrdered   = lipgloss.NewStyle().Foreground(orange).Bold(true)
	mdCheck     = lipgloss.NewStyle().Foreground(green).Bold(true)
	mdUncheck   = lipgloss.NewStyle().Foreground(dim)
	mdQuoteBar  = lipgloss.NewStyle().Foreground(blue)
	mdQuoteText = lipgloss.NewStyle().Foreground(fg).Italic(true)
	mdRule      = lipgloss.NewStyle().Foreground(lipgloss.Color("#3a3a3a"))
)

type markdownListItem struct {
	indent  string
	marker  string
	ordered bool
	task    int // 0 none, 1 unchecked, 2 checked
	content string
}

// renderAssistantMarkdown formats model responses with structure and colors
// (headings, lists, tables, blockquotes, links, emphasis, inline and fenced
// code) while preserving the underlying text for copy and selection.
func renderAssistantMarkdown(input string, width int) string {
	if width < 20 {
		width = 20
	}
	input = strings.ReplaceAll(input, "\r\n", "\n")
	input = strings.ReplaceAll(input, "\r", "\n")
	lines := strings.Split(input, "\n")
	var blocks []string
	appendBlock := func(s string) {
		if strings.TrimSpace(ansi.Strip(s)) != "" {
			blocks = append(blocks, s)
		}
	}

	for i := 0; i < len(lines); {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			i++
			continue
		}
		if marker, lang, ok := parseFenceStart(line); ok {
			i++
			var code []string
			for i < len(lines) {
				if isFenceEnd(lines[i], marker) {
					i++
					break
				}
				code = append(code, lines[i])
				i++
			}
			appendBlock(renderMarkdownCode(strings.Join(code, "\n"), lang, width))
			continue
		}
		if i+1 < len(lines) && !startsMarkdownBlock(lines, i) {
			trimNext := strings.TrimSpace(lines[i+1])
			if len(trimNext) >= 2 && repeatedChar(trimNext, '=') {
				appendBlock(renderMarkdownHeading(1, line, width))
				i += 2
				continue
			}
			if len(trimNext) >= 2 && repeatedChar(trimNext, '-') {
				appendBlock(renderMarkdownHeading(2, line, width))
				i += 2
				continue
			}
		}
		if level, content, ok := parseATXHeading(line); ok {
			appendBlock(renderMarkdownHeading(level, content, width))
			i++
			continue
		}
		if isHorizontalRule(line) {
			appendBlock(mdRule.Render(strings.Repeat("─", width)))
			i++
			continue
		}
		if i+1 < len(lines) && strings.Contains(line, "|") && isTableSeparator(lines[i+1]) {
			j := i + 2
			for j < len(lines) && strings.TrimSpace(lines[j]) != "" && strings.Contains(lines[j], "|") {
				j++
			}
			appendBlock(renderMarkdownTable(lines[i:j], width))
			i = j
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), ">") {
			var quote []string
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if !strings.HasPrefix(t, ">") {
					break
				}
				t = strings.TrimPrefix(t, ">")
				t = strings.TrimPrefix(t, " ")
				quote = append(quote, t)
				i++
			}
			appendBlock(renderMarkdownQuote(strings.Join(quote, " "), width))
			continue
		}
		if item, ok := parseListLine(line); ok {
			appendBlock(renderMarkdownListItem(item, width))
			i++
			continue
		}
		var para []string
		for i < len(lines) {
			if strings.TrimSpace(lines[i]) == "" {
				break
			}
			if len(para) > 0 && startsMarkdownBlock(lines, i) {
				break
			}
			para = append(para, strings.TrimSpace(lines[i]))
			i++
		}
		if len(para) > 0 {
			appendBlock(ansi.Wrap(renderInline(strings.Join(para, " ")), width, ""))
		} else {
			i++
		}
	}
	return strings.Join(blocks, "\n\n")
}

func startsMarkdownBlock(lines []string, i int) bool {
	line := lines[i]
	if _, _, ok := parseFenceStart(line); ok {
		return true
	}
	if _, _, ok := parseATXHeading(line); ok {
		return true
	}
	if isHorizontalRule(line) {
		return true
	}
	trim := strings.TrimSpace(line)
	if strings.HasPrefix(trim, ">") {
		return true
	}
	if _, ok := parseListLine(line); ok {
		return true
	}
	if i+1 < len(lines) && strings.Contains(line, "|") && isTableSeparator(lines[i+1]) {
		return true
	}
	return false
}

func parseFenceStart(line string) (marker, lang string, ok bool) {
	t := strings.TrimLeft(line, " ")
	for _, ch := range []byte{'`', '~'} {
		if len(t) >= 3 && strings.HasPrefix(t, strings.Repeat(string(ch), 3)) {
			n := 0
			for n < len(t) && t[n] == ch {
				n++
			}
			return strings.Repeat(string(ch), n), strings.TrimSpace(t[n:]), true
		}
	}
	return "", "", false
}

func isFenceEnd(line, marker string) bool {
	t := strings.TrimSpace(line)
	if len(t) < len(marker) || !strings.HasPrefix(t, marker) {
		return false
	}
	return strings.TrimSpace(t[len(marker):]) == ""
}

func repeatedChar(s string, ch byte) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

func parseATXHeading(line string) (int, string, bool) {
	t := strings.TrimLeft(line, " ")
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n < 1 || n > 6 {
		return 0, "", false
	}
	if n < len(t) && t[n] != ' ' && t[n] != '\t' {
		return 0, "", false
	}
	content := strings.TrimSpace(t[n:])
	content = strings.TrimRight(content, "# ")
	return n, strings.TrimSpace(content), true
}

func isHorizontalRule(line string) bool {
	t := strings.ReplaceAll(strings.TrimSpace(line), " ", "")
	if len(t) < 3 {
		return false
	}
	for _, ch := range []byte{'-', '*', '_'} {
		if repeatedChar(t, ch) {
			return true
		}
	}
	return false
}

func parseListLine(line string) (markdownListItem, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	indent := line[:i]
	rest := line[i:]
	var marker string
	ordered := false
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && (rest[1] == ' ' || rest[1] == '\t') {
		marker = string(rest[0])
		rest = strings.TrimLeft(rest[1:], " \t")
	} else {
		j := 0
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
		}
		if j == 0 || j >= len(rest) || (rest[j] != '.' && rest[j] != ')') {
			return markdownListItem{}, false
		}
		if j+1 >= len(rest) || (rest[j+1] != ' ' && rest[j+1] != '\t') {
			return markdownListItem{}, false
		}
		marker = rest[:j+1]
		rest = strings.TrimLeft(rest[j+1:], " \t")
		ordered = true
	}
	task := 0
	lower := strings.ToLower(rest)
	if strings.HasPrefix(lower, "[ ] ") {
		task = 1
		rest = rest[4:]
	} else if strings.HasPrefix(lower, "[x] ") {
		task = 2
		rest = rest[4:]
	}
	return markdownListItem{indent: indent, marker: marker, ordered: ordered, task: task, content: rest}, true
}

func renderMarkdownHeading(level int, content string, width int) string {
	style := mdH3
	switch level {
	case 1:
		style = mdH1
	case 2:
		style = mdH2
	}
	return ansi.Wrap(renderInlineWithStyle(content, style), width, "")
}

func renderMarkdownParagraph(text string, width int) string {
	return ansi.Wrap(renderInline(text), width, "")
}

func renderMarkdownListItem(item markdownListItem, width int) string {
	indentWidth := lipgloss.Width(item.indent)
	marker := item.marker
	style := mdBullet
	switch {
	case item.task == 2:
		marker, style = "✓", mdCheck
	case item.task == 1:
		marker, style = "○", mdUncheck
	case item.ordered:
		style = mdOrdered
	default:
		depth := indentWidth / 2
		bullets := []string{"•", "◦", "▪"}
		marker = bullets[depth%len(bullets)]
		if depth%2 == 1 {
			style = mdNested
		}
	}
	markerWidth := lipgloss.Width(marker) + 1
	prefixWidth := indentWidth + markerWidth
	avail := max(width-prefixWidth, 10)
	wrapped := ansi.Wrap(renderInline(item.content), avail, "")
	parts := strings.Split(wrapped, "\n")
	if len(parts) == 0 {
		parts = []string{""}
	}
	var out []string
	for i, part := range parts {
		if i == 0 {
			out = append(out, item.indent+style.Render(marker)+" "+part)
		} else {
			out = append(out, strings.Repeat(" ", prefixWidth)+part)
		}
	}
	return strings.Join(out, "\n")
}

func renderMarkdownQuote(text string, width int) string {
	avail := max(width-2, 10)
	wrapped := ansi.Wrap(renderInlineWithStyle(text, mdQuoteText), avail, "")
	var out []string
	for _, line := range strings.Split(wrapped, "\n") {
		out = append(out, mdQuoteBar.Render("▎ ")+line)
	}
	return strings.Join(out, "\n")
}

func renderMarkdownCode(code, lang string, width int) string {
	code = strings.TrimRight(code, "\n")
	lang = strings.TrimSpace(lang)
	if fields := strings.Fields(lang); len(fields) > 0 {
		lang = fields[0]
	}
	highlighted := highlightMarkdownCode(code, lang)
	innerW := max(width-6, 10)
	body := ansi.Wrap(highlighted, innerW, "")
	if lang != "" {
		body = muted.Render(lang) + "\n" + body
	}
	box := lipgloss.NewStyle().
		Background(panel).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#3a3a3a")).
		Padding(0, 1).
		Width(max(width-2, 20))
	return box.Render(body)
}

func highlightMarkdownCode(code, lang string) string {
	if code == "" {
		return ""
	}
	var lexer chroma.Lexer
	if lang != "" {
		lexer = lexers.Get(lang)
	}
	if lexer == nil {
		lexer = lexers.Fallback
	}
	lexer = chroma.Coalesce(lexer)
	iterator, err := lexer.Tokenise(nil, code)
	if err != nil {
		return mdBase.Render(code)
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
	if err := formatter.Format(&buf, style, iterator); err != nil {
		return mdBase.Render(code)
	}
	return strings.TrimRight(buf.String(), "\n")
}

func splitTableCells(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	parts := strings.Split(t, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func isTableSeparator(line string) bool {
	if !strings.Contains(line, "-") {
		return false
	}
	cells := splitTableCells(line)
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		c := strings.TrimSpace(cell)
		if strings.HasPrefix(c, ":") {
			c = c[1:]
		}
		if strings.HasSuffix(c, ":") {
			c = c[:len(c)-1]
		}
		if len(c) < 3 || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

func renderMarkdownTable(lines []string, width int) string {
	if len(lines) < 2 {
		return ""
	}
	header := splitTableCells(lines[0])
	cols := len(header)
	if cols == 0 {
		return ""
	}
	var rows [][]string
	for _, line := range lines[2:] {
		cells := splitTableCells(line)
		for len(cells) < cols {
			cells = append(cells, "")
		}
		rows = append(rows, cells[:cols])
	}
	colWidths := make([]int, cols)
	for c := 0; c < cols; c++ {
		colWidths[c] = lipgloss.Width(renderInline(header[c]))
		for _, row := range rows {
			if w := lipgloss.Width(renderInline(row[c])); w > colWidths[c] {
				colWidths[c] = w
			}
		}
		if colWidths[c] < 3 {
			colWidths[c] = 3
		}
	}
	separatorWidth := 3 * (cols - 1)
	maxTotal := max(width, 20)
	for {
		total := separatorWidth
		for _, w := range colWidths {
			total += w
		}
		if total <= maxTotal {
			break
		}
		idx, widest := -1, 0
		for c, w := range colWidths {
			if w > 4 && w > widest {
				idx, widest = c, w
			}
		}
		if idx < 0 {
			break
		}
		colWidths[idx]--
	}
	renderRow := func(cells []string, head bool) string {
		parts := make([]string, cols)
		for c := 0; c < cols; c++ {
			var rendered string
			if head {
				rendered = renderInlineWithStyle(cells[c], mdTableHead)
			} else {
				rendered = renderInline(cells[c])
			}
			rendered = ansi.Truncate(rendered, colWidths[c], "…")
			pad := max(colWidths[c]-lipgloss.Width(rendered), 0)
			parts[c] = rendered + strings.Repeat(" ", pad)
		}
		return " " + strings.Join(parts, mdRule.Render(" │ ")) + " "
	}
	out := []string{renderRow(header, true)}
	sepParts := make([]string, cols)
	for c := range sepParts {
		sepParts[c] = mdRule.Render(strings.Repeat("─", colWidths[c]))
	}
	out = append(out, " "+strings.Join(sepParts, mdRule.Render("─┼─"))+" ")
	for _, row := range rows {
		out = append(out, renderRow(row, false))
	}
	return strings.Join(out, "\n")
}

func renderInline(s string) string {
	return renderInlineWithStyle(s, mdBase)
}

func renderInlineWithStyle(s string, base lipgloss.Style) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		ch := s[i]
		if ch == '\\' && i+1 < len(s) {
			next := s[i+1]
			if strings.ContainsRune("\\`*_{}[]()#+-.!>~|", rune(next)) {
				b.WriteString(base.Render(string(next)))
				i += 2
				continue
			}
		}
		if ch == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end > 0 {
				code := s[i+1 : i+1+end]
				b.WriteString(mdCode.Render(code))
				i += end + 2
				continue
			}
		}
		if ch == '[' {
			if closeLabel := strings.Index(s[i+1:], "]("); closeLabel >= 0 {
				labelEnd := i + 1 + closeLabel
				if urlEnd := strings.IndexByte(s[labelEnd+2:], ')'); urlEnd >= 0 {
					label := s[i+1 : labelEnd]
					url := strings.TrimSpace(s[labelEnd+2 : labelEnd+2+urlEnd])
					b.WriteString(mdLink.Render(label))
					if url != "" && url != label {
						b.WriteString(muted.Render(" (" + url + ")"))
					}
					i = labelEnd + 2 + urlEnd + 1
					continue
				}
			}
		}
		if strings.HasPrefix(s[i:], "**") || strings.HasPrefix(s[i:], "__") {
			marker := s[i : i+2]
			if marker == "__" && i > 0 && isWordByte(s[i-1]) {
				b.WriteString(base.Render("__"))
				i += 2
				continue
			}
			if end := strings.Index(s[i+2:], marker); end > 0 {
				inner := s[i+2 : i+2+end]
				if strings.TrimSpace(inner) == inner {
					b.WriteString(mdBold.Render(renderInline(inner)))
					i += 2 + end + 2
					continue
				}
			}
		}
		if strings.HasPrefix(s[i:], "~~") {
			if end := strings.Index(s[i+2:], "~~"); end > 0 {
				b.WriteString(mdStrike.Render(renderInline(s[i+2 : i+2+end])))
				i += 2 + end + 2
				continue
			}
		}
		if ch == '*' || ch == '_' {
			if ch == '_' && i > 0 && isWordByte(s[i-1]) {
				b.WriteString(base.Render("_"))
				i++
				continue
			}
			if end := strings.IndexByte(s[i+1:], ch); end > 0 {
				inner := s[i+1 : i+1+end]
				closing := i + 1 + end
				validClose := closing+1 >= len(s) || !isWordByte(s[closing+1])
				if strings.TrimSpace(inner) == inner && validClose {
					b.WriteString(mdItalic.Render(renderInline(inner)))
					i += 1 + end + 1
					continue
				}
			}
		}
		start := i
		i++
		for i < len(s) && !strings.ContainsRune("\\`[*_~", rune(s[i])) {
			i++
		}
		b.WriteString(base.Render(s[start:i]))
	}
	return b.String()
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
