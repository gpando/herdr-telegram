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