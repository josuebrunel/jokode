# Jokode

A slim, token-saving coding agent in Go with a Bubble Tea v2 TUI. Talks to any OpenAI-compatible `/chat/completions` endpoint.

<p align="center">
  <a href="https://github.com/josuebrunel/jokod">
    <img src="https://img.shields.io/badge/go-%2300ADD8.svg?style=for-the-badge&logo=go&logoColor=white" alt="Go">
  </a>
  <a href="https://github.com/josuebrunel/jokod">
    <img src="https://img.shields.io/github/actions/workflow/status/josuebrunel/jokod/ci.yml?branch=main&label=CI&logo=github-actions" alt="CI Status">
  </a>
  <a href="https://github.com/josuebrunel/jokod">
    <img src="https://img.shields.io/github/actions/workflow/status/josuebrunel/jokod/test.yml?branch=main&label=Test&logo=github-actions" alt="Test Status">
  </a>
</p>

## Contents

| Section | Description |
|---------|-------------|
| [Quick Start](#quick-start) | Get running in minutes |
| [Features](#features) | What Jokode can do |
| [Commands](#commands) | Keyboard shortcuts and slash commands |
| [Architecture](#architecture) | Project structure overview |
| [Configuration](#configuration) | MCP server setup |
| [License](#license) | Software license |

## Quick Start

```bash
# Set your model and API key
export MODEL=gpt-4o
export OPENAI_API_KEY=your-key
# Optional: custom base URL
export OPENAI_BASE_URL=https://api.openai.com/v1

# Run
go run github.com/josuebrunel/jokod
```

## Features

- **Slim read tool**: Optional offset/limit (default 200 lines), numbered lines, remaining lines note
- **Helpful edit errors**: Shows line numbers for zero/multiple matches
- **Output filter**: Strips ANSI, collapses repeats, caps at 8K (head+tail), special handling for `go test`
- **Token accounting**: Input/cached/output tokens per turn and per session
- **History pruning**: At 70% context, stubs old tool results then summarizes older turns
- **Plan/Build modes**: Tab to switch, plan mode refuses write/edit, bash stays with approval
- **Project notes**: Loads AGENTS.md at startup (4K cap)
- **Slash commands**: `/clear`, `/compact`, `/init`, `/model <name>`, `/exit`, `/quit`, `/sessions`, `/resume <id>`, `/search <words>`
- **Sessions & search**: SQLite at `~/.jokod/jokod.db` with FTS5 full-text search
- **Web tools**: Search (DuckDuckGo) and fetch (HTML→Markdown, passage selection, caching, host approval)
- **Diff rendering**: Side-by-side at ≥120 cols, unified below, syntax highlighting via chroma
- **MCP support**: Model Context Protocol via official Go SDK (off by default)

## Commands

| Key | Action |
|-----|--------|
| `Tab` | Toggle Plan/Build mode |
| `Ctrl+O` | Toggle tool call details |
| `Esc` | Interrupt / cancel approval |
| `PgUp/PgDn` | Scroll transcript |
| `/clear` | Clear history |
| `/compact` | Prune history now |
| `/init` | Initialize a new session |
| `/model <name>` | Switch model |
| `/exit` | Exit the application |
| `/quit` | Exit the application |
| `/sessions` | List saved sessions |
| `/resume <id>` | Resume a session |
| `/search <words>` | Search message history |
| `/quit` | Exit |

## Architecture

```
jokod/
├── agent/          # Agent loop, LLM client, tools
├── ui/             # Bubble Tea TUI
├── session/        # SQLite session storage + FTS5
├── web/            # Web search & fetch
├── mcp/            # Model Context Protocol
├── diff/           # Diff rendering (go-udiff + chroma)
└── filter/         # Output filtering
```

## Configuration

Create `~/.jokod/config.json` for MCP servers:

```json
{
  "servers": {
    "my-server": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/path/to/allowed"],
      "allowed_tools": ["read_file", "write_file"],
      "safe_tools": ["read_file"]
    }
  }
}
```

## License

MIT