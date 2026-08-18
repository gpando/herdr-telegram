#!/usr/bin/env bash

set -euo pipefail

# Resolve the repository directory regardless of the current working directory.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# Allow the project directory to be overridden:
#
#   PROJECT_DIR="$HOME/projects/my-project" ./test.sh
#
# Otherwise use the current working directory.
PROJECT_DIR="${PROJECT_DIR:-$(pwd)}"

PLUGIN_BINARY="${PLUGIN_BINARY:-$SCRIPT_DIR/herdr-telegram}"

PLUGIN_ID="gpando.telegram-notifier"

CONFIG_DIR="${HERDR_PLUGIN_CONFIG_DIR:-$(herdr plugin config-dir "$PLUGIN_ID")}"
STATE_DIR="${HERDR_PLUGIN_STATE_DIR:-$HOME/.local/state/herdr/plugins/$PLUGIN_ID}"

TEST_PANE_ID="test:p999"
TEST_WORKSPACE_ID="test:w1"
TEST_TAB_ID="test:t1"

cleanup() {
    unset HERDR_PLUGIN_EVENT_JSON
    unset HERDR_PLUGIN_CONTEXT_JSON
}

trap cleanup EXIT

echo "========================================"
echo "Herdr Telegram Notifier Test"
echo "========================================"
echo
echo "Plugin:       $PLUGIN_BINARY"
echo "Project:      $PROJECT_DIR"
echo "Config:       $CONFIG_DIR"
echo "State:        $STATE_DIR"
echo "Test pane:    $TEST_PANE_ID"
echo

# ---------------------------------------------------------------------------
# Validation
# ---------------------------------------------------------------------------

if [[ ! -x "$PLUGIN_BINARY" ]]; then
    echo "ERROR: Plugin binary not found or not executable:"
    echo "       $PLUGIN_BINARY"
    echo
    echo "Build it first with:"
    echo
    echo "  go build -o herdr-telegram ."
    exit 1
fi

if ! command -v herdr >/dev/null 2>&1; then
    echo "ERROR: herdr executable not found in PATH."
    exit 1
fi

if ! command -v opencode >/dev/null 2>&1; then
    echo "ERROR: opencode executable not found in PATH."
    exit 1
fi

if [[ ! -d "$PROJECT_DIR" ]]; then
    echo "ERROR: Project directory does not exist:"
    echo "       $PROJECT_DIR"
    exit 1
fi

CONFIG_FILE="$CONFIG_DIR/telegram.json"

if [[ ! -f "$CONFIG_FILE" ]]; then
    echo "ERROR: Telegram configuration not found:"
    echo "       $CONFIG_FILE"
    echo
    echo "Create it with:"
    echo
    echo "  $CONFIG_FILE"
    exit 1
fi

# ---------------------------------------------------------------------------
# Herdr context
# ---------------------------------------------------------------------------

export HERDR_PLUGIN_CONFIG_DIR="$CONFIG_DIR"
export HERDR_PLUGIN_STATE_DIR="$STATE_DIR"

export HERDR_PLUGIN_CONTEXT_JSON="$(cat <<EOF
{
  "workspace_id": "$TEST_WORKSPACE_ID",
  "workspace_label": "Test",
  "workspace_cwd": "$PROJECT_DIR",
  "tab_id": "$TEST_TAB_ID",
  "tab_label": "$(basename "$PROJECT_DIR")",
  "focused_pane_id": "$TEST_PANE_ID",
  "focused_pane_cwd": "$PROJECT_DIR",
  "focused_pane_agent": "opencode",
  "focused_pane_status": "working"
}
EOF
)"

# ---------------------------------------------------------------------------
# WORKING
# ---------------------------------------------------------------------------

echo "----------------------------------------"
echo "1. Sending WORKING event"
echo "----------------------------------------"
echo

export HERDR_PLUGIN_EVENT_JSON='{
  "event": "pane_agent_status_changed",
  "data": {
    "type": "pane_agent_status_changed",
    "pane_id": "test:p999",
    "workspace_id": "test:w1",
    "agent_status": "working",
    "agent": "opencode"
  }
}'

"$PLUGIN_BINARY"

echo
echo "WORKING event processed successfully."
echo

# Give the state a measurable duration.
sleep 2

# ---------------------------------------------------------------------------
# DONE
# ---------------------------------------------------------------------------

echo "----------------------------------------"
echo "2. Sending DONE event"
echo "----------------------------------------"
echo

export HERDR_PLUGIN_CONTEXT_JSON="$(cat <<EOF
{
  "workspace_id": "$TEST_WORKSPACE_ID",
  "workspace_label": "Test",
  "workspace_cwd": "$PROJECT_DIR",
  "tab_id": "$TEST_TAB_ID",
  "tab_label": "$(basename "$PROJECT_DIR")",
  "focused_pane_id": "$TEST_PANE_ID",
  "focused_pane_cwd": "$PROJECT_DIR",
  "focused_pane_agent": "opencode",
  "focused_pane_status": "done"
}
EOF
)"

export HERDR_PLUGIN_EVENT_JSON='{
  "event": "pane_agent_status_changed",
  "data": {
    "type": "pane_agent_status_changed",
    "pane_id": "test:p999",
    "workspace_id": "test:w1",
    "agent_status": "done",
    "agent": "opencode"
  }
}'

"$PLUGIN_BINARY"

echo
echo "DONE event processed successfully."
echo

# ---------------------------------------------------------------------------
# Result
# ---------------------------------------------------------------------------

echo "========================================"
echo "Test completed successfully."
echo "========================================"
echo
echo "Check Telegram for the notification."
echo
echo "Expected notification:"
echo
echo "  Project: $(basename "$PROJECT_DIR")"
echo "  Workspace: Test"
echo "  Agent: opencode"
echo "  Duration: approximately 2s"
echo "  Latest response: latest OpenCode assistant message"
echo