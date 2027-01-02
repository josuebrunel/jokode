# Jokod

A slim, token-saving coding agent in Go with a Bubble Tea v2 TUI. Talks to any OpenAI-compatible `/chat/completions` endpoint.

<p align="center">
  <img src="docs/screenshot.png" alt="Jokod TUI screenshot" width="100%">
</p>

<p align="center">
  <a href="https://github.com/josuebrunel/jokode/actions/workflows/ci.yml">
    <img src="https://img.shields.io/github/actions/workflow/status/josuebrunel/jokode/ci.yml?branch=main&style=for-the-badge&label=CI" alt="CI status">
  </a>
  <a href="https://github.com/josuebrunel/jokode/actions/workflows/test.yml">
    <img src="https://img.shields.io/github/actions/workflow/status/josuebrunel/jokode/test.yml?branch=main&style=for-the-badge&label=Test" alt="Test status">
  </a>
  <a href="https://go.dev">
    <img src="https://img.shields.io/badge/Go-1.27.4-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.27.4">
  </a>
  <a href="https://github.com/josuebrunel/jokode#license">
    <img src="https://img.shields.io/badge/License-MIT-green?style=for-the-badge" alt="MIT license">
  </a>
</p>

## Contents

- [Installation](#installation)
- [Quick Start](#quick-start)
- [Features](#features)
- [Commands](#commands)
- [Configuration](#configuration)
- [Development](#development)
- [Architecture](#architecture)
- [License](#license)

## Installation

Prebuilt static binaries are published on the [GitHub Releases](https://github.com/josuebrunel/jokode/releases) page for Linux and macOS (`amd64`/`arm64`) and Windows (`amd64`), along with `checksums.txt`.

### Linux / macOS

```bash
# Pick the binary for your platform (example: linux-amd64)
binary=jokod-linux-amd64 # or jokod-linux-arm64, jokod-darwin-amd64, jokod-darwin-arm64
base=https://github.com/josuebrunel/jokode/releases/latest/download

curl -fLO "$base/$binary"
curl -fLO "$base/checksums.txt"
grep " $binary\$" checksums.txt | sha256sum -c -
chmod +x "$binary"
sudo mv "$binary" /usr/local/bin/jokod
jokod --help
```

### Windows

Download `jokod-windows-amd64.exe` from the latest release, verify it against `checksums.txt`, rename it to `jokod.exe`, and add its directory to `PATH`.

### Build from source

```bash
git clone https://github.com/josuebrunel/jokode.git
cd jokode
go build -ldflags="-X github.com/josuebrunel/jokod/internal/cli.Version=$(git describe --tags --always --dirty)" -o jokod .
go install .
```

## Quick Start

```bash
# 1. Initialize config (~/.jokod/config.json and ~/.jokod/jokod.db)
jokod --init

# 2. Add an API key in ~/.jokod/config.json under providers.<name>.api_key
#    (the file is chmod 600), or export the provider's env var, e.g.
#    OPENAI_API_KEY=sk-...

# 3. Run (defaults to provider openai, model gpt-6.3-astra)
jokod

# Optional: override provider, model, variant or base URL for one run (not saved)
jokod --provider deepseek --model deepseek-v4-pro --variant high

# CLI helpers
jokod models                  # list available models as provider/model
jokod sessions                # list saved sessions
jokod resume <session-id>     # resume a session in the TUI
jokod continue                # continue the most recent session
jokod run "fix the tests"     # headless run; use --auto to approve tool calls
jokod undo                    # restore the latest workspace checkpoint
jokod sync                    # sync catalog.json from the repo into SQLite
```

## Features

- **Multi-provider**: OpenAI, Anthropic/Claude, Google, DeepSeek, OpenCode, NVIDIA, OpenRouter, Groq, Mistral, and xAI via OpenAI-compatible endpoints
- **DB-backed model catalog**: Curated providers and recent models are embedded from `catalog.json`, stored in SQLite, and can be refreshed from the public repo with `jokod sync`
- **CLI workflows**: List sessions, resume or continue sessions, list models, and run prompts headlessly with `--run`/`run` and `--auto`
- **Headless automation**: `jokod run` supports NDJSON event streams (`--json`), Plan/Build selection (`--mode`), turn limits (`--max-turns`), overall timeouts (`--timeout`), prompts from files or stdin, signal-aware cancellation that saves progress, and deterministic exit codes
- **TUI**: Bubble Tea v2 with a transcript sidebar, collapsed thoughts (including inline `<thought>` blocks, expanded via `Ctrl+O` with `Thought: <duration>` headers), dynamic action status (`Waiting for model…`, `Thinking…`, `Preparing shell command…`, `Running shell…` with the active command and streamed output tail), run meta lines with duration and tok/s, token usage, and diff viewer
- **Response formatting**: Assistant replies render a lightweight Markdown view with styled headings, bold/italic/emphasis, inline code, links, bullet/numbered/task lists, blockquotes, tables, horizontal rules, and syntax-highlighted fenced code blocks; `/copy` and drag selection keep the underlying response text
- **Popup pickers**: `/models`, `/variant`, `/provider`, `/sessions`, `/resume`, `/search` results, and `/mcp` servers open centered popups with search/filter, arrow-key selection, and Enter confirm; provider switching shows active/key state, session/search pickers resume the selected session, `Ctrl+D` deletes a session or removes an MCP server after `y` confirmation, and Esc closes without wiping the transcript
- **API key prompt**: Type, bracketed-paste, or `Ctrl+V` an API key, masked while entering
- **Slim read tool**: Optional offset/limit (default 200 lines), numbered lines, remaining lines note
- **Local code navigation**: Root-confined read-only `grep` (regex/literal, include/exclude globs, context lines, result caps), `glob` (`*`, `?`, `**`, sorted/capped), and `ls` (depth-limited tree) that skip `.git`, `vendor`, `node_modules`, and gitignored files
- **Helpful edit errors**: Shows line numbers for zero/multiple matches
- **Atomic multi-file patch tool**: `apply_patch` applies multi-hunk edits across files after validating every hunk, rolls back on write failure, refuses in Plan mode, and shows a combined diff preview when approval is required
- **Output filter**: Strips ANSI, collapses repeats, caps at 8K (head+tail), special handling for `go test`
- **Parallel tool calls**: Consecutive read-only/idempotent calls (`read`, `grep`, `glob`, `ls`, `search`, `fetch`) from one model response run concurrently with a bounded pool of 4; state-changing calls stay ordered barriers, tool results and transcript events keep call order, interactive approvals are serialized, and cancellation stops in-flight calls
- **Checkpoints & undo**: Before a turn runs state-changing tools, jokod snapshots the project's regular files under `~/.jokod/checkpoints`; restore the latest snapshot with `/undo` in the TUI or `jokod undo` (repeated undo walks back through older per-turn checkpoints)
- **Bash guardrails**: High-risk bash patterns (`rm -rf`, `git push --force`, `git reset --hard`, `git clean -f`, `chmod 777`, pipe-to-shell, etc.) ask for approval by default in Build mode and can be set to `deny` or `off` via config; exact CLI and saved permission rules always take precedence
- **Bash tool**: Configurable timeout (`bash_timeout`/`JOKOD_BASH_TIMEOUT`/`--bash-timeout`/per-call `timeout_seconds`), live tail streaming to the TUI status line and headless stderr (or NDJSON `tool_output` events), 64 KB capped capture, background jobs (`start`/`poll`/`kill`/`list`), process-group cancellation, and clear exit codes (124 on timeout, 130 on cancellation)
- **Token accounting**: Input/cached/output tokens per turn and per session, plus context percent/window
- **Model limits & cost estimates**: Context/output limits and pricing come from the active catalog model; per-turn and session costs include input, output, cache-read, and cache-write rates
- **Budgets**: Optional token or cost caps (`--token-budget`, `--cost-budget`, config, or env) stop a run/session with a clear message before more work is done
- **Retries and timeouts**: Bounded exponential backoff with jitter for 429, 5xx, transient network errors, and timeouts before any output is streamed; honors `Retry-After`; non-retryable 4xx errors fail fast with actionable messages; request/turn timeouts and retry count are configurable
- **Token-aware compaction**: Tracks reported prompt tokens plus a conservative estimator (ASCII/non-ASCII aware, strips unsent reasoning/thoughts); at a configurable threshold (default 70% of context) it summarizes older history with a model-generated summary or deterministic fallback while preserving complete assistant tool-call/tool-result groups and the latest user turn; `/compact` reports whether and how many tokens were compacted and auto-compaction notifies the TUI
- **Plan/Build modes**: Tab to switch; Build is red and autonomous by default, Plan is blue, refuses write/edit, and asks before bash commands
- **Permission choices**: Tool approvals show selectable options (`Allow once`, `Always allow`, `Deny`) with arrow/Enter selection or `y`/`a`/`n` shortcuts; `Always allow` saves an exact tool/target rule
- **CLI permissions**: One-off `--allow`/`--deny` flags, persisted rules via `jokod permissions`, and numbered approval choices during headless `run`
- **Project notes**: Loads `AGENTS.md` at startup (4K cap), falling back to a built-in harness note or `default_agents_md` in `config.json`
- **JSON config**: Secrets, active selections, MCP servers, favorites, provider overrides, and debug settings live in `~/.jokod/config.json` (0600); env vars are fallbacks
- **Debug logging**: `--debug`/`--verbose` (or `JOKOD_DEBUG=1`, or `debug: true` in config) writes structured JSON-line events with timings, token usage, tool results, and compaction events; secrets are redacted and payloads truncated, headless defaults to stderr, and the TUI defaults to `~/.jokod/jokod.log`
- **One-off CLI overrides**: `--provider`, `--model`, `--variant`, and `--base-url` for a single run without saving
- **Model picker**: `/models` opens a searchable modal with Favorites pinned on top, provider labels, catalog display names, favorite/unfavorite with `Ctrl+F`, and a variant picker with `Ctrl+V`
- **Model variants**: `/variant` opens a selectable variant popup (`default`, `low`, `medium`, `high`); `/variant <name>` sets one directly
- **Slash commands**: `/clear`, `/compact`, `/copy`, `/init`, `/undo`, `/provider`, `/models`, `/mcp`, `/variant`, `/exit`, `/quit`, `/sessions`, `/resume`, `/search`
- **Clipboard**: Drag in the transcript to select and copy text; `/copy` copies the last assistant response; `Ctrl+V` in the prompt pastes text or reads an image from the system clipboard, saves it under `.jokod/images/`, and inserts the image path into the prompt
- **Command autocomplete**: Type `/` to open the command menu; Up/Down navigate, Tab completes, Enter runs or asks for arguments
- **Prompt history**: Up/Down in the prompt cycles through user messages from the current or resumed session and restores your draft
- **Growing prompt**: The prompt expands with wrapped or multiline input up to the available terminal height so the whole draft stays visible
- **In-process messages**: Submit a new prompt while the model is thinking or a tool is running; it queues in the transcript and is injected into the conversation at the next safe point
- **Sessions & search**: SQLite at `~/.jokod/jokod.db` with FTS5 full-text search; sessions are saved incrementally after each completed turn and only after at least one user/assistant exchange; `/sessions` supports `Ctrl+D` deletion with confirmation (deleting the current session starts a fresh one)
- **Web tools**: Search (DuckDuckGo) and fetch (HTML to Markdown, passage selection, caching, host approval)
- **Diff rendering**: Side-by-side at 120+ columns, unified below, syntax highlighting via chroma
- **MCP support**: Model Context Protocol via the official Go SDK, off by default; configure servers with `jokod mcp add ...` or `/mcp add ...` (plus `list`/`remove` and a `/mcp` picker), and when `mcp_servers` is configured one lazy `mcp(action, server, tool, args)` tool supports `list`/`describe`/`call` with `allowed_tools`/`safe_tools`, selectable approval prompts, Plan mode refusal for unsafe tools, filtered output, and subprocess cleanup on exit

## Commands

| Key | Action |
|-----|--------|
| `Tab` | Toggle Plan/Build mode (when the command menu is closed) |
| `Up` / `Down` | Move command selection (when the command menu is open) |
| `Up` / `Down` | Recall previous session prompts (when the command menu is closed) |
| `Tab` / `Enter` | Complete or run the selected command (when the menu is open) |
| `Esc` | Dismiss the command menu, selection, or active run |
| Mouse drag | Select transcript text and copy it to the clipboard on release |
| `Ctrl+O` / click `+` | Toggle tool call and thought details |
| `PgUp` / `PgDn` | Scroll transcript |
| `Up` / `Down` | Navigate model picker (when open) |
| `Enter` | Select highlighted model (picker) or save API key (API key prompt) |
| `Ctrl+F` | Favorite/unfavorite highlighted model (when picker is open) |
| `Ctrl+V` | Open variant picker in the model picker (`default`, `low`, `medium`, `high`) |
| `Ctrl+U` | Clear model search or API key input |
| `Ctrl+D` | Delete the selected session (or remove the selected MCP server); confirm with `y`, cancel with `n`/`Esc` |
| `Ctrl+V` | Paste text or an image path into the prompt; or paste into the API key prompt or model search. Images are saved under `.jokod/images/` |
| `Esc` | Close the model picker, cancel the API key prompt, or deny a permission prompt |
| `Up` / `Down`, `Enter` | Select and confirm a permission choice |
| `y` / `a` / `n` | Quickly allow once, always allow, or deny a permission prompt |
| `/clear` | Clear history |
| `/compact` | Compact history now and report token savings |
| `/undo` | Restore the latest workspace checkpoint |
| `/copy` | Copy the last assistant response to the clipboard |
| `/init` | Initialize a new session |
| `/provider [name]` | Open the provider picker, or switch directly by name |
| `/models [provider]` | Open model picker (optionally filtered by provider) |
| `/mcp [list]` | Open the MCP server picker (`Enter` shows details, `Ctrl+D` removes with confirmation) |
| `/mcp add [--env K=V] [--allowed-tools a,b] [--safe-tools c] <name> <command> [args...]` | Add or update an MCP server in `config.json` and reload it live |
| `/mcp remove <name>` | Remove a configured MCP server |
| `/variant [name]` | Open the variant picker, or set and save a variant directly |
| `/exit` | Exit the application |
| `/quit` | Exit the application |
| `/sessions` | Open the saved-session picker (`Ctrl+D` deletes with confirmation) |
| `/resume [id]` | Open the session picker, or resume directly by id |
| `/search <words>` | Search message history and open a results picker |

### CLI commands

| Command | Action |
|---------|--------|
| `jokod` | Start the TUI |
| `jokod -h` / `jokod --help` / `jokod help` | Show available commands and flags |
| `jokod --init` / `jokod init` | Create config and database, seed providers |
| `jokod sessions` / `jokod --sessions` | List saved sessions (default 50, use `-n`/`--limit`) |
| `jokod resume <id>` / `jokod --resume <id>` | Start the TUI with a saved session |
| `jokod continue` / `jokod --continue` | Start the TUI with the most recent session |
| `jokod models [provider]` / `jokod --models` | List available `provider/model` pairs |
| `jokod run <message>` / `jokod --run <message>` | Run headlessly and print the reply; `--auto` approves tool calls, `--json` emits NDJSON events, `--mode plan\|build`, `--max-turns n`, `--timeout duration`, `--prompt-file <path>`/`-f`, and `--stdin` are supported |
| `jokod sync [source]` / `jokod --sync` | Fetch `catalog.json` (repo URL or local path) and update SQLite |
| `jokod permissions [list]` | List saved tool permission rules |
| `jokod permissions allow\|deny\|ask <tool[:target]>` | Save a permission rule (including an explicit `ask` override) |
| `jokod mcp [list]` | List configured MCP servers |
| `jokod mcp add [flags] <name> <command> [args...]` | Add or update an MCP server (`--env KEY=VALUE`, `--allowed-tools a,b`, `--safe-tools c`) |
| `jokod mcp remove <name>` | Remove a configured MCP server |
| `jokod --provider ... --model ... --variant ... --base-url ...` | One-off runtime overrides |
| `jokod --bash-timeout <duration>` | Override the bash command timeout for this run (default 2m) |
| `jokod --context-limit <n>` / `--output-limit <n>` | Override catalog context/output limits for this run |
| `jokod --token-budget <n>` / `--cost-budget <usd>` | Stop the run/session after a token or estimated-cost cap |
| `jokod --compact-threshold <percent>` / `--max-turns <n>` | Configure auto-compaction threshold and model turn cap |
| `jokod --allow <tool[:target]>` / `--deny <tool[:target]>` | One-off permission overrides (repeatable) |
| `jokod --debug` / `--verbose` | Write structured, redacted debug logs |
| `jokod --log-file <dest>` | Debug log destination: `stderr`, `off`, or a file path |

`run`, `resume`, and `continue` can be combined so a headless run can continue a session (`jokod run --continue "next step"` or `jokod run --session <id> "next step"`). Set `JOKOD_CATALOG_URL` to point `jokod sync` at a custom catalog URL.

### Headless automation and CI

```bash
# Stream newline-delimited JSON events and a final result
jokod run --json --mode build --max-turns 8 --timeout 10m "fix the failing tests"

# Read a long prompt from a file (or from stdin with --stdin)
jokod run --json --prompt-file task.md --auto
printf 'summarize the changes on this branch' | jokod run --json --stdin --mode plan
```

With `--json`, stdout contains one JSON object per line. Event types are `run_start`, `delta`, `reasoning_delta`, `thought_start`, `tool_call`, `tool_start`, `tool_output`, `tool_end`, `approval`, `approval_result`, `compaction`, `warning`, `usage`, and `result`. `compaction` reports automatic history compaction with before/after token counts, threshold, summary source, and message counts. `tool_output` streams the current bash output line; in plain mode the same lines go to stderr prefixed with `[bash]`. `run_start` includes `context_limit` (and `output_limit` when known); `usage` includes `cost_usd`, `session_cost_usd`, `context_used`, `context_limit`, and `context_percent`. The final `result` event includes `status` (`ok`, `error`, `cancelled`, or `timeout`), `session_id`, `content`, token totals, `cost_usd`, context usage (`context_used`, `context_limit`, `context_percent`), configured budgets, and `error` when present. Without `--json`, headless output stays plain text, tool/approval notices go to stderr, and a final `[usage]` summary on stderr reports context percent/window, tokens, and estimated cost.

`SIGINT` and `SIGTERM` cancel the active request, stop waiting for approvals, save completed progress, emit a cancelled `result` in JSON mode, and exit with a deterministic code: `0` success, `1` run error, `2` CLI usage error, `124` timeout, and `130` cancellation or signal.

## Configuration

User settings and secrets live in `~/.jokod/config.json` with `0600` permissions: active provider, model, variant, defaults, API keys, provider overrides, MCP servers, and favorites. The provider/model catalog, sessions, messages, and token usage live in SQLite at `~/.jokod/jokod.db` so search, history, and model lists stay fast. Run `jokod --init` to create both files and seed the default providers.

### config.json example

```json
{
  "provider": "openai",
  "model": "gpt-6.3-astra",
  "variant": "high",
  "default_provider": "openai",
  "default_model": "gpt-6.3-astra",
  "providers": {
    "openai": {
      "base_url": "https://api.openai.com/v1",
      "api_key_env": "OPENAI_API_KEY",
      "api_key": "sk-...",
      "protocol": "openai",
      "default_model": "gpt-6.3-astra",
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
  "permissions": {
    "bash": "ask",
    "bash:git status": "allow",
    "write": "ask"
  },
  "favorites": [
    {"provider": "openai", "model": "gpt-6.3-astra"}
  ],
  "default_agents_md": "",
  "debug": false,
  "log_file": "",
  "request_timeout": "2m",
  "turn_timeout": "10m",
  "bash_timeout": "2m",
  "max_retries": 3,
  "context_limit": 1050000,
  "output_limit": 128000,
  "compaction_threshold": 70,
  "max_turns": 25,
  "token_budget": 250000,
  "cost_budget": 5,
  "dangerous_bash_action": "ask",
  "dangerous_bash_patterns": []
}
```

`bash_timeout` sets how long foreground bash commands may run before their process group is killed (default 2m); a tool call can override it with `timeout_seconds`. `dangerous_bash_action` controls high-risk bash commands (`ask` by default, `deny` to block, or `off` to disable guardrails); `dangerous_bash_patterns`, when non-empty, replaces the built-in regex list. `compaction_threshold` is the percentage of the context limit that triggers auto-compaction (default 70), and `max_turns` caps model turns per run (default 25); both also accept `JOKOD_COMPACTION_THRESHOLD` / `JOKOD_MAX_TURNS` fallbacks, and `--compact-threshold` / `--max-turns` override them for one run. Compaction summarizes older groups with a separate model request (falling back to a deterministic local summary on failure), preserving complete assistant tool-call/tool-result groups and the latest user turn. `context_limit` and `output_limit` override catalog limits when set; leave them unset to use the active model's catalog values (falling back to 128K context when the catalog has no entry). `token_budget` and `cost_budget` cap session usage for a run: when exceeded, the agent stops before running more tools or turns and reports a clear `budget exceeded` message. Leave budgets at `0`/unset to disable them.

Default providers are seeded from the embedded catalog (`catalog.json`) on first run. Model lists are stored in `catalog_providers` / `catalog_models` in `~/.jokod/jokod.db`; legacy `models` arrays or custom providers in `config.json` are imported into the catalog tables on load. Built-in provider metadata is refreshed from the catalog while your API keys and enabled flags stay in `config.json`.

### Model catalog sync

The repository ships `catalog.json`, generated from the `opencode/models.dev` snapshot with main providers and recent tool-capable models. jokod embeds this snapshot for offline use and syncs it into SQLite on startup. To update from the public repo without rebuilding:

```bash
jokod sync                                  # fetch main catalog.json from GitHub
jokod sync ./catalog.json                   # or sync from a local file
jokod sync --source https://example.com/catalog.json
```

Syncing replaces built-in providers/models, keeps custom providers/models you added, and updates catalog metadata (`catalog_version`, `catalog_source`, `catalog_synced_at`). A synced catalog newer than the embedded version is kept across restarts. A custom catalog must be valid JSON with `version` and at least one provider with `id`, `default_model`, and unique model ids.

Project notes are loaded from `AGENTS.md` in the directory where you launch `jokod`, capped at 4,000 characters. When no `AGENTS.md` exists, jokod uses a built-in harness note explaining tools, approvals, and plan/build modes. Set `default_agents_md` in `config.json` to replace that fallback with your own global instructions.

### Debug logging

Enable structured debug logs with `--debug`/`--verbose`, `JOKOD_DEBUG=1`, or `"debug": true` in `config.json`. Headless runs write JSON lines to stderr by default; the TUI writes to `~/.jokod/jokod.log` so the screen stays clean. Override the destination with `--log-file <path|stderr|off>`, `JOKOD_LOG_FILE`, `JOKOD_LOG`, or `"log_file"` in `config.json`.

Events cover provider/model request metadata and payload previews, request latency, token usage and estimated cost, provider errors, tool name/target/duration/exit status, budget stops, compaction steps, and session saves. API keys are redacted and long strings are truncated by default.


### Permissions

Build mode allows `write`, `edit`, `apply_patch`, and `bash` by default; Plan mode refuses `write`/`edit`/`apply_patch` and asks before `bash`. Rules live under `permissions` in `config.json` and use `tool` or `tool:target` keys, where the target is the bash command or joined file paths. Add an explicit `ask` or `deny` rule to restore prompts or block a tool in Build mode:

```json
{
  "permissions": {
    "bash:git status": "allow",
    "bash": "ask",
    "write": "deny"
  }
}
```

- Actions are `allow`, `ask`, or `deny`; explicit rules override mode defaults.
- In the TUI, the approval prompt shows selectable choices: `Allow once`, `Always allow`, and `Deny`. `Always allow` saves an `allow` rule for that exact tool/target.
- Headless `jokod run` shows numbered choices (`1` allow once, `2` always allow, `3` deny) when approval is needed. `--auto` approves remaining asks, while explicit `deny` rules still block.
- `--allow` and `--deny` override rules for one run without saving. Use `jokod permissions` to inspect saved rules or `jokod permissions allow|deny|ask <tool[:target]>` to change them. Exact `tool:target` rules take precedence over tool rules, and `*` is the global fallback.

### Checkpoints, undo, and bash safety

Before each model turn that may change files, jokod snapshots the project tree into `~/.jokod/checkpoints/<project-hash>/` (keeping the newest 20 checkpoints). Snapshots include regular files and directories, skipping `.git`, `.jokod`, `vendor`, `node_modules`, and symlinks. `/undo` in the TUI or `jokod undo` restores the latest snapshot, removes files created after it, and consumes that checkpoint so another undo walks back to the previous turn. Checkpoints are not a substitute for git history or backups and do not capture changes made outside the project root.

Bash is **not sandboxed**: commands run as `/bin/bash -c` in the project root with your user's OS permissions and can read or modify files anywhere that user can, access the network, and start background processes. File tools (`read`, `write`, `edit`, `apply_patch`, `grep`, `glob`, `ls`) are confined to the project root with `os.Root`; bash escapes those boundaries. Dangerous-command guardrails are pattern-based best-effort prompts, not a security boundary; run untrusted code in a container or VM.

- Built-in dangerous patterns cover recursive/forced `rm`, force-pushing or hard-resetting git, `git clean -f`, `chmod 777`, `dd if=`, `mkfs`, and piping `curl`/`wget` to a shell.
- Configure `dangerous_bash_action` as `ask` (default), `deny`, or `off`, and optionally `dangerous_bash_patterns` with your own regex list (non-empty replaces the built-ins). Invalid patterns fail config resolution with a clear error.
- Precedence is: per-run `--allow`/`--deny` overrides, then saved `permissions` rules, then dangerous-command guardrails, then mode defaults. An explicit `allow` rule or `--allow` lets a dangerous command run without the guardrail; explicit `deny` or `ask` always wins over the guardrail.

### API keys, env fallbacks and CLI overrides

Set a provider's key with `providers.<name>.api_key` in `config.json`; no environment variables are required when config is complete. Environment variables are only fallbacks when the matching config value is empty:

```bash
# Fallbacks when config.json has no key / base URL / variant
OPENAI_API_KEY=sk-...
JOKOD_BASE_URL=https://api.openai.com/v1 VARIANT=high jokod

# One-off overrides (not saved to config.json)
jokod --provider deepseek --model deepseek-v4-pro --variant high --base-url https://api.deepseek.com/v1

# Provider retry/timeout tuning (fallbacks when config.json is unset)
JOKOD_REQUEST_TIMEOUT=2m JOKOD_TURN_TIMEOUT=10m JOKOD_MAX_RETRIES=3 jokod run "fix tests"
JOKOD_BASH_TIMEOUT=5m jokod run "run the slow build"

# Limits and budgets (CLI flags override env/config/catalog)
CONTEXT=64000 JOKOD_OUTPUT_LIMIT=8192 jokod
JOKOD_TOKEN_BUDGET=100000 JOKOD_COST_BUDGET=1.50 jokod run "fix tests"
jokod run --context-limit 64000 --output-limit 4096 --token-budget 50000 --cost-budget 1 "fix tests"
```

- API keys: `providers.<name>.api_key` first, then the provider's `api_key_env` variable; Google also falls back to `GOOGLE_API_KEY`.
- Provider, model, variant and base URL come from `config.json` first. `PROVIDER`, `MODEL`, `VARIANT`/`EFFORT`, `JOKOD_BASE_URL`, and `OPENAI_BASE_URL` (for `openai`) are fallbacks only.
- Retry and timeout settings come from `request_timeout`, `turn_timeout`, `bash_timeout`, and `max_retries` in `config.json`, with `JOKOD_REQUEST_TIMEOUT`, `JOKOD_TURN_TIMEOUT`, `JOKOD_BASH_TIMEOUT`, and `JOKOD_MAX_RETRIES` as fallbacks; defaults are 2m per request, 10m per turn, 2m per bash command, and 3 retries. `--bash-timeout` and a bash call's `timeout_seconds` override the bash timeout.
- Compaction and turn limits come from `compaction_threshold`/`max_turns` in `config.json`, then `JOKOD_COMPACTION_THRESHOLD`/`JOKOD_MAX_TURNS`, then `--compact-threshold`/`--max-turns` (CLI wins); defaults are 70% and 25 turns.
- Context and output limits come from the active catalog model first, then `context_limit`/`output_limit` in `config.json`, then `CONTEXT`/`JOKOD_OUTPUT_LIMIT`, then `--context-limit`/`--output-limit` (CLI wins). The active model's catalog pricing (`cost_input`, `cost_output`, `cost_cache_read`, `cost_cache_write`, in USD per million tokens) drives per-turn/session cost estimates; cache prices fall back to input pricing when absent.
- Budgets come from `token_budget`/`cost_budget` in `config.json`, with `JOKOD_TOKEN_BUDGET`/`JOKOD_COST_BUDGET` fallbacks, and `--token-budget`/`--cost-budget` overrides. A budget stop ends the run/session with a clear error and skips remaining tool calls.
- `--provider`, `--model`, `--variant`, `--base-url`, `--bash-timeout`, `--context-limit`, `--output-limit`, `--token-budget`, and `--cost-budget` override config for the current run and are never saved.
- Long-running commands can use the bash tool with `action: "start"` (returns a job id such as `job-1`), then `action: "poll"` with `job_id` for status and new output, `action: "kill"` to terminate the process group, and `action: "list"` to see all jobs. Background jobs are stopped when jokod exits; use captured output polling instead of interactive processes.
- Use `/provider <name>` inside the TUI to switch providers; the choice is saved to `config.json`.
- Use `/models` to open the model picker. Type to search by catalog display name, model ID, or provider; `Up`/`Down` navigate, `Enter` selects (updates provider, model and variant), `Ctrl+F` favorites/unfavorites, `Ctrl+V` opens the variant picker, and `Esc` closes. Favorites are pinned at the top and saved in `config.json`.
- If the selected provider has no API key, jokod prompts for it and saves it to `providers.<name>.api_key` in `config.json`.
- `/variant` opens the reasoning variant picker; `/variant <name>` sets a variant directly (`/variant default` clears it).

### Built-in providers

| Provider | Env var | Base URL | Default model |
|----------|---------|----------|---------------|
| `openai` | `OPENAI_API_KEY` | `https://api.openai.com/v1` | `gpt-6.3-astra` |
| `claude` | `ANTHROPIC_API_KEY` | `https://api.anthropic.com/v1` | `claude-sonnet-5-5` |
| `google` | `GEMINI_API_KEY` | `https://generativelanguage.googleapis.com/v1beta/openai` | `gemini-4-neon` |
| `deepseek` | `DEEPSEEK_API_KEY` | `https://api.deepseek.com/v1` | `deepseek-flash` |
| `opencode` | `OPENCODE_API_KEY` | `https://opencode.ai/inference/openai/v1` | `deepseek-v4.1-flash-free` |
| `nvidia` | `NVIDIA_API_KEY` | `https://integrate.api.nvidia.com/v1` | `qwen/qwen4-35b-a3b` |
| `openrouter` | `OPENROUTER_API_KEY` | `https://openrouter.ai/api/v1` | `deepseek/deepseek-v4.1-flash-1214` |
| `groq` | `GROQ_API_KEY` | `https://api.groq.com/openai/v1` | `qwen/qwen3.8-27b` |
| `mistral` | `MISTRAL_API_KEY` | `https://api.mistral.ai/v1` | `mistral-large-latest` |
| `xai` | `XAI_API_KEY` | `https://api.x.ai/v1` | `grok-4.7` |

Run `jokod models` to see the full catalog, or `jokod models <provider>` for one provider.

### MCP servers

MCP is off by default: the `mcp` tool is only exposed to the model when `mcp_servers` has at least one entry in `~/.jokod/config.json` (server definitions are never read from project files).

Add a server from the CLI (flags go before `<name>`; everything after `<command>` is passed to the server verbatim):

```bash
jokod mcp add --env DEBUG=0 --allowed-tools read_file,list_directory --safe-tools read_file \
  filesystem npx -y @modelcontextprotocol/server-filesystem /tmp
jokod mcp list
jokod mcp remove filesystem
```

The same setup is available inside the TUI: `/mcp add ...` saves and reloads the server live, `/mcp remove <name>` removes it, and `/mcp` opens a picker of configured servers (`Enter` shows details, `Ctrl+D` removes with confirmation). Each server can restrict callable tools with `allowed_tools`, mark read-only tools with `safe_tools`, and receive extra environment variables:

```json
{
  "mcp_servers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "env": {"DEBUG": "0"},
      "allowed_tools": ["read_file", "list_directory"],
      "safe_tools": ["read_file"]
    }
  }
}
```

The model uses a single `mcp` tool, so full schemas load only on demand:

- `{"action":"list"}` lists configured server names; adding `"server":"filesystem"` lists that server's tools.
- `{"action":"describe","server":"filesystem","tool":"read_file"}` returns one tool's schema.
- `{"action":"call","server":"filesystem","tool":"read_file","args":"{\"path\":\"/tmp/file.txt\"}"}` invokes the tool. `args` accepts either a JSON object string or an inline JSON object.
- Servers start lazily on the first list/describe/call; jokod owns the sessions and terminates/reaps subprocesses when the TUI or headless run exits.
- When `allowed_tools` is non-empty, calls to unlisted tools fail before any approval prompt. `safe_tools` skip approval and are allowed in Plan mode; other calls in Plan mode are refused (`not marked safe`).
- Unsafe calls in Build mode use the normal selectable permission prompt (`Allow once`, `Always allow`, `Deny`; numbered choices in headless runs). `Always allow` saves `mcp:<server>:<tool>` in `permissions` (for example `mcp:filesystem:read_file`); CLI `--allow`/`--deny` and saved rules (`mcp`, `mcp:<server>`, `mcp:<server>:<tool>`) take precedence over defaults.
- MCP results pass through the same output filter as bash output (ANSI stripping, repeat collapsing, 8K cap with raw output saved under `.jokod/out/`).
- There is no separate `/mcp-approve` command: approvals and persistent allow rules flow through the standard permission system.

On first run, jokod automatically migrates the previous SQLite config tables (`providers`, `models`, `prefs`, `mcp_servers`) and `~/.jokod/.env` keys into `config.json`, then drops the old tables and renames the env file to `.env.migrated`. Legacy MCP-only `config.json` files are imported and backed up as `config.json.migrated`.

## Development

```bash
go vet ./...
go test ./...
go build -o jokod .
jokod --help
```

CI builds static binaries for Linux, macOS, and Windows (`amd64`/`arm64`, with Windows on `amd64`) and uploads each as an artifact. Pushing a `v*` tag creates a GitHub release with all binaries, `checksums.txt`, and generated release notes. Builds embed the version from `git describe` via `-X github.com/josuebrunel/jokod/internal/cli.Version` and show it in `jokod --help`.

## Architecture

The codebase follows a clean (onion) architecture: the root holds only the thin
entry point, and dependencies point inward from presentation to application to
domain. Each layer lives under `internal/` and is testable on its own:

```
.
├── main.go                    # Entry point: os.Exit(cli.Main(...))
└── internal/
    ├── domain/                # Innermost layer: entities, value objects, pure rules (no I/O layers)
    │                          #   Message/ToolCall, Session/SessionSummary/SearchResult,
    │                          #   Provider/Config/RuntimeConfig, pricing & budgets, bash guard,
    │                          #   catalog/catalog parsing, MCP config types
    ├── app/                   # Application layer: use cases and agent loop
    │                          #   Agent (streaming, retries, tools, compaction, steering),
    │                          #   tool schemas/execution (files, nav, patch, bash, web, MCP),
    │                          #   checkpoints, session save/restore helpers, MCP setup parsing
    ├── infra/                 # Adapters implementing persistence and external systems
    │   ├── store/             # SQLite sessions/messages/FTS5 + catalog + config.json + permissions
    │   └── mcp/               # MCP manager over the official Go SDK (lazy server sessions/cleanup)
    ├── ui/                    # Presentation: Bubble Tea TUI model, commands, pickers, markdown, theme
    ├── cli/                   # Presentation/composition root: args, help, commands, TUI/headless runners,
    │                          #   logging setup, NDJSON events
    ├── appdir/                # ~/.jokod path resolution
    ├── format/                # Shared display formatting helpers (Clean, Short, Kilo, Pct)
    ├── clipboard/             # System clipboard read/write adapter
    ├── diff/                  # Diff generation and syntax-highlighted rendering
    ├── output/                # Shell output filtering and truncation
    ├── permissions/           # Permission rule normalization and precedence
    ├── project/               # AGENTS.md project notes loading
    ├── reasoning/             # Inline <thought> stream parser
    ├── trace/                 # Structured, redacted JSON-line debug logger
    └── testutil/              # Shared test fakes and fixtures (fake provider, temp store, SSE builders)
```

Layer boundaries:

- `domain` imports only `std` + `format`; it has no storage, UI, or process dependencies.
- `app` depends on `domain` and defines narrow ports (`Store`, `MCPClient`, `SessionSaver`) that `infra` adapters satisfy.
- `infra/store` and `infra/mcp` implement those ports; they never import `app`, `ui`, or `cli`.
- `ui` depends on `app` and `domain` plus a small `Store` port implemented by `infra/store`.
- `cli` is the composition root that wires concrete stores, the MCP manager, the agent, and the TUI/headless runners.

## License

MIT
