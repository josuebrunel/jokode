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

# 2. Initialize config (~/.jokod/config.json and ~/.jokod/jokod.db)
./jokod --init

# 3. Add an API key in ~/.jokod/config.json under providers.<name>.api_key
#    (the file is chmod 600), or export the provider's env var, e.g.
#    OPENAI_API_KEY=sk-...

# 4. Run (defaults to provider openai, model gpt-4o)
./jokod

# Optional: override provider, model, variant or base URL for one run (not saved)
./jokod --provider deepseek --model deepseek-chat --variant high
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
- **Project notes**: Loads `AGENTS.md` at startup (4K cap), falling back to a built-in harness note or `default_agents_md` in `config.json`
- **Single JSON config**: All settings, providers, secrets, MCP servers and favorites in `~/.jokod/config.json` (0600); env vars are fallbacks
- **One-off CLI overrides**: `--provider`, `--model`, `--variant`, and `--base-url` for a single run without saving
- **Model picker**: `/models` opens a searchable modal with Favorites pinned on top, provider labels, favorite/unfavorite with `Ctrl+F`, and variant cycling with `Ctrl+V`
- **Model variants**: Optional reasoning effort/variant saved in config or set with `/variant`
- **Slash commands**: `/clear`, `/compact`, `/init`, `/provider`, `/models`, `/variant`, `/exit`, `/quit`, `/sessions`, `/resume`, `/search`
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
| `Up` / `Down` | Navigate model picker (when open) |
| `Enter` | Select highlighted model (picker) or save API key (API key prompt) |
| `Ctrl+F` | Favorite/unfavorite highlighted model (when picker is open) |
| `Ctrl+V` | Cycle variant in the model picker (`low`, `medium`, `high`, default) |
| `Ctrl+U` | Clear model search or API key input |
| `Esc` | Close the model picker or cancel the API key prompt |
| `/clear` | Clear history |
| `/compact` | Prune history now |
| `/init` | Initialize a new session |
| `/provider [name]` | List or switch providers |
| `/models [provider]` | Open model picker (optionally filtered by provider) |
| `/variant <name>` | Set reasoning variant (for example `low`, `medium`, `high`) |
| `/exit` | Exit the application |
| `/quit` | Exit the application |
| `/sessions` | List saved sessions |
| `/resume <id>` | Resume a session |
| `/search <words>` | Search message history |

## Configuration

All configuration lives in `~/.jokod/config.json` with `0600` permissions: active provider, model, variant, defaults, provider definitions (including API keys), MCP servers, and favorites. Sessions, messages, and token usage stay in SQLite at `~/.jokod/jokod.db` so search and history remain fast. Run `jokod --init` to create both files and seed the default providers.

### config.json example

```json
{
  "provider": "openai",
  "model": "gpt-4o",
  "variant": "high",
  "default_provider": "openai",
  "default_model": "gpt-4o",
  "providers": {
    "openai": {
      "base_url": "https://api.openai.com/v1",
      "api_key_env": "OPENAI_API_KEY",
      "api_key": "sk-...",
      "protocol": "openai",
      "default_model": "gpt-4o",
      "models": ["gpt-4o", "gpt-4o-mini", "gpt-4.1", "o3-mini"],
      "enabled": true
    }
  },
  "mcp_servers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "allowed_tools": ["read_file"],
      "safe_tools": ["read_file"]
    }
  },
  "favorites": [
    {"provider": "openai", "model": "gpt-4o"}
  ],
  "default_agents_md": ""
}
```

Default providers (`openai`, `claude`, `google`, `deepseek`, `opencode`, `nvidia`) are seeded automatically if missing, including their base URL, API key env name, default model, and model list.

Project notes are loaded from `AGENTS.md` in the directory where you launch `jokod`, capped at 4,000 characters. When no `AGENTS.md` exists, jokod uses a built-in harness note explaining tools, approvals, and plan/build modes. Set `default_agents_md` in `config.json` to replace that fallback with your own global instructions.

### API keys, env fallbacks and CLI overrides

Set a provider's key with `providers.<name>.api_key` in `config.json`; no environment variables are required when config is complete. Environment variables are only fallbacks when the matching config value is empty:

```bash
# Fallbacks when config.json has no key / base URL / variant
OPENAI_API_KEY=sk-...
JOKOD_BASE_URL=https://api.openai.com/v1 VARIANT=high ./jokod

# One-off overrides (not saved to config.json)
./jokod --provider deepseek --model deepseek-chat --variant high --base-url https://api.deepseek.com/v1
```

- API keys: `providers.<name>.api_key` first, then the provider's `api_key_env` variable; Google also falls back to `GOOGLE_API_KEY`.
- Provider, model, variant and base URL come from `config.json` first. `PROVIDER`, `MODEL`, `VARIANT`/`EFFORT`, `JOKOD_BASE_URL`, and `OPENAI_BASE_URL` (for `openai`) are fallbacks only.
- `--provider`, `--model`, `--variant`, and `--base-url` override config for the current run and are never saved.
- Use `/provider <name>` inside the TUI to switch providers; the choice is saved to `config.json`.
- Use `/models` to open the model picker. Type to search, `Up`/`Down` to navigate, `Enter` to select (updates provider, model and variant), `Ctrl+F` to favorite/unfavorite, `Ctrl+V` to cycle variant, and `Esc` to close. Favorites are pinned at the top and saved in `config.json`.
- If the selected provider has no API key, jokod prompts for it and saves it to `providers.<name>.api_key` in `config.json`.
- `/variant <name>` sets the reasoning variant.

### Built-in providers

| Provider | Env var | Base URL | Default model |
|----------|---------|----------|---------------|
| `openai` | `OPENAI_API_KEY` | `https://api.openai.com/v1` | `gpt-4o` |
| `claude` | `ANTHROPIC_API_KEY` | `https://api.anthropic.com/v1` | `claude-sonnet-4-5` |
| `google` | `GEMINI_API_KEY` | `https://generativelanguage.googleapis.com/v1beta/openai` | `gemini-2.5-pro` |
| `deepseek` | `DEEPSEEK_API_KEY` | `https://api.deepseek.com/v1` | `deepseek-chat` |
| `opencode` | `OPENCODE_API_KEY` | `https://opencode.ai/zen/v1` | `qwen3-coder` |
| `nvidia` | `NVIDIA_API_KEY` | `https://integrate.api.nvidia.com/v1` | `meta/llama-3.3-70b-instruct` |

### MCP servers and migration

MCP server definitions live under `mcp_servers` in `config.json`.

On first run, jokod automatically migrates the previous SQLite config tables (`providers`, `models`, `prefs`, `mcp_servers`) and `~/.jokod/.env` keys into `config.json`, then drops the old tables and renames the env file to `.env.migrated`. Legacy MCP-only `config.json` files are imported and backed up as `config.json.migrated`.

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
├── picker.go       # Searchable model picker with favorites
├── agents.go       # Project AGENTS.md loading and default fallback
├── session.go      # SQLite sessions/messages + FTS5
├── config.go       # config.json providers/models/secrets, migration
├── web.go          # Web search & fetch
├── mcp.go          # Model Context Protocol
├── diff.go         # Diff rendering (go-udiff + chroma)
└── filter.go       # Output filtering
```

## License

MIT
