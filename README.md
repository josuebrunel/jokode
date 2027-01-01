# Jokod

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
| [Features](#features) | What Jokod can do |
| [Commands](#commands) | Keyboard shortcuts and slash commands |
| [Architecture](#architecture) | Project structure overview |
| [Configuration](#configuration) | Providers, API keys and MCP setup |
| [License](#license) | Software license |

## Quick Start

```bash
# 1. Initialize config (~/.jokod/jokod.db and ~/.jokod/.env)
go run github.com/josuebrunel/jokod --init

# 2. Add an API key to ~/.jokod/.env (chmod 600), e.g.
#    OPENAI_API_KEY=sk-...

# 3. Run (defaults to provider openai, model gpt-4o)
go run github.com/josuebrunel/jokod

# Optional: pick another provider/model
PROVIDER=deepseek MODEL=deepseek-chat go run github.com/josuebrunel/jokod
```

## Features

- **Slim read tool**: Optional offset/limit (default 200 lines), numbered lines, remaining lines note
- **Helpful edit errors**: Shows line numbers for zero/multiple matches
- **Output filter**: Strips ANSI, collapses repeats, caps at 8K (head+tail), special handling for `go test`
- **Token accounting**: Input/cached/output tokens per turn and per session
- **History pruning**: At 70% context, stubs old tool results then summarizes older turns
- **Plan/Build modes**: Tab to switch, plan mode refuses write/edit, bash stays with approval
- **Project notes**: Loads AGENTS.md at startup (4K cap)
- **Multi-provider**: OpenAI, Claude, Google, Deepseek, OpenCode, Nvidia (all OpenAI-compatible)
- **Slash commands**: `/clear`, `/compact`, `/init`, `/provider <name>`, `/models`, `/model <name>`, `/exit`, `/quit`, `/sessions`, `/resume <id>`, `/search <words>`
- **Command autocomplete**: type `/` to open the command menu; Up/Down navigate, Tab completes, Enter runs or asks for arguments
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
| `/provider [name]` | List or switch providers |
| `/models [provider]` | List models for a provider |
| `/model <name>` | Switch model |
| `/exit` | Exit the application |
| `/quit` | Exit the application |
| `/sessions` | List saved sessions |
| `/resume <id>` | Resume a session |
| `/search <words>` | Search message history |

## Architecture

```
jokod/
├── main.go         # Agent loop, LLM client, tools, entry point
├── ui.go           # Bubble Tea TUI
├── session.go      # SQLite sessions/messages + FTS5
├── config.go       # SQLite providers/models/prefs, .env loader
├── web.go          # Web search & fetch
├── mcp.go          # Model Context Protocol
├── diff.go         # Diff rendering (go-udiff + chroma)
└── filter.go       # Output filtering
```

## Configuration

Everything except API keys lives in SQLite at `~/.jokod/jokod.db` (sessions, providers, models, MCP servers, preferences). API keys live in `~/.jokod/.env` with `0600` permissions. Run `jokod --init` to create the database and the `.env` template.

### Built-in providers

| Provider | Env var | Base URL | Default model |
|----------|---------|----------|---------------|
| `openai` | `OPENAI_API_KEY` | `https://api.openai.com/v1` | `gpt-4o` |
| `claude` | `ANTHROPIC_API_KEY` | `https://api.anthropic.com/v1` | `claude-sonnet-4-5` |
| `google` | `GEMINI_API_KEY` | `https://generativelanguage.googleapis.com/v1beta/openai` | `gemini-2.5-pro` |
| `deepseek` | `DEEPSEEK_API_KEY` | `https://api.deepseek.com/v1` | `deepseek-chat` |
| `opencode` | `OPENCODE_API_KEY` | `https://opencode.ai/zen/v1` | `qwen3-coder` |
| `nvidia` | `NVIDIA_API_KEY` | `https://integrate.api.nvidia.com/v1` | `meta/llama-3.3-70b-instruct` |

- `PROVIDER` and `MODEL` env vars override the stored provider preference and model.
- `JOKOD_BASE_URL` (or `OPENAI_BASE_URL` for the openai provider) overrides the base URL.
- Switch providers at runtime with `/provider <name>`; the choice is saved to SQLite.

### MCP servers

MCP servers are stored in the `mcp_servers` table in SQLite. Legacy `~/.jokod/config.json` files are imported automatically on first run and renamed to `config.json.migrated`.

## License

MIT