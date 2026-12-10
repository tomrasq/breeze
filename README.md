# Breeze

A small, plain terminal harness for chatting with models through OpenAI-compatible APIs.
It has no TUI, animation, or framework dependencies. The first configured provider is NVIDIA.

Interactive input uses normal terminal line editing: cursor movement, backspace/delete,
word navigation, command history (including Ctrl-R search), and tab completion.

## Why Go

Go gives one static binary, fast startup, straightforward HTTP/SSE support in the standard
library, and less setup than Ruby or C++. The only external dependency is
`github.com/chzyer/readline` for terminal line editing.

## Build

```bash
go build -o breeze .
```

## Configure the NVIDIA key

Breeze loads `.env` from the current directory automatically. Variables already exported
in your shell take precedence, and `BREEZE_ENV_FILE` can point to a different env file.
A `.env` from the config file's directory is loaded too.

```dotenv
NVIDIA_API_KEY=nvapi-...
```

You can also export the key directly:

```bash
export NVIDIA_API_KEY="nvapi-..."
```

The key is read from `NVIDIA_API_KEY` and is never printed by Breeze. `/info` only reports
whether the variable is set. It can also be placed directly in `breeze.json` under the
provider as `"api_key"`, though the environment variable is preferable.

## Run

Interactive chat:

```bash
./breeze
```

Web UI (local):

```bash
./breeze serve
# or: ./breeze serve --addr 127.0.0.1:7331
```

One-shot prompt:

```bash
./breeze -p "Explain goroutines in two sentences"
echo "What is SSE?" | ./breeze -p -
```

List configured aliases and live provider models:

```bash
./breeze -models
./breeze -remote
./breeze -remote -filter nemotron
```

Use a different model or config:

```bash
./breeze -model kimi
./breeze -config /path/to/breeze.json
./breeze -no-stream -p "hello"
```

## Automatic model selection

The default alias is `auto`. At startup Breeze queries the provider's `/v1/models`,
tries `auto_model_preferences` first, skips embedding/safety/retrieval-style endpoints,
and picks a live chat model. The resolved model is shown in the startup banner.

The shipped NVIDIA config prefers Nemotron Super, then Nemotron Lightning. Use another
alias if you want a specific model:

```bash
./breeze -model lightning
```

## REPL commands

```text
/help             show help
/models           list configured model aliases
/model [alias]    show or switch the current model
/remote [filter]  list models from the current provider
/system [text]    show or set the system prompt (reset|clear)
/clear            clear the conversation
/compact          trim old messages from the conversation
/info             show current settings
/exit             quit
```

