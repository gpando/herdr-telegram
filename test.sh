#!/usr/bin/env bash

set -euo pipefail

PLUGIN_DIR="${PLUGIN_DIR:-$(cd "$(dirname "$0")" && pwd)}"
PROJECT_DIR="${PROJECT_DIR:-$(pwd)}"

export HERDR_PLUGIN_CONFIG_DIR="${HERDR_PLUGIN_CONFIG_DIR:-$HOME/.config/herdr/plugins/config/local.telegram-notifier}"
export HERDR_PLUGIN_STATE_DIR="${HERDR_PLUGIN_STATE_DIR:-$HOME/.local/state/herdr/plugins/local.telegram-notifier}"

export HERDR_PLUGIN_EVENT_JSON='{
  "event": "pane_agent_status_changed",
  "data": {
    "type": "pane_agent_status_changed",
    "pane_id": "test:p999",
    "workspace_id": "test",
    "agent_status": "done",
    "agent": "opencode"
  }
}'

export HERDR_PLUGIN_CONTEXT_JSON=$(cat <<EOF
{
  "workspace_id": "test",
  "workspace_label": "Test",
  "workspace_cwd": "$PROJECT_DIR",
  "tab_id": "test:t1",
  "tab_label": "$(basename "$PROJECT_DIR")",
  "focused_pane_id": "test:p999",
  "focused_pane_cwd": "$PROJECT_DIR",
  "focused_pane_agent": "opencode",
  "focused_pane_status": "done"
}
EOF
)

echo "Running Herdr Telegram plugin"
echo "Plugin:  $PLUGIN_DIR"
echo "Project: $PROJECT_DIR"
echo

"$PLUGIN_DIR/herdr-telegram"