package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	eventAgentStatusChanged = "pane_agent_status_changed"

	statusWorking = "working"
	statusDone    = "done"
	statusBlocked = "blocked"

	agentOpenCode = "opencode"

	defaultMaxMessageLength = 1800
	defaultSessionLimit     = 100

	commandTimeout  = 10 * time.Second
	telegramTimeout = 10 * time.Second
)

type Config struct {
	TelegramToken  string `json:"telegram_token"`
	TelegramChatID string `json:"telegram_chat_id"`

	// Include the latest OpenCode assistant response.
	IncludeLastMessage bool `json:"include_last_message"`

	// Maximum number of characters included from the latest response.
	MaxMessageLength int `json:"max_message_length"`

	// Maximum number of OpenCode sessions inspected when resolving
	// the session associated with the current pane.
	SessionSearchLimit int `json:"session_search_limit"`
}

type HerdrEvent struct {
	Event string `json:"event"`

	Data struct {
		Type        string `json:"type"`
		PaneID      string `json:"pane_id"`
		WorkspaceID string `json:"workspace_id"`
		AgentStatus string `json:"agent_status"`
		Agent       string `json:"agent"`
	} `json:"data"`
}

type HerdrContext struct {
	WorkspaceID       string `json:"workspace_id"`
	WorkspaceLabel    string `json:"workspace_label"`
	WorkspaceCWD      string `json:"workspace_cwd"`
	TabID             string `json:"tab_id"`
	TabLabel          string `json:"tab_label"`
	FocusedPaneID     string `json:"focused_pane_id"`
	FocusedPaneCWD    string `json:"focused_pane_cwd"`
	FocusedPaneAgent  string `json:"focused_pane_agent"`
	FocusedPaneStatus string `json:"focused_pane_status"`
}

type OpenCodeSession struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Updated   int64  `json:"updated"`
	Created   int64  `json:"created"`
	ProjectID string `json:"projectId"`
	Directory string `json:"directory"`
}

type OpenCodeMessage struct {
	Info  OpenCodeMessageInfo `json:"info"`
	Parts []OpenCodePart      `json:"parts"`
}

type OpenCodeMessageInfo struct {
	Role string `json:"role"`
}

type OpenCodePart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type OpenCodeExport struct {
	Info     json.RawMessage   `json:"info"`
	Messages []OpenCodeMessage `json:"messages"`
}

type PaneState struct {
	Status    string    `json:"status"`
	StartedAt time.Time `json:"started_at"`
}

