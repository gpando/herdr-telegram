
# Herdr Telegram Notifier

A lightweight [Herdr](https://herdr.dev/) plugin that sends Telegram notifications when an [OpenCode](https://opencode.ai/) agent changes state.

The plugin is written in Go and supports **macOS and Linux**.

## Features

- Detects OpenCode agent status changes through Herdr.
- Sends Telegram notifications when an agent:
  - finishes (`done`)
  - becomes blocked (`blocked`)
- Includes:
  - project
  - workspace
  - agent
  - execution duration
  - latest assistant response
- Retrieves only the latest assistant text from the OpenCode session.
- Excludes MCP activity, tool calls, tool results, reasoning and other OpenCode metadata.
- Resolves the OpenCode session from the Herdr pane working directory.
- Selects the most recently updated session for that directory.
- Uses `opencode export` to retrieve the session.
- Writes the export directly to a temporary file to avoid stdout pipe truncation.
- Stores lightweight pane state using Herdr's plugin state directory.
- Uses Telegram HTML formatting.
- Has no external Go dependencies.

## Requirements

### Runtime

- Herdr `0.8.0` or newer
- OpenCode CLI
- A Telegram bot
- A Telegram chat ID
- macOS or Linux

### Build

Go `1.22+` is required when installing or building the plugin from source.

The plugin itself uses only the Go standard library.

## Installation

The recommended installation method is Herdr's GitHub plugin installer:

```bash
herdr plugin install gpando/herdr-telegram
````

Herdr will:

1. Clone the repository.
2. Read `herdr-plugin.toml`.
3. Build the Go plugin.
4. Install and enable the plugin.

Verify the installation:

```bash
herdr plugin list
```

You should see:

```text
gpando.telegram-notifier (Telegram Notifier) enabled
```

## Configuration

Find the plugin configuration directory using Herdr:

```bash
herdr plugin config-dir gpando.telegram-notifier
```

Create `telegram.json` in that directory:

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
chmod 600 "$(herdr plugin config-dir gpando.telegram-notifier)/telegram.json"
```

### Configuration options

| Option                 | Description                                    |                 Default |
| ---------------------- | ---------------------------------------------- | ----------------------: |
| `telegram_token`       | Telegram Bot API token                         |                required |
| `telegram_chat_id`     | Destination Telegram chat ID                   |                required |
| `include_last_message` | Include the latest OpenCode assistant response |                 `true` |
| `max_message_length`   | Maximum response length                        |                 `1800` |
| `session_search_limit` | Number of OpenCode sessions inspected          |                  `100` |
| `mqtt_enabled`         | Enable MQTT status publishing                  |                 `false` |
| `mqtt_host`            | MQTT broker host                               |             `localhost` |
| `mqtt_port`            | MQTT broker port                               |                 `1883` |
| `mqtt_topic`           | MQTT agent status topic                        |     `herdr/agent/status` |

## MQTT status publishing

MQTT status publishing is **disabled by default**. The plugin only publishes agent statuses when `mqtt_enabled` is set to `true` in `telegram.json`. When enabled, the plugin publishes every OpenCode agent status to an MQTT broker using the `mosquitto_pub` CLI. No MQTT client library is linked, so the plugin keeps zero Go dependencies.

### Published data

- Topic: `herdr/agent/status`
- Payload: plain text, one of `working`, `done`, `idle` or `blocked`
- Retained: yes, subscribers receive the last status immediately on (re)connect
- QoS: 0 (fire and forget)

The companion Raspberry Pi app `herdr-sense` subscribes to this topic and lights the Sense HAT accordingly.

### Configuration

The broker connection is configured in `telegram.json` using `mqtt_host`, `mqtt_port` and `mqtt_topic`. Publishing must be enabled by setting `mqtt_enabled` to `true`. See the configuration options table above for the defaults.

### Broker installation

The mosquitto broker is expected to run on the same host as the plugin. If `mosquitto_pub` is not on the PATH of GUI-launched apps, the plugin falls back to well-known absolute paths (`/opt/homebrew/bin`, `/usr/local/bin`, `/usr/bin`):

```bash
# macOS
brew install mosquitto
brew services start mosquitto
# Config file is created at /opt/homebrew/etc/mosquitto/mosquitto.conf
```

```bash
# Debian/Ubuntu (requires systemd enabled in WSL for auto-start on boot)
apt install mosquitto
systemctl is-enabled mosquitto
```

### mosquitto 2.x LAN access

Since version 2.x, mosquitto only listens on `localhost` by default. This is enough when the subscriber runs on the same machine.

To let the Raspberry Pi running `herdr-sense` connect over the LAN, add the following to `mosquitto.conf`:

```text
listener 1883
allow_anonymous true
```

This configuration trusts every device on the LAN, so only use it on a private network.

### Failure semantics

MQTT publishing is best effort:

- The publish runs synchronously with a 3 second timeout before the Telegram notification is sent.
- If `mosquitto_pub` is not installed, publishing is skipped and a diagnostic is written to stderr.
- MQTT errors are logged to stderr and never block the Telegram notification.

## Telegram Bot

Create a Telegram bot using BotFather and obtain its bot token.

The bot token is a credential and must not be committed to Git. Keep it only in the local `telegram.json` configuration.

If a bot token is accidentally committed, revoke/regenerate it immediately.

## Plugin Manifest

The repository contains a platform-independent Herdr manifest:

```toml
id = "gpando.telegram-notifier"
name = "Telegram Notifier"
version = "0.3.2"
description = "Send Herdr OpenCode agent status changes to Telegram"
min_herdr_version = "0.8.0"
platforms = ["linux", "macos"]

[[build]]
command = ["go", "build", "-o", "herdr-telegram", "."]
```

The Go binary is built natively on the machine where the plugin is installed.

No platform-specific binary needs to be committed to the repository.

## Development

Clone the repository:

```bash
git clone https://github.com/gpando/herdr-telegram.git
cd herdr-telegram
```

Link it locally into Herdr:

```bash
herdr plugin link .
```

After changing the Go source:

```bash
gofmt -w main.go
go build -o herdr-telegram .
```

The plugin is invoked by Herdr for each event; it does not run as a persistent daemon.

## Architecture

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
    │       └── latest session for project directory
    │
    ├── opencode export
    │       │
    │       └── temporary JSON file
    │
    ├── last assistant message
    │
    ▼
Telegram Bot API
    │
    ▼
Telegram client
```

## OpenCode Session Resolution

The plugin does not rely on Herdr's native agent session information.

It reads:

```text
HERDR_PLUGIN_CONTEXT_JSON
```

and specifically:

```json
{
  "focused_pane_cwd": "/path/to/project"
}
```

The plugin then runs:

```bash
cd /path/to/project
opencode session list -n 100 --format json
```

Sessions are filtered using an exact directory match:

```text
session.directory == focused_pane_cwd
```

The session with the newest `updated` timestamp is selected.

This avoids relying on:

* session titles
* pane titles
* native Herdr agent session IDs
* global session ordering

## Retrieving the Latest Assistant Response

After resolving the session, the plugin executes:

```bash
opencode export <session-id>
```

The export is written directly to a temporary file.

This is intentional.

Capturing a large `opencode export` through a stdout pipe can result in truncated output and errors such as:

```text
unexpected end of JSON input
```

The plugin therefore uses:

```text
opencode export
      │
      └── stdout → temporary file
                         │
                         ▼
                    os.ReadFile()
                         │
                         ▼
                    JSON parsing
```

Once parsed, the plugin searches the messages backwards and selects the last message where:

```text
role == "assistant"
```

Only parts where:

```text
type == "text"
```

are included.

This deliberately excludes:

* MCP activity
* tool calls
* tool results
* reasoning
* token information
* model information
* context statistics
* other UI metadata

The resulting text is sent as the `Latest response` section of the Telegram notification.

## Notification Format

A completed execution produces a notification similar to:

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

Latest response:

The agent's latest assistant response...
```

## State Tracking

Herdr provides:

```text
HERDR_PLUGIN_STATE_DIR
```

The plugin stores:

```text
$HERDR_PLUGIN_STATE_DIR/state.json
```

The state tracks the last known status and the start time of `working` events.

This allows the plugin to calculate the current:

```text
working → done
```

interval.

## Plugin Logs

Inspect plugin executions with:

```bash
herdr plugin log list \
  --plugin gpando.telegram-notifier \
  --limit 20
```

Useful diagnostic messages include:

```text
herdr-telegram: resolved OpenCode session ses_...
herdr-telegram: OpenCode export returned ... bytes
```

A successful invocation should report:

```text
status: succeeded
exit_code: 0
```

## Testing

The repository contains `test.sh` for manually testing the plugin environment.

Run it from an OpenCode project directory:

```bash
./test.sh
```

You can also specify the project explicitly:

```bash
PROJECT_DIR="$HOME/projects/my-project" ./test.sh
```

The test uses a synthetic Herdr pane ID so that it does not interfere with the state of real panes.

A valid Telegram configuration is required.

## Troubleshooting

### Plugin is not listed

Check:

```bash
herdr plugin list
```

For local development:

```bash
herdr plugin unlink gpando.telegram-notifier
herdr plugin link .
```

### Telegram notification is not received

Inspect the plugin logs:

```bash
herdr plugin log list \
  --plugin gpando.telegram-notifier \
  --limit 20
```

Verify the configuration directory:

```bash
herdr plugin config-dir gpando.telegram-notifier
```

Then check `telegram.json`.

### OpenCode executable is not found

The plugin requires the `opencode` executable to be available in the environment used by Herdr.

Check:

```bash
which opencode
opencode --version
```

Also verify from the project directory:

```bash
cd /path/to/project
opencode session list -n 10 --format json
```

### No OpenCode session found

The plugin uses an exact match between:

```text
HERDR_PLUGIN_CONTEXT_JSON.focused_pane_cwd
```

and:

```text
OpenCode session.directory
```

Check manually:

```bash
cd /path/to/project
opencode session list -n 100 --format json
```

### `unexpected end of JSON input`

This indicates that the exported JSON was truncated.

The plugin avoids the stdout-pipe problem by writing `opencode export` directly to a temporary file before parsing it.

Inspect:

```bash
herdr plugin log list \
  --plugin gpando.telegram-notifier \
  --limit 20
```

## Security

The Telegram bot token is a credential. Treat it like a password.

If a token is accidentally committed:

1. Revoke or regenerate it through BotFather.
2. Remove it from the repository.
3. Remove it from Git history if necessary.
4. Store the replacement only in local configuration or a secret manager.

The plugin communicates with:

* the local Herdr plugin environment
* the local OpenCode CLI
* the Telegram Bot API

## Platform Support

| Platform | Architecture  | Status    |
| -------- | ------------- | --------- |
| macOS    | Apple Silicon | Supported |
| macOS    | Intel         | Supported |
| Linux    | x86_64        | Supported |
| Linux    | ARM64         | Supported |

The Go build is performed natively by Herdr during plugin installation.

## Repository

Source code:

[https://github.com/gpando/herdr-telegram](https://github.com/gpando/herdr-telegram)

## License

MIT License.

See [`LICENSE`](LICENSE).

```
