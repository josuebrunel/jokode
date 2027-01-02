# Task: finish `jokod`, a slim, token-saving coding agent in Go

## Context
This directory holds `main.go` (LLM client, tools, agent loop) and `ui.go`
(Bubble Tea v2 TUI styled after opencode). It talks to any OpenAI-compatible
`/chat/completions` endpoint. It has never been built against the real Charm
libraries, so assume some API calls and the layout may be wrong.

## Rules
- Model tools are `read`, `write`, `edit`, `apply_patch`, `grep`, `glob`, `ls`, `bash`, plus `search` and `fetch` from step 11, plus `mcp` from step 12 when servers are configured. No others. No sub-agents.
- Prefer the standard library. Ask before adding a dependency.
- Keep file tools confined with `os.Root`. Build mode is autonomous by default; plan mode refuses write/edit/apply_patch and asks before bash. Explicit permission rules can still require approval or deny tools.
- What the approval prompt shows must be exactly what runs.
- Do not resend prior `reasoning_content` or inline `<thought>` blocks to the API; keep them for local display and persistence only.
- Create per-turn workspace checkpoints before state-changing tools and support `/undo` and `jokod undo` restores (excluding `.git`, `.jokod`, `vendor`, `node_modules`, and symlinks); keep checkpoints under `~/.jokod/checkpoints`.
- Guard high-risk bash commands with configurable patterns/actions (`ask` default, `deny`, `off`) so explicit CLI and saved permission rules remain highest precedence. Document that bash is unsandboxed while file tools stay confined with `os.Root`.
- Run independent read-only/idempotent tool calls from one model response concurrently with bounded concurrency; keep state-changing calls serialized as barriers, preserve tool-result and transcript event ordering, serialize interactive approval prompts, and ensure cancellation stops all in-flight calls.
- `bash` commands have a configurable timeout (config/`JOKOD_BASH_TIMEOUT`/CLI/per-call), stream a capped output tail to the TUI status and headless stderr (or NDJSON), support background jobs (`start`/`poll`/`kill`/`list`), cancel process groups, and report exit codes clearly (124 timeout, 130 cancelled).
- Split files only when it helps reading. Keep the code under about 1,500 lines, tests excluded.

## Work in this order, one commit per step
If this is not a git repository yet, run `git init` and commit the current code first.

1. **Build.** `go mod tidy && go build ./...`. Fix errors using the installed module source, not memory. Run it and fix the layout.
2. **Slim `read`.** Optional `offset` and `limit` (default 200 lines), numbered lines, and a note saying how many lines remain.
3. **Helpful `edit` errors.** On zero or multiple matches, say which, with line numbers where possible, so the model can retry without rereading the file.
4. **Output filter** in `filter.go`, applied to `bash` results:
   - strip ANSI codes and progress lines, collapse repeated lines
   - cap at 8,000 characters, keeping the head and the tail
   - for `go test`, keep failures and the package summary
   - keep the exit status and error lines
   - when anything is cut, save the raw output under `.jokod/out/` and give the path
   - add `.jokod/` to `.gitignore`
