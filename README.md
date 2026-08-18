# Herdr Telegram Notifier

A lightweight [Herdr](https://github.com/herdrapp/herdr) local plugin that sends Telegram notifications when an OpenCode agent changes state.

The plugin is implemented in Go and is designed to run as a Herdr local workflow plugin on macOS.

## Features

- Detects OpenCode agent status changes through Herdr events.
- Sends Telegram notifications when an OpenCode agent finishes.
- Sends Telegram notifications when an OpenCode agent becomes blocked.
- Reports:
  - Project
  - Workspace
  - Agent
  - Execution duration
  - Latest assistant response
- Retrieves the latest OpenCode response without exposing MCP, tool calls, reasoning, context or other UI metadata.
- Resolves the OpenCode session using the Herdr pane working directory.
- Selects the most recently updated OpenCode session for that directory.
- Uses `opencode export` to retrieve the session contents.
- Writes `opencode export` output to a temporary file to avoid stdout pipe truncation issues.
- Uses Herdr's plugin state directory for lightweight pane state tracking.
- Uses Telegram's HTML parse mode for reliable message formatting.

## Architecture

The plugin is intentionally simple:

```text
OpenCode
    │
    │ agent status change
    ▼
Herdr
    │
    │ pane.agent_status_changed
    ▼
herdr-telegram
    │
    ├── HERDR_PLUGIN_CONTEXT_JSON
    │       │
    │       └── focused_pane_cwd
    │
    ├── opencode session list
    │       │
    │       └── latest session for cwd
    │
    ├── opencode export
    │       │
    │       └── temporary JSON file
    │
    ├── last assistant text
    │
    ▼
Telegram Bot API
    │
    ▼
iPhone / Telegram
```

## Requirements

- macOS
- [Herdr](https://github.com/herdrapp/herdr) 0.8.0 or newer
- [OpenCode](https://opencode.ai/)
- Go 1.22+ recommended
- A Telegram bot
- A Telegram chat ID

The plugin currently targets macOS because it relies on the local Herdr plugin environment and the local OpenCode CLI.

## Installation

Clone the repository into a local directory used for Herdr plugins:

```bash
git clone <YOUR_REPOSITORY_URL> ~/.local/bin/herdr-telegram
cd ~/.local/bin/herdr-telegram
```

Build the plugin:

```bash
go build -o herdr-telegram .
```

Make sure the executable is available:

```bash
chmod +x herdr-telegram
```

Link it into Herdr:

```bash
herdr plugin link ~/.local/bin/herdr-telegram
```

Then verify:

```bash
herdr plugin list
```

You should see something similar to:

```text
local.telegram-notifier (Telegram Notifier) enabled
```

## Configuration

Herdr provides the plugin configuration directory through:

```text
HERDR_PLUGIN_CONFIG_DIR
```

Create:

```text
~/.config/herdr/plugins/config/local.telegram-notifier/telegram.json
```

Example:

```json
{
  "telegram_token": "YOUR_TELEGRAM_BOT_TOKEN",
  "telegram_chat_id": "YOUR_TELEGRAM_CHAT_ID",
  "include_last_message": true,
  "max_message_length": 1800,
  "session_search_limit": 100
}
```

Protect the configuration file:

```bash
chmod 600 \
  ~/.config/herdr/plugins/config/local.telegram-notifier/telegram.json
```

### Configuration options

| Option | Description | Default |
|---|---|---:|
| `telegram_token` | Telegram Bot API token | required |
| `telegram_chat_id` | Destination Telegram chat | required |
| `include_last_message` | Include the latest OpenCode assistant response | `true` |
| `max_message_length` | Maximum response length sent to Telegram | `1800` |
| `session_search_limit` | Number of OpenCode sessions inspected | `100` |

## Telegram Bot

Create a Telegram bot using BotFather and obtain its bot token.

The token should never be committed to Git.

Do not put real credentials in:

- `README.md`
- `herdr-plugin.toml`
- source code
- shell scripts
- Git history

The recommended approach is to keep the credentials in the local `telegram.json` configuration file and add that file to `.gitignore`.

Example:

```gitignore
telegram.json
```

If the configuration directory is outside the repository, no additional ignore rule is necessary.

## Herdr Plugin Manifest

The repository expects a Herdr plugin manifest similar to:

```toml
id = "local.telegram-notifier"
name = "Telegram Notifier"
version = "0.1.0"
description = "Send Herdr agent status changes to Telegram"
min_herdr_version = "0.8.0"
platforms = ["macos"]

[[events]]
on = "pane.agent_status_changed"
command = ["./herdr-telegram"]
```

The exact manifest syntax should match the Herdr version being used.

## How session resolution works

The plugin does not try to obtain an OpenCode session ID from Herdr's native agent information.

Instead, it uses:

```text
HERDR_PLUGIN_CONTEXT_JSON
```

and specifically:

```json
{
  "focused_pane_cwd": "/path/to/project"
}
```

It then executes:

```bash
cd /path/to/project
opencode session list -n 100 --format json
```

The returned sessions are filtered using an exact directory match:

```text
session.directory == focused_pane_cwd
```

Among those sessions, the one with the highest `updated` timestamp is selected.

For example:

```text
ses_ff09fecbeffen7Q3lRKMHwedTj
Greeting exchange
/Users/gonzalo/desarrollo/opencode-projects/hello
```

This avoids relying on:

- session titles
- pane titles
- OpenCode native agent session IDs
- global session ordering

## Retrieving the latest response

Once the session is identified, the plugin executes:

```bash
opencode export <session-id>
```

The output is written directly to a temporary file rather than being captured through a stdout pipe.

This is intentional.

Capturing a large `opencode export` directly through a Go stdout pipe can result in truncated output. A truncated JSON document produces errors such as:

```text
unexpected end of JSON input
```

The plugin therefore uses:

```text
OpenCode
    │
    └── stdout → temporary file
                       │
                       ▼
                  os.ReadFile()
                       │
                       ▼
                  json.Unmarshal()
```

After parsing the export, the plugin searches the messages backwards and selects the last:

```text
role == "assistant"
```

It then extracts only:

```text
parts[].type == "text"
```

This intentionally excludes OpenCode internal information such as:

- MCP activity
- tool calls
- tool results
- reasoning
- model information
- context statistics
- token usage
- UI metadata

The resulting text is what gets sent as `Latest response`.

## Notification format

A successful execution produces a notification similar to:

```text
✅ OpenCode finished

Project: hello
Workspace: Uno
Agent: opencode
Duration: 54s

Latest response:

The agent's latest assistant response...
```

A blocked agent produces:

```text
⚠️ OpenCode needs your attention

Project: hello
Workspace: Uno
Agent: opencode
Duration: ...

Latest response:

The agent's latest assistant response...
```

## State tracking

Herdr exposes:

```text
HERDR_PLUGIN_STATE_DIR
```

The plugin stores a small JSON state file there:

```text
$HERDR_PLUGIN_STATE_DIR/state.json
```

The state is used to track pane status and execution start time.

This allows the plugin to calculate:

```text
working → done
```

duration.

The state directory is created with restrictive permissions.

## Development

Format:

```bash
gofmt -w main.go
```

Build:

```bash
go build -o herdr-telegram .
```

Run:

```bash
./herdr-telegram
```

The binary expects Herdr's plugin environment variables.

Useful variables include:

```text
HERDR_PLUGIN_EVENT_JSON
HERDR_PLUGIN_CONTEXT_JSON
HERDR_PLUGIN_CONFIG_DIR
HERDR_PLUGIN_STATE_DIR
HERDR_PLUGIN_ID
HERDR_PLUGIN_ROOT
HERDR_BIN_PATH
HERDR_SOCKET_PATH
```

## Manual testing

A plugin event can be simulated by setting the environment variables that Herdr normally provides.

Example:

```bash
export HERDR_PLUGIN_CONFIG_DIR="$HOME/.config/herdr/plugins/config/local.telegram-notifier"

export HERDR_PLUGIN_STATE_DIR="$HOME/.local/state/herdr/plugins/local.telegram-notifier"

export HERDR_PLUGIN_EVENT_JSON='{
  "event": "pane_agent_status_changed",
  "data": {
    "type": "pane_agent_status_changed",
    "pane_id": "w1:p2",
    "workspace_id": "w1",
    "agent_status": "done",
    "agent": "opencode"
  }
}'

export HERDR_PLUGIN_CONTEXT_JSON='{
  "workspace_id": "w1",
  "workspace_label": "Uno",
  "workspace_cwd": "/Users/gonzalo/desarrollo/opencode-projects/hello",
  "tab_id": "w1:t2",
  "tab_label": "hello",
  "focused_pane_id": "w1:p2",
  "focused_pane_cwd": "/Users/gonzalo/desarrollo/opencode-projects/hello",
  "focused_pane_agent": "opencode",
  "focused_pane_status": "done"
}'

./herdr-telegram
```

The plugin writes diagnostic information to `stderr`.

## Inspecting Herdr plugin logs

Herdr provides plugin execution logs:

```bash
herdr plugin log list \
  --plugin local.telegram-notifier \
  --limit 20
```

A successful execution should report:

```text
status: succeeded
exit_code: 0
```

Diagnostic output can include information such as:

```text
herdr-telegram: resolved OpenCode session ses_...
herdr-telegram: OpenCode export returned ... bytes
```

## Troubleshooting

### No Telegram notification

Check the plugin logs:

```bash
herdr plugin log list \
  --plugin local.telegram-notifier \
  --limit 20
```

Verify:

```bash
herdr plugin list
```

The plugin should be:

```text
enabled
```

Also verify the configuration:

```bash
cat ~/.config/herdr/plugins/config/local.telegram-notifier/telegram.json
```

### No OpenCode session found

The plugin resolves sessions using the Herdr pane directory.

Check the directory manually:

```bash
opencode session list -n 100 --format json
```

The session should contain a matching:

```json
"directory": "/path/to/project"
```

The plugin uses an exact match.

### `unexpected end of JSON input`

This can indicate that `opencode export` produced truncated stdout.

The plugin avoids this by redirecting the command's stdout directly to a temporary file.

If the problem occurs again, inspect the plugin log:

```bash
herdr plugin log list \
  --plugin local.telegram-notifier \
  --limit 10
```

### Plugin changes are not visible

The plugin executable is invoked for each Herdr event, so changing the Go binary does not require keeping a long-running process alive.

After modifying the source:

```bash
gofmt -w main.go
go build -o herdr-telegram .
```

No socket listener is required.

## Security

The Telegram bot token is a credential.

Treat it like a password.

If a bot token is accidentally committed to Git:

1. Revoke/regenerate it immediately through BotFather.
2. Remove it from the repository.
3. Remove it from Git history if necessary.
4. Store the replacement token only in local configuration or a secret manager.

The plugin only communicates with:

- the local OpenCode CLI
- the local Herdr plugin environment
- the Telegram Bot API

## Project status

This project is currently a small personal/local integration between:

- Herdr
- OpenCode
- Telegram

The current implementation is intentionally lightweight and does not introduce a persistent daemon or additional network service.

## License

Choose the license appropriate for your repository.

For example:

```text
MIT License
```

If this repository is intended to remain private/personal, you can omit the license entirely.