Enter submits the prompt. `Shift+Enter` or `Ctrl+J` continues on a new line
(shown with a `... ` continuation prompt) without sending until you press Enter.
`Esc Esc` clears the entire prompt, including all continuation lines. Ending a
line with `\` and pressing Enter also continues on the next line.

On classic xterm, `Shift+Enter` may send the same byte as Enter unless
`modifyOtherKeys` is enabled; `Ctrl+J` works without terminal configuration.
To make xterm send a distinct Shift+Enter sequence:

```bash
xterm -xrm 'XTerm*modifyOtherKeys: 2' -xrm 'XTerm*formatOtherKeys: 1'
```

Or add to `~/.Xresources`:

```text
XTerm*modifyOtherKeys: 2
XTerm*formatOtherKeys: 1
```

Tab completion works for command names, model aliases (`/model <Tab>`), and the
`/system` subcommands. History uses the usual Up/Down keys and Ctrl-R search, and is
stored in `~/.config/breeze/history` when the config directory is writable.

## Configuration

`breeze.json` is loaded from the current directory by default. Breeze also checks
`$BREEZE_CONFIG`, then the user config directory
(`~/.config/breeze/config.json` on Linux), and `-config` overrides all of them.

Providers use the OpenAI Chat Completions shape:

```json
{
  "providers": {
    "nvidia": {
      "type": "openai",
      "base_url": "https://integrate.api.nvidia.com/v1",
      "api_key_env": "NVIDIA_API_KEY"
    }
  }
}
```

An alias with `"model": "auto"` triggers discovery:

```json
{
  "default_model": "auto",
  "auto_model_preferences": [
    "nvidia/nemotron-3.5-super-vl-120b-a12b"
  ],
  "models": {
    "auto": {
      "provider": "nvidia",
      "model": "auto",
      "max_tokens": 8192
    }
  }
}
```

Other models are ordinary aliases on top of a provider:

```json
{
  "models": {
    "lightning": {
      "provider": "nvidia",
      "model": "nvidia/nemotron-3.5-lightning-30b-a3b",
      "temperature": 0.6,
      "max_tokens": 4096
    }
  }
}
```

Optional model fields: `temperature`, `top_p`, `max_tokens`, and `extra_body`
(any provider-specific request fields).

Optional provider fields: `api_key`, `headers`, `chat_path`, `models_path`.
Paths let you point at non-standard OpenAI-compatible endpoints.

### Adding another provider

Any OpenAI-compatible endpoint works. For example, local Ollama:

```json
{
  "providers": {
    "ollama": {
      "type": "openai",
      "base_url": "http://localhost:11434/v1"
    }
  },
  "models": {
    "local": {
      "provider": "ollama",
      "model": "qwen3:8b"
    }
  }
}
```

No key is required when `api_key_env` is omitted.

## File tools

Breeze can give the model access to files in the current workspace. When
enabled, the model can call built-in tools to:

- `read_file` — read a text file (with line numbers, optional offset/limit)
- `list_files` — list files in the workspace (optional glob filter)
- `search_files` — search for text across files
- `write_file` — create or overwrite a UTF-8 text file in the workspace
- `web_fetch` — fetch a public `http/https` URL and return readable text (disabled by default; enable with `tools.web_enabled`)

Tool access is confined to the workspace root (defaults to the current directory),
blocks common sensitive files (`.env`, keys), and truncates large results.

### Write tool safety

`write_file` is gated behind the following checks before anything is written:

1. **Git repository required** — the workspace must contain a `.git` directory, so every write is tracked and revertable.
2. **Workspace confinement** — paths are resolved relative to the workspace and cannot escape it.
3. **Ignore list** — files matching `tools.ignore` (defaults to `.git/**`, `.env`, `.*key`, etc.) cannot be written.
4. **Safe folders** — when `tools.safe_folders` is configured, writes are further restricted to those directories (absolute paths, or relative to the workspace). Use this to keep tools out of the root filesystem and your home folder, e.g. limit writes to `~/dev`.

Configure in `breeze.json`:

```json
{
  "tools": {
    "enabled": true,
    "web_enabled": false,
    "workspace": ".",
    "safe_folders": ["/home/tomrasq/dev"],
    "max_rounds": 12,
    "max_result_bytes": 32768,
    "ignore": [".git/**", ".env", ".env.*", "*.pem", "*.key"]
  }
}
```

Set `"enabled": false` to disable tool calls. Set `"web_enabled": true` to allow the `web_fetch` tool (it blocks localhost/private-network addresses, limits redirects/size, and only supports `http/https`).

## Web UI

`breeze serve` starts a small local web interface (bound to `127.0.0.1` by default).
It uses the same config, providers, models, and read-only tools as the CLI.

```bash
./breeze serve
# or
./breeze serve --addr 127.0.0.1:7331
```

- Backend: Go HTTP server + SSE streaming (`server.go`)
- Frontend: vanilla JS + Tailwind CSS (`assets/` source, `public/` built, `views/` templates)
- Assets are embedded into the binary with `go:embed`
- Sessions persist under `~/.config/breeze/sessions/`

### Frontend assets (Tailwind, no Node)

Source files live in `assets/` and compiled files are served from `public/` (same names):

- `assets/css/style.css` -> `public/style.css`
- `assets/js/main.js` -> `public/main.js`

Build once (uses the standalone Tailwind CLI in `bin/tailwindcss`):

```bash
./bin/tailwindcss -i ./assets/css/style.css -o ./public/style.css --minify
cp ./assets/js/main.js ./public/main.js
```

Dev mode (serves files from disk, auto-starts Tailwind watch when `bin/tailwindcss` is present, and live-reloads the browser):

```bash
./breeze serve --dev
```

## Current scope

Breeze is intentionally small: streaming chat, model aliases, provider config,
system prompts, conversation state, read-only workspace file tools, and a
minimal local web UI. File editing and shell execution are not implemented yet.
