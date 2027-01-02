package project

import (
	"os"
	"strings"
)

const MaxAgentsMDLen = 4000

const DefaultAgentsMD = `You are running inside jokod, a slim coding and DevOps harness.

Tools: use read before editing; use grep/glob/ls to discover code; use edit for one exact replacement, apply_patch for atomic multi-file or multi-hunk edits, and write for new or full-file changes; use bash for commands, tests and debugging; use search and fetch for web research; use mcp only for configured servers and allowed tools. Keep file paths within the project root.

Approvals: the approval prompt shows exactly what will run and explicit permission rules take precedence. Build mode allows write, edit, apply_patch and bash by default; high-risk bash commands (rm -rf, force push, etc.) still ask unless explicitly allowed. Plan mode refuses write, edit and apply_patch; bash still asks for approval because it can inspect the repo or change files. Tab switches modes. File tools are confined to the project root, but bash is not sandboxed and runs with your user's permissions. Before state-changing turns jokod saves a workspace checkpoint; /undo restores the latest one.

Work directly in the launch directory, keep changes focused, run relevant tests, and report what changed and what remains unverified. When the project has its own AGENTS.md, follow it instead of this default note.`

func CapAgentsMD(content string) string {
	if len(content) > MaxAgentsMDLen {
		return content[:MaxAgentsMDLen] + "\n[truncated]"
	}
	return content
}

func ProjectAgentsMD(root *os.Root) string {
	if root == nil {
		return ""
	}
	b, err := root.ReadFile("AGENTS.md")
	if err != nil {
		return ""
	}
	return CapAgentsMD(string(b))
}

func LoadAgentsMD(root *os.Root, fallback string) string {
	if content := ProjectAgentsMD(root); strings.TrimSpace(content) != "" {
		return content
	}
	fallback = strings.TrimSpace(fallback)
	if fallback == "" {
		fallback = DefaultAgentsMD
	}
	return CapAgentsMD(fallback)
}
