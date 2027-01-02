package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestAssistantMarkdownStructureAndStyles(t *testing.T) {
	input := `# Title One

## Section Two

**bold** and *italic* and ` + "`inline code`" + ` and [docs](https://example.com) and ~~old~~.

- first item
  - nested item
- [x] finished task
- [ ] open task
1. numbered one

> quoted line

| Name | Value |
|------|-------|
| foo  | bar   |

` + "```go\nfmt.Println(\"hi\")\n```" + `

---
`
	out := renderAssistantMarkdown(input, 80)
	plain := ansi.Strip(out)
	for _, unwanted := range []string{"# Title", "## Section", "**bold**", "`inline code`", "```", "|---"} {
		if strings.Contains(plain, unwanted) {
			t.Errorf("formatted output kept raw markdown %q:\n%s", unwanted, plain)
		}
	}
	for _, want := range []string{
		"Title One", "Section Two", "bold", "italic", "inline code", "docs", "https://example.com", "old",
		"• first item", "◦ nested item", "✓ finished task", "○ open task", "1. numbered one",
		"▎ quoted line", "Name", "Value", "foo", "bar", "go", "fmt.Println(\"hi\")",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("formatted output missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "------") || strings.Contains(plain, "---") {
		t.Errorf("table/rule raw dashes leaked:\n%s", plain)
	}
	if !strings.Contains(out, "\x1b[") {
		t.Error("formatted output should include ANSI colors/styles")
	}
	// Code block should be syntax highlighted and boxed.
	if !strings.Contains(plain, "╭") || !strings.Contains(plain, "│") {
		t.Errorf("code block missing border:\n%s", plain)
	}
}

func TestAssistantMarkdownStreamingCodeFence(t *testing.T) {
	out := renderAssistantMarkdown("Before\n\n```python\nprint('hi')\n", 60)
	plain := ansi.Strip(out)
	if !strings.Contains(plain, "Before") || !strings.Contains(plain, "print('hi')") {
		t.Errorf("partial fence output = %q", plain)
	}
	if strings.Contains(plain, "```") {
		t.Errorf("partial fence leaked markers: %q", plain)
	}
}

func TestAssistantMarkdownWrapsToWidth(t *testing.T) {
	text := strings.Repeat("word ", 40) + "\n\n- " + strings.Repeat("item ", 30)
	out := renderAssistantMarkdown(text, 40)
	for _, line := range strings.Split(ansi.Strip(out), "\n") {
		if w := ansi.StringWidth(line); w > 44 {
			t.Errorf("line width = %d, want <= 44: %q", w, line)
		}
	}
}

func TestAssistantBlockUsesMarkdownRenderer(t *testing.T) {
	m := newUITestModel(120, 35)
	m.blocks = []block{{kind: "assistant", text: "## Heading\n\n**bold** response"}}
	m.render()
	view := ansi.Strip(m.view.GetContent())
	if !strings.Contains(view, "Heading") || !strings.Contains(view, "bold response") {
		t.Errorf("markdown assistant view missing content:\n%s", view)
	}
	if strings.Contains(view, "**") || strings.Contains(view, "## Heading") {
		t.Errorf("markdown markers leaked into view:\n%s", view)
	}
}

func TestAssistantMarkdownPreservesLinksAndEscapes(t *testing.T) {
	out := ansi.Strip(renderInline("see [site](https://example.com) and \\*literal\\* and snake_case_name"))
	for _, want := range []string{"site", "https://example.com", "*literal*", "snake_case_name"} {
		if !strings.Contains(out, want) {
			t.Errorf("inline output missing %q: %q", want, out)
		}
	}
}
