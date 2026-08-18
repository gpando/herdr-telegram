#!/bin/bash

set -e

PLUGIN_DIR="$HOME/.local/bin/herdr-telegram"

export HERDR_PLUGIN_CONFIG_DIR="$HOME/.config/herdr/plugins/config/local.telegram-notifier"
export HERDR_PLUGIN_STATE_DIR="$HOME/.local/state/herdr/plugins/local.telegram-notifier"

export HERDR_PLUGIN_CONTEXT_JSON='{
  "workspace_id": "test",
  "workspace_label": "Test",
  "workspace_cwd": "/Users/gonzalo/desarrollo/opencode-projects/hello",
  "tab_id": "test:t1",
  "tab_label": "hello",
  "focused_pane_id": "test:p999",
  "focused_pane_cwd": "/Users/gonzalo/desarrollo/opencode-projects/hello",
  "focused_pane_agent": "opencode",
  "focused_pane_status": "working"
}'

echo "=== WORKING ==="

export HERDR_PLUGIN_EVENT_JSON='{
  "event": "pane_agent_status_changed",
  "data": {
    "type": "pane_agent_status_changed",
    "pane_id": "test:p999",
    "workspace_id": "test",
    "agent_status": "working",
    "agent": "opencode"
  }
}'

"$PLUGIN_DIR/herdr-telegram"

sleep 2

echo
echo "=== DONE ==="

export HERDR_PLUGIN_CONTEXT_JSON='{
  "workspace_id": "test",
  "workspace_label": "Test",
  "workspace_cwd": "/Users/gonzalo/desarrollo/opencode-projects/hello",
  "tab_id": "test:t1",
  "tab_label": "hello",
  "focused_pane_id": "test:p999",
  "focused_pane_cwd": "/Users/gonzalo/desarrollo/opencode-projects/hello",
  "focused_pane_agent": "opencode",
  "focused_pane_status": "done"
}'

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

"$PLUGIN_DIR/herdr-telegram"

echo
echo "=== TEST COMPLETE ==="