type PersistentState struct {
	Panes map[string]PaneState `json:"panes"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "herdr-telegram: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	event, err := readEvent()
	if err != nil {
		return err
	}

	if event.Event != eventAgentStatusChanged {
		return nil
	}

	if event.Data.Agent != agentOpenCode {
		return nil
	}

	switch event.Data.AgentStatus {
	case statusWorking:
		return handleWorking(event)

	case statusDone:
		return handleDone(event)

	case statusBlocked:
		return handleBlocked(event)

	default:
		return nil
	}
}

func handleWorking(event HerdrEvent) error {
	state, err := loadState()
	if err != nil {
		return err
	}

	paneID := event.Data.PaneID

	// Ignore duplicate working events.
	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusWorking {
			return nil
		}
	}

	state.Panes[paneID] = PaneState{
		Status:    statusWorking,
		StartedAt: time.Now(),
	}

	return saveState(state)
}

func handleDone(event HerdrEvent) error {
	state, err := loadState()
	if err != nil {
		return err
	}

	paneID := event.Data.PaneID

	// Ignore duplicate done events.
	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusDone {
			return nil
		}
	}

	duration := time.Duration(0)

	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusWorking && !pane.StartedAt.IsZero() {
			duration = time.Since(pane.StartedAt)
		}
	}

	return sendNotification(
		event,
		state,
		duration,
	)
}

func handleBlocked(event HerdrEvent) error {
	state, err := loadState()
	if err != nil {
		return err
	}

	paneID := event.Data.PaneID

	// Ignore duplicate blocked events.
	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusBlocked {
			return nil
		}
	}

	duration := time.Duration(0)

	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusWorking && !pane.StartedAt.IsZero() {
			duration = time.Since(pane.StartedAt)
		}
	}

	return sendNotification(
		event,
		state,
		duration,
	)
}

func sendNotification(
	event HerdrEvent,
	state PersistentState,
	duration time.Duration,
) error {
	config, err := loadConfig()
	if err != nil {
		return err
	}

	herdrContext := readContext()

	lastMessage := ""

	if config.IncludeLastMessage {
		lastMessage = getLastOpenCodeMessage(
			herdrContext.FocusedPaneCWD,
			config.SessionSearchLimit,
		)
	}

	message := buildTelegramMessage(
		event,
		herdrContext,
		duration,
		lastMessage,
		config.MaxMessageLength,
	)

	if err := sendTelegram(config, message); err != nil {
		return err
	}

	paneID := event.Data.PaneID

	if state.Panes == nil {
		state.Panes = make(map[string]PaneState)
	}

	state.Panes[paneID] = PaneState{
		Status: event.Data.AgentStatus,
	}

	return saveState(state)
}

func readEvent() (HerdrEvent, error) {
	var event HerdrEvent

	raw := os.Getenv("HERDR_PLUGIN_EVENT_JSON")

	if raw == "" {
		return event, errors.New(
			"HERDR_PLUGIN_EVENT_JSON is not set",
		)
	}

	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		return event, fmt.Errorf(
			"parse HERDR_PLUGIN_EVENT_JSON: %w",
			err,
		)
	}

	return event, nil
}

func readContext() HerdrContext {
	var herdrContext HerdrContext

	raw := os.Getenv("HERDR_PLUGIN_CONTEXT_JSON")

	if raw == "" {
		return herdrContext
	}

	if err := json.Unmarshal([]byte(raw), &herdrContext); err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to parse HERDR_PLUGIN_CONTEXT_JSON: %v\n",
			err,
		)
	}

	return herdrContext
}

func loadConfig() (Config, error) {
	var config Config

	configDir := os.Getenv("HERDR_PLUGIN_CONFIG_DIR")

	if configDir == "" {
		return config, errors.New(
			"HERDR_PLUGIN_CONFIG_DIR is not set",
		)
	}

	path := filepath.Join(
		configDir,
		"telegram.json",
	)

	data, err := os.ReadFile(path)
	if err != nil {
		return config, fmt.Errorf(
			"read configuration: %w",
			err,
		)
	}

	if err := json.Unmarshal(data, &config); err != nil {
		return config, fmt.Errorf(
			"parse configuration: %w",
			err,
		)
	}

	if config.TelegramToken == "" {
		return config, errors.New(
			"telegram_token is empty",
		)
	}

	if config.TelegramChatID == "" {
		return config, errors.New(
			"telegram_chat_id is empty",
		)
	}

	if config.MaxMessageLength <= 0 {
		config.MaxMessageLength = defaultMaxMessageLength
	}

	if config.SessionSearchLimit <= 0 {
		config.SessionSearchLimit = defaultSessionLimit
	}

	return config, nil
}

func getLastOpenCodeMessage(
	directory string,
	sessionLimit int,
) string {
	if directory == "" {
		fmt.Fprintln(
			os.Stderr,
			"herdr-telegram: pane directory is empty",
		)
		return ""
	}

	session, err := resolveOpenCodeSession(
		directory,
		sessionLimit,
	)
	if err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to resolve OpenCode session: %v\n",
			err,
		)
		return ""
	}

	fmt.Fprintf(
		os.Stderr,
		"herdr-telegram: resolved OpenCode session %s (%s)\n",
		session.ID,
		session.Title,
	)

	message, err := exportLastAssistantMessage(
		session.ID,
		directory,
	)
	if err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to export last assistant message: %v\n",
			err,
		)
		return ""
	}

	return message
}

func resolveOpenCodeSession(
	directory string,
	sessionLimit int,
) (OpenCodeSession, error) {
	var selected OpenCodeSession

	if directory == "" {
		return selected, errors.New(
			"directory is empty",
		)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		commandTimeout,
	)
	defer cancel()

	opencodePath, err := findOpenCode()
	if err != nil {
		return selected, err
	}

	cmd := exec.CommandContext(
		ctx,
		opencodePath,
		"session",
		"list",
		"-n",
		fmt.Sprintf("%d", sessionLimit),
		"--format",
		"json",
	)

	// Run OpenCode from the same project directory as the Herdr pane.
	cmd.Dir = directory

	output, err := cmd.Output()

	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return selected, errors.New(
				"opencode session list timed out",
			)
		}

		return selected, fmt.Errorf(
			"opencode session list failed: %w",
			err,
		)
	}

	var sessions []OpenCodeSession

	if err := json.Unmarshal(output, &sessions); err != nil {
		return selected, fmt.Errorf(
			"parse opencode session list: %w",
			err,
		)
	}

	found := false

	for _, session := range sessions {
		// Require an exact directory match.
		if session.Directory != directory {
			continue
		}

		// Select the most recently updated session.
		if !found || session.Updated > selected.Updated {
			selected = session
			found = true
		}
	}

	if !found {
		return selected, fmt.Errorf(
			"no OpenCode session found for directory %q",
			directory,
		)
	}

	return selected, nil
}

func exportLastAssistantMessage(
	sessionID string,
	directory string,
) (string, error) {
	if sessionID == "" {
		return "", errors.New("sessionID is empty")
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		commandTimeout,
	)
	defer cancel()

	/*
		Create the temporary file explicitly.

		OpenCode's export command can truncate stdout when stdout
		is connected to a pipe. Writing directly to a regular file
		avoids that problem and allows us to read the complete JSON
		after the process has terminated.
	*/
	tempFile, err := os.CreateTemp(
		"",
		"herdr-opencode-export-*.json",
	)
	if err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to create temporary export file: %v\n",
			err,
		)
		return "", err
	}

	tempPath := tempFile.Name()

	defer func() {
		_ = tempFile.Close()
		_ = os.Remove(tempPath)
	}()

	opencodePath, err := findOpenCode()
	if err != nil {
		return "", err
	}

	cmd := exec.CommandContext(
		ctx,
		opencodePath,
		"export",
		sessionID,
	)

	// Run the export from the same project directory.
	cmd.Dir = directory

	// Write stdout directly to a regular file.
	cmd.Stdout = tempFile

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			fmt.Fprintln(
				os.Stderr,
				"herdr-telegram: opencode export timed out",
			)
			return "", errors.New("opencode export timed out")
		}

		stderrText := strings.TrimSpace(
			stderr.String(),
		)

		if stderrText != "" {
			fmt.Fprintf(
				os.Stderr,
				"herdr-telegram: opencode export failed: %v: %s\n",
				err,
				stderrText,
			)
		} else {
			fmt.Fprintf(
				os.Stderr,
				"herdr-telegram: opencode export failed: %v\n",
				err,
			)
		}

		return "", err
	}

	/*
		Close the file before reading it.

		This guarantees that all data written by the child process
		is visible to the subsequent ReadFile call.
	*/
	if err := tempFile.Close(); err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to close export file: %v\n",
			err,
		)
		return "", err
	}

	output, err := os.ReadFile(tempPath)
	if err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to read OpenCode export: %v\n",
			err,
		)
		return "", err
	}

	fmt.Fprintf(
		os.Stderr,
		"herdr-telegram: OpenCode export returned %d bytes\n",
		len(output),
	)

	if len(output) == 0 {
		fmt.Fprintln(
			os.Stderr,
			"herdr-telegram: OpenCode export returned empty output",
		)
		return "", errors.New("OpenCode export returned empty output")
	}

	var exported OpenCodeExport

	if err := json.Unmarshal(output, &exported); err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to parse OpenCode export (%d bytes): %v\n",
			len(output),
			err,
		)
		return "", err
	}

	message := findLastAssistantText(
		exported.Messages,
	)

	if message == "" {
		fmt.Fprintln(
			os.Stderr,
			"herdr-telegram: no assistant text found in OpenCode export",
		)
		return "", errors.New("no assistant text found in OpenCode export")
	}

	return message, nil
}

func findLastAssistantText(
	messages []OpenCodeMessage,
) string {
	/*
		Search backwards because the last assistant message
		is the response produced by the most recent agent turn.
	*/
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]

		if message.Info.Role != "assistant" {
			continue
		}

		text := extractAssistantText(
			message.Parts,
		)

		if text != "" {
			return text
		}
	}

	return ""
}

func extractAssistantText(
	parts []OpenCodePart,
) string {
	var textParts []string

	for _, part := range parts {
		/*
			Only actual text parts are relevant to the Telegram
			notification.

			This intentionally excludes reasoning, tool calls,
			tool results, MCP information and other metadata.
		*/
		if part.Type != "text" {
			continue
		}

		text := strings.TrimSpace(part.Text)

		if text == "" {
			continue
		}

		textParts = append(
			textParts,
			text,
		)
	}

	return cleanMessage(
		strings.Join(
			textParts,
			"\n",
		),
	)
}

func buildTelegramMessage(
	event HerdrEvent,
	herdrContext HerdrContext,
	duration time.Duration,
	lastMessage string,
	maxMessageLength int,
) string {
	project := herdrContext.TabLabel

	if project == "" {
		project = filepath.Base(
			herdrContext.FocusedPaneCWD,
		)
	}

	if project == "" {
		project = "unknown"
	}

	workspace := herdrContext.WorkspaceLabel

	if workspace == "" {
		workspace = "unknown"
	}

	var builder strings.Builder

	switch event.Data.AgentStatus {
	case statusDone:
		builder.WriteString(
			"✅ <b>OpenCode finished</b>\n\n",
		)

	case statusBlocked:
		builder.WriteString(
			"⚠️ <b>OpenCode needs your attention</b>\n\n",
		)
	}

	builder.WriteString(
		fmt.Sprintf(
			"<b>Project:</b> %s\n"+
				"<b>Workspace:</b> %s\n"+
				"<b>Agent:</b> %s",
			html.EscapeString(project),
			html.EscapeString(workspace),
			html.EscapeString(event.Data.Agent),
		),
	)

	if duration > 0 {
		builder.WriteString(
			fmt.Sprintf(
				"\n<b>Duration:</b> %s",
				formatDuration(duration),
			),
		)
	}

	if lastMessage != "" {
		lastMessage = cleanMessage(lastMessage)

		lastMessage = truncateFromEnd(
			lastMessage,
			maxMessageLength,
		)

		builder.WriteString(
			"\n\n<b>Latest response:</b>\n<blockquote>",
		)

		builder.WriteString(
			html.EscapeString(lastMessage),
		)

		builder.WriteString(
			"</blockquote>",
		)
	}

	return builder.String()
}

func cleanMessage(
	message string,
) string {
	message = strings.TrimSpace(message)

	for strings.Contains(message, "\n\n\n") {
		message = strings.ReplaceAll(
			message,
			"\n\n\n",
			"\n\n",
		)
	}

	return message
}

func truncateFromEnd(
	text string,
	maxLength int,
) string {
	if maxLength <= 0 {
		return text
	}

	runes := []rune(text)

	if len(runes) <= maxLength {
		return text
	}

	/*
		Keep the end of the response.

		The end normally contains the actual result, summary
		or final explanation produced by the assistant.
	*/
	return "…" + string(
		runes[len(runes)-maxLength+1:],
	)
}

func formatDuration(
	duration time.Duration,
) string {
	duration = duration.Round(time.Second)

	if duration < time.Second {
		return "<1s"
	}

	hours := duration / time.Hour
	duration %= time.Hour

	minutes := duration / time.Minute
	duration %= time.Minute

	seconds := duration / time.Second

	switch {
	case hours > 0:
		return fmt.Sprintf(
			"%dh %dm %ds",
			hours,
			minutes,
			seconds,
		)

	case minutes > 0:
		return fmt.Sprintf(
			"%dm %ds",
			minutes,
			seconds,
		)

	default:
		return fmt.Sprintf(
			"%ds",
			seconds,
		)
	}
}

func sendTelegram(
	config Config,
	message string,
) error {
	endpoint := fmt.Sprintf(
		"https://api.telegram.org/bot%s/sendMessage",
		config.TelegramToken,
	)

	form := url.Values{}

	form.Set(
		"chat_id",
		config.TelegramChatID,
	)

	form.Set(
		"text",
		message,
	)

	form.Set(
		"parse_mode",
		"HTML",
	)

	form.Set(
		"disable_web_page_preview",
		"true",
	)

	request, err := http.NewRequest(
		http.MethodPost,
		endpoint,
		bytes.NewBufferString(
			form.Encode(),
		),
	)
	if err != nil {
		return fmt.Errorf(
			"create Telegram request: %w",
			err,
		)
	}

	request.Header.Set(
		"Content-Type",
		"application/x-www-form-urlencoded",
	)

	client := &http.Client{
		Timeout: telegramTimeout,
	}

	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf(
			"send Telegram request: %w",
			err,
		)
	}

	defer response.Body.Close()

	if response.StatusCode < 200 ||
		response.StatusCode >= 300 {

		body, _ := io.ReadAll(
			io.LimitReader(
				response.Body,
				4096,
			),
		)

		return fmt.Errorf(
			"Telegram returned HTTP %d: %s",
			response.StatusCode,
			strings.TrimSpace(string(body)),
		)
	}

	return nil
}

func loadState() (
	PersistentState,
	error,
) {
	state := PersistentState{
		Panes: make(map[string]PaneState),
	}

	path, err := getStatePath()
	if err != nil {
		return state, err
	}

	data, err := os.ReadFile(path)

	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}

	if err != nil {
		return state, fmt.Errorf(
			"read state: %w",
			err,
		)
	}

	if len(data) == 0 {
		return state, nil
	}

	if err := json.Unmarshal(data, &state); err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: state file is invalid, resetting state: %v\n",
			err,
		)

		return PersistentState{
			Panes: make(map[string]PaneState),
		}, nil
	}

	if state.Panes == nil {
		state.Panes = make(map[string]PaneState)
	}

	return state, nil
}

func saveState(
	state PersistentState,
) error {
	path, err := getStatePath()
	if err != nil {
		return err
	}

	data, err := json.MarshalIndent(
		state,
		"",
		"  ",
	)
	if err != nil {
		return fmt.Errorf(
			"encode state: %w",
			err,
		)
	}

	tempPath := path + ".tmp"

	if err := os.WriteFile(
		tempPath,
		data,
		0600,
	); err != nil {
		return fmt.Errorf(
			"write temporary state: %w",
			err,
		)
	}

	if err := os.Rename(
		tempPath,
		path,
	); err != nil {
		_ = os.Remove(tempPath)

		return fmt.Errorf(
			"replace state file: %w",
			err,
		)
	}

	return nil
}

func getStatePath() (
	string,
	error,
) {
	stateDir := os.Getenv(
		"HERDR_PLUGIN_STATE_DIR",
	)

	if stateDir == "" {
		return "", errors.New(
			"HERDR_PLUGIN_STATE_DIR is not set",
		)
	}

	if err := os.MkdirAll(
		stateDir,
		0700,
	); err != nil {
		return "", fmt.Errorf(
			"create state directory: %w",
			err,
		)
	}

	return filepath.Join(
		stateDir,
		"state.json",
	), nil
}

func findOpenCode() (string, error) {
	path, err := exec.LookPath("opencode")
	if err != nil {
		return "", errors.New(
			"opencode executable not found in PATH",
		)
	}

	return path, nil
}