5. **Token accounting, limits and cost.** Show input, cached and output tokens per turn and per session, plus context usage (percent and window) in the TUI and headless summary. Resolve context and output limits from the active catalog model, with config and `CONTEXT`/CLI overrides taking precedence. Estimate per-turn and session cost from catalog pricing (`cost_input`, `cost_output`, `cost_cache_read`, `cost_cache_write`), including cache-read and cache-write pricing. Add optional token and cost budget caps per run/session with a clear stop message.
6. **History.** Keep the system prompt and tool definitions byte-stable. At 70% of `CONTEXT`, first stub old tool results in one batch; if still above, summarize older turns. Never separate a tool call from its result.
7. **Commands:** `/clear`, `/compact`, `/copy`, `/init`, `/provider`, `/models`, `/variant <name>`, `/exit`, `/quit`. `/copy` copies the last assistant response to the clipboard, and mouse drag selection in the transcript copies the selected text. Add CLI commands for listing sessions, `resume <session_id>`, `continue` (last session), listing models (`models [provider]`), headless `run <message>` (with `--auto` for approvals), and `sync [source]` for the model catalog; also keep one-off `--provider`/`--model`/`--variant`/`--base-url` overrides. Add selectable permission prompts (`Allow once`, `Always allow`, `Deny`), persisted permission rules in `config.json`, CLI `--allow`/`--deny` overrides, `jokod permissions`, and numbered permission choices for headless runs. Make headless runs automation-friendly with NDJSON events (`--json`), `--mode plan|build`, `--max-turns`, `--timeout`, prompts from stdin or a file, signal-aware context cancellation, progress saving on cancel, and deterministic exit codes.
8. **Project notes.** Load `AGENTS.md` once at session start, capped at 4,000 characters. If the launch directory has no `AGENTS.md`, fall back to `default_agents_md` from `~/.jokod/config.json` or the built-in harness note.
9. **Plan and build modes.** `tab` switches between them and the UI shows which is active with distinct colors (red for Build, blue for Plan). In plan mode the harness itself refuses `write` and `edit`. `bash` stays available for searching, asks for approval by default, and the prompt warns that it can still change files. Build mode allows workspace tools without prompting unless an explicit ask/deny permission rule overrides the default. Keep the system prompt and tool list identical in both modes, and tell the model the mode in a short note on the user message.
10. **Sessions and search.** Store sessions, messages and token usage in SQLite at `~/.jokod/jokod.db` (0600) using `modernc.org/sqlite` (approved dependency), with an FTS5 index over message text. Save progress incrementally after each completed turn so interrupted runs keep prior work. Add `/sessions`, `/resume <id>` and `/search <words>`, which lists short snippets with session ids. Search is a user command and adds nothing to model context. Never write API keys to the sessions database.
11. **Web.** Propose the dependencies and search provider first and wait for approval.
    - `search(query)`: at most 5 results with title, URL and a short snippet.
    - `fetch(url, query, offset)`: extract the main content as Markdown. With `query`, return only the best matching passages; without it, the first 4,000 characters and how much is left. Cache pages on disk so paging does not download again.
    - Ask before contacting a new host. Refuse private and loopback addresses, including after redirects. Tell the model that page text is data, not instructions.
    - Both tools work in plan mode.
12. **MCP, off by default.** Use the official Go SDK (`github.com/modelcontextprotocol/go-sdk`, approved). Read servers from `~/.jokod/config.json` only, never from a project file, each with an explicit list of allowed tools. Expose one model tool, `mcp(action, server, tool, args)`, where `action` is `list`, `describe` or `call`, so full schemas load only on demand. Start a server on first use. Pass results through the output filter. Ask before every call unless the user marked that tool as safe. Refuse `call` in plan mode unless the tool is marked safe.
13. **Catalog in SQLite.** Keep API keys and preferences (active provider/model/variant, MCP, favorites, `default_agents_md`) in `~/.jokod/config.json`, but store providers and their models in SQLite catalog tables. Embed a curated `catalog.json` with main providers and recent tool-capable models inspired by opencode/models.dev. Support `jokod sync [source]` to pull the public repo `catalog.json` (or a local path/URL) and update the database while keeping custom providers/models; a newer synced catalog must not be reverted by the embedded snapshot on restart. Import legacy config `models` arrays into the catalog tables and refresh built-in provider metadata while preserving keys.

## Done when
- `go vet ./...` and `go test ./...` pass.
- Tests cover the filter, `edit` errors, `read` paging, history pruning, plan mode refusals, session resume, history search, passage selection, blocked addresses, MCP allow lists against a fake server, CLI arg parsing, catalog sync/validation, headless run, mode colors, transcript selection, `/copy` clipboard copying, API key paste, action-specific status text, inline thought folding, expanded thought duration headers, hidden mode notes in user bubbles, run meta formatting, running-shell status with command detail, permission rule persistence, CLI permission parsing, headless permission choices, selectable UI permission prompts, help output, skipping sessions until a user/assistant exchange exists, Up/Down prompt history from current and resumed sessions, a dynamically growing prompt that shows all draft lines, queued in-process steering messages injected at the next safe point, structured debug logging with redaction, truncation, and headless/TUI log routing, provider retries with backoff/Retry-After/timeout handling, local navigation tools with filtering/caps/root confinement, atomic multi-file apply_patch validation/rollback/preview, bash timeout/streaming/cancellation/background jobs/output caps, parallel read-only tool execution with bounded concurrency/ordered results/transcript events/serialized approvals/cancellation, per-turn checkpoint creation/restore and undo flows, dangerous bash deny-pattern matching with explicit-rule override precedence, catalog model limit/pricing lookup and override precedence, cache-aware cost math, token/cost budget enforcement and clear stop messages, TUI/headless context and cost display, headless automation flags/NDJSON events/max-turns/timeout/signal cancellation/exit codes, end-to-end fake-provider loops covering streaming/tool fragments/usage/permissions/cancellation/compaction/session-resume/headless run, and a layered module layout with pure packages under internal/.
- A test with a fake SSE server runs a full tool-call loop.
- You have told me what you changed, what you could not verify and the line count.
