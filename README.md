# Jokod

A slim, token-saving coding agent in Go with a Bubble Tea v2 TUI. Talks to any OpenAI-compatible `/chat/completions` endpoint.

<p align="center">
  <a href="https://github.com/josuebrunel/jokode/actions/workflows/ci.yml">
    <img src="https://img.shields.io/github/actions/workflow/status/josuebrunel/jokode/ci.yml?branch=master&style=for-the-badge&label=CI" alt="CI status">
  </a>
  <a href="https://github.com/josuebrunel/jokode/actions/workflows/test.yml">
    <img src="https://img.shields.io/github/actions/workflow/status/josuebrunel/jokode/test.yml?branch=master&style=for-the-badge&label=Test" alt="Test status">
  </a>
  <a href="https://go.dev">
    <img src="https://img.shields.io/badge/Go-1.27.4-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.27.4">
  </a>
  <a href="https://github.com/josuebrunel/jokode#license">
    <img src="https://img.shields.io/badge/License-MIT-green?style=for-the-badge" alt="MIT license">
  </a>
</p>

## Contents

- [Quick Start](#quick-start)
- [Features](#features)
- [Commands](#commands)
- [Configuration](#configuration)
- [Development](#development)
- [Architecture](#architecture)
- [License](#license)

## Quick Start

```bash
# 1. Clone and build
git clone https://github.com/josuebrunel/jokode.git
cd jokode
go build -o jokod .

# 2. Initialize config (~/.jokod/jokod.db and ~/.jokod/.env)
./jokod --init

# 3. Add an API key to ~/.jokod/.env (chmod 600), e.g.
#    OPENAI_API_KEY=sk-...

# 4. Run (defaults to provider openai, model gpt-4o)
./jokod

# Optional: pick another provider and model for one run
PROVIDER=deepseek MODEL=deepseek-chat ./jokod
```

## Features

- **Multi-provider**: OpenAI, Claude, Google, Deepseek, OpenCode, and Nvidia via OpenAI-compatible endpoints
- **TUI**: Bubble Tea v2 with a transcript sidebar, token usage, and diff viewer
- **Slim read tool**: Optional offset/limit (default 200 lines), numbered lines, remaining lines note
- **Helpful edit errors**: Shows line numbers for zero/multiple matches
- **Output filter**: Strips ANSI, collapses repeats, caps at 8K (head+tail), special handling for `go test`
- **Token accounting**: Input/cached/output tokens per turn and per session
- **History pruning**: At 70% context, stubs old tool results then summarizes older turns
- **Plan/Build modes**: Tab to switch; plan mode refuses write/edit, bash stays with approval
- **Project notes**: Loads `AGENTS.md` at startup (4K cap)
- **Slash commands**: `/clear`, `/compact`, `/init`, `/provider`, `/models`, `/model`, `/exit`, `/quit`, `/sessions`, `/resume`, `/search`
- **Command autocomplete**: Type `/` to open the command menu; Up/Down navigate, Tab completes, Enter runs or asks for arguments
- **Sessions & search**: SQLite at `~/.jokod/jokod.db` with FTS5 full-text search
- **Web tools**: Search (DuckDuckGo) and fetch (HTML to Markdown, passage selection, caching, host approval)
- **Diff rendering**: Side-by-side at 120+ columns, unified below, syntax highlighting via chroma
- **MCP support**: Model Context Protocol via the official Go SDK (off by default)

## Commands

| Key | Action |
|-----|--------|
| `Tab` | Toggle Plan/Build mode (when the command menu is closed) |
| `Up` / `Down` | Move command selection (when the command menu is open) |
| `Tab` / `Enter` | Complete or run the selected command (when the menu is open) |
| `Esc` | Dismiss the command menu |
| `Ctrl+O` | Toggle tool call details |
| `PgUp` / `PgDn` | Scroll transcript |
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

## Configuration

Everything except API keys is stored in SQLite at `~/.jokod/jokod.db` (sessions, providers, models, MCP servers, preferences). API keys are stored in `~/.jokod/.env` with `0600` permissions and are never written to the database. Run `jokod --init` to create the database and the `.env` template.

### API keys

```bash
# ~/.jokod/.env (chmod 600)
OPENAI_API_KEY=sk-...
ANTHROPIC_API_KEY=sk-ant-...
```

Normal environment variables take precedence over `.env` values.

### Built-in providers

| Provider | Env var | Base URL | Default model |
|----------|---------|----------|---------------|
| `openai` | `OPENAI_API_KEY` | `https://api.openai.com/v1` | `gpt-4o` |
| `claude` | `ANTHROPIC_API_KEY` | `https://api.anthropic.com/v1` | `claude-sonnet-4-5` |
| `google` | `GEMINI_API_KEY` | `https://generativelanguage.googleapis.com/v1beta/openai` | `gemini-2.5-pro` |
| `deepseek` | `DEEPSEEK_API_KEY` | `https://api.deepseek.com/v1` | `deepseek-chat` |
| `opencode` | `OPENCODE_API_KEY` | `https://opencode.ai/zen/v1` | `qwen3-coder` |
| `nvidia` | `NVIDIA_API_KEY` | `https://integrate.api.nvidia.com/v1` | `meta/llama-3.3-70b-instruct` |

- `PROVIDER` and `MODEL` override the stored provider preference and model.
- `JOKOD_BASE_URL` (or `OPENAI_BASE_URL` for the openai provider) overrides the base URL.
- Use `/provider <name>` inside the TUI to switch providers; the choice is saved to SQLite.
- Use `/models` to list models for the active provider, and `/model <name>` to switch model.

### MCP servers

MCP server definitions live in the `mcp_servers` table in SQLite. Legacy `~/.jokod/config.json` files are imported automatically on first run and renamed to `config.json.migrated`.

## Development

```bash
go vet ./...
go test ./...
go build -o jokod .
```

## Architecture

```
jokode/
├── main.go         # Agent loop, LLM client, tools, entry point
├── ui.go           # Bubble Tea TUI, command menu
├── session.go      # SQLite sessions/messages + FTS5
├── config.go       # SQLite providers/models/prefs, .env loader
├── web.go          # Web search & fetch
├── mcp.go          # Model Context Protocol
├── diff.go         # Diff rendering (go-udiff + chroma)
└── filter.go       # Output filtering
```

## License

MIT
