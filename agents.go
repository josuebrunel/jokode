package main

import (
	"os"
	"strings"
)

const maxAgentsMDLen = 4000

const defaultAgentsMD = `You are running inside jokod, a slim coding and DevOps harness.

Tools: use read before editing; use edit for exact replacements and write for new or full-file changes; use bash for commands, tests and debugging; use search and fetch for web research; use mcp only for configured servers and allowed tools. Keep file paths within the project root.

Approvals: write, edit and bash require approval before running. The approval prompt shows exactly what will run. Plan mode refuses write and edit; bash is still allowed with approval because it can inspect the repo or change files. Build mode allows write and edit with approval. Tab switches modes.

Work directly in the launch directory, keep changes focused, run relevant tests, and report what changed and what remains unverified. When the project has its own AGENTS.md, follow it instead of this default note.`

func capAgentsMD(content string) string {
	if len(content) > maxAgentsMDLen {
		return content[:maxAgentsMDLen] + "\n[truncated]"
	}
	return content
}

func projectAgentsMD(root *os.Root) string {
	if root == nil {
		return ""
	}
	b, err := root.ReadFile("AGENTS.md")
	if err != nil {
		return ""
	}
	return capAgentsMD(string(b))
}

func loadAgentsMD(root *os.Root, fallback string) string {
	if content := projectAgentsMD(root); strings.TrimSpace(content) != "" {
		return content
	}
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		fallback = defaultAgentsMD
	}
	return capAgentsMD(fallback)
}
