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
	statusIdle    = "idle"

	agentOpenCode = "opencode"

	defaultMaxMessageLength = 1800
	defaultSessionLimit     = 100

	defaultMqttHost      = "localhost"
	defaultMqttPort      = 1883
	defaultMqttTopic     = "herdr/agent/status"
	maxMqttStderrSnippet = 256

	commandTimeout  = 10 * time.Second
	telegramTimeout = 10 * time.Second
	mqttTimeout     = 3 * time.Second
)

type Config struct {
	TelegramToken      string `json:"telegram_token"`
	TelegramChatID     string `json:"telegram_chat_id"`
	IncludeLastMessage bool   `json:"include_last_message"`
	MaxMessageLength   int    `json:"max_message_length"`
	SessionSearchLimit int    `json:"session_search_limit"`
	MqttEnabled        bool   `json:"mqtt_enabled"`
	MqttHost           string `json:"mqtt_host"`
	MqttPort           int    `json:"mqtt_port"`
	MqttTopic          string `json:"mqtt_topic"`
}

type HerdrEvent struct {
	Event string `json:"event"`
	Data  struct {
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
	ID       string              `json:"id"`
	ParentID string              `json:"parentID"`
	Role     string              `json:"role"`
	Time     OpenCodeMessageTime `json:"time"`
}

type OpenCodeMessageTime struct {
	Created   int64 `json:"created"`
	Completed int64 `json:"completed"`
}

type OpenCodePart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type OpenCodeExport struct {
	Info     json.RawMessage   `json:"info"`
	Messages []OpenCodeMessage `json:"messages"`
}

type OpenCodeResponse struct {
	Message  string
	Duration time.Duration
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

	/*
		Publish the agent status to MQTT before dispatching, for
		every status and without deduplication: repeating a status
		is harmless and keeps the retained value current.

		MQTT publishing is best effort. A failure is logged to
		stderr and must never block the Telegram notification.
		The publish is synchronous because mqttTimeout bounds the
		worst case, so no goroutine is needed.
	*/
	if err := publishAgentStatus(event.Data.AgentStatus); err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: MQTT publish failed: %v\n",
			err,
		)
	}

	switch event.Data.AgentStatus {
	case statusWorking:
		return handleWorking(event)

	case statusDone:
		return handleDone(event)

	case statusIdle:
		return handleIdle(event)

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

	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusDone {
			return nil
		}
	}

	return sendNotification(event, state)
}

func handleIdle(event HerdrEvent) error {
	state, err := loadState()
	if err != nil {
		return err
	}

	paneID := event.Data.PaneID

	pane, exists := state.Panes[paneID]
	if !exists {
		return nil
	}

	// Treat idle as completion only when the pane was previously working.
	// This prevents duplicate notifications for ordinary idle transitions.
	if pane.Status != statusWorking {
		return nil
	}

	return sendNotification(event, state)
}

func handleBlocked(event HerdrEvent) error {
	state, err := loadState()
	if err != nil {
		return err
	}

	paneID := event.Data.PaneID

	if pane, exists := state.Panes[paneID]; exists {
		if pane.Status == statusBlocked {
			return nil
		}
	}

	return sendNotification(event, state)
}

func sendNotification(
	event HerdrEvent,
	state PersistentState,
) error {
	config, err := loadConfig()
	if err != nil {
		return err
	}

	herdrContext := readContext()

	var response OpenCodeResponse

	/*
		OpenCode export is required for the latest response and for the
		real response duration.

		The duration is intentionally not derived from Herdr's working
		state because Herdr may keep an agent in the working state for
		much longer than the actual OpenCode response.
	*/
	response = getLastOpenCodeResponse(
		herdrContext.FocusedPaneCWD,
		config.SessionSearchLimit,
	)

	message := buildTelegramMessage(
		event,
		herdrContext,
		response.Duration,
		response.Message,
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

	path := filepath.Join(configDir, "telegram.json")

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

	if config.MqttHost == "" {
		config.MqttHost = defaultMqttHost
	}

	if config.MqttPort <= 0 {
		config.MqttPort = defaultMqttPort
	}

	if config.MqttTopic == "" {
		config.MqttTopic = defaultMqttTopic
	}

	return config, nil
}

func publishAgentStatus(status string) error {
	/*
		The agent status is published by shelling out to the
		mosquitto_pub CLI instead of linking an MQTT client
		library. This keeps go.mod free of dependencies, which is
		reasonable because the broker is expected to run on the
		same host as this plugin.
	*/
	config, err := loadConfig()
	if err != nil {
		return err
	}

	// MQTT publishing is opt-in: a missing mqtt_enabled key keeps
	// it disabled by default.
	if !config.MqttEnabled {
		return nil
	}

	mosquittoPath, err := exec.LookPath("mosquitto_pub")

	if err != nil {
		mosquittoPath = fallbackMosquittoPath()

		if mosquittoPath == "" {
			fmt.Fprintln(
				os.Stderr,
				"herdr-telegram: mosquitto_pub not found in PATH, skipping MQTT publish",
			)
			return nil
		}
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		mqttTimeout,
	)
	defer cancel()

	/*
		-r sets the RETAIN flag so that subscribers receive the
		last status immediately on (re)connect.

		QoS defaults to 0: fire and forget is intentional because
		the next status event corrects a missed publish.
	*/
	cmd := exec.CommandContext(
		ctx,
		mosquittoPath,
		"-h", config.MqttHost,
		"-p", fmt.Sprintf("%d", config.MqttPort),
		"-t", config.MqttTopic,
		"-r",
		"-m", status,
	)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return errors.New(
				"mosquitto_pub timed out",
			)
		}

		stderrText := strings.TrimSpace(stderr.String())

		if runes := []rune(stderrText); len(runes) > maxMqttStderrSnippet {
			stderrText = string(
				runes[:maxMqttStderrSnippet],
			) + "…"
		}

		if stderrText != "" {
			return fmt.Errorf(
				"mqtt publish failed: %w: %s",
				err,
				stderrText,
			)
		}

		return fmt.Errorf(
			"mqtt publish failed: %w",
			err,
		)
	}

	return nil
}

/*
	fallbackMosquittoPath scans well-known absolute locations for

the mosquitto_pub binary. GUI-launched apps on macOS get a
minimal PATH that typically misses /opt/homebrew/bin, so
relying on exec.LookPath alone breaks publishing when Herdr
is started from Finder, Dock, or Spotlight. Absolute fallbacks
keep the publish working for all Herdr launch styles (GUI,
terminal, WSL/Linux).
*/
func fallbackMosquittoPath() string {
	// Ordered by likelihood: Apple Silicon Homebrew, Intel
	// Mac / manual installs, Linux system packages.
	candidates := []string{
		"/opt/homebrew/bin/mosquitto_pub",
		"/usr/local/bin/mosquitto_pub",
		"/usr/bin/mosquitto_pub",
	}

	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil {
			continue
		}

		if info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}

		return candidate
	}

	return ""
}

func getLastOpenCodeResponse(
	directory string,
	sessionLimit int,
) OpenCodeResponse {
	var response OpenCodeResponse

	if directory == "" {
		fmt.Fprintln(
			os.Stderr,
			"herdr-telegram: pane directory is empty",
		)
		return response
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
		return response
	}

	fmt.Fprintf(
		os.Stderr,
		"herdr-telegram: resolved OpenCode session %s (%s)\n",
		session.ID,
		session.Title,
	)

	return exportLastOpenCodeResponse(
		session.ID,
		directory,
	)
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

	opencodePath, err := findOpenCode()
	if err != nil {
		return selected, err
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		commandTimeout,
	)
	defer cancel()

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

	cmd.Dir = directory

	/*
		Do not use cmd.Output() here.

		OpenCode can truncate large JSON output when stdout is
		connected to a pipe. Write stdout directly to a regular
		file and read it after the process exits.
	*/
	output, stderrOutput, err := runCommandToTempFile(
		ctx,
		cmd,
	)

	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return selected, errors.New(
				"opencode session list timed out",
			)
		}

		stderrText := strings.TrimSpace(stderrOutput)

		if stderrText != "" {
			return selected, fmt.Errorf(
				"opencode session list failed: %w: %s",
				err,
				stderrText,
			)
		}

		return selected, fmt.Errorf(
			"opencode session list failed: %w",
			err,
		)
	}

	fmt.Fprintf(
		os.Stderr,
		"herdr-telegram: OpenCode session list returned %d bytes\n",
		len(output),
	)

	if len(output) == 0 {
		return selected, errors.New(
			"opencode session list returned no sessions",
		)
	}

	var sessions []OpenCodeSession

	if err := json.Unmarshal(output, &sessions); err != nil {
		return selected, fmt.Errorf(
			"parse opencode session list (%d bytes): %w",
			len(output),
			err,
		)
	}

	found := false

	for _, session := range sessions {
		if session.Directory != directory {
			continue
		}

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

func exportLastOpenCodeResponse(
	sessionID string,
	directory string,
) OpenCodeResponse {
	var response OpenCodeResponse

	if sessionID == "" {
		return response
	}

	opencodePath, err := findOpenCode()

	if err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: %v\n",
			err,
		)
		return response
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		commandTimeout,
	)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		opencodePath,
		"export",
		sessionID,
	)

	cmd.Dir = directory

	/*
		OpenCode export can produce more than 64 KiB.

		Using cmd.Output() may cause stdout to be truncated.
		The output is therefore written directly to a regular file.
	*/
	output, stderrOutput, err := runCommandToTempFile(
		ctx,
		cmd,
	)

	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			fmt.Fprintln(
				os.Stderr,
				"herdr-telegram: opencode export timed out",
			)
			return response
		}

		stderrText := strings.TrimSpace(stderrOutput)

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

		return response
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
		return response
	}

	var exported OpenCodeExport

	if err := json.Unmarshal(output, &exported); err != nil {
		fmt.Fprintf(
			os.Stderr,
			"herdr-telegram: failed to parse OpenCode export (%d bytes): %v\n",
			len(output),
			err,
		)
		return response
	}

	return findLastOpenCodeResponse(
		exported.Messages,
	)
}

func findLastOpenCodeResponse(
	messages []OpenCodeMessage,
) OpenCodeResponse {
	var response OpenCodeResponse

	/*
		Build an index by message ID so that the assistant's parentID
		can be used to locate the corresponding user message.
	*/
	messageByID := make(
		map[string]OpenCodeMessage,
		len(messages),
	)

	for _, message := range messages {
		if message.Info.ID == "" {
			continue
		}

		messageByID[message.Info.ID] = message
	}

	/*
		Find the most recent assistant message containing actual text.
		Walking backwards preserves the existing behaviour while
		avoiding tool-only assistant messages.
	*/
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]

		if message.Info.Role != "assistant" {
			continue
		}

		text := extractAssistantText(
			message.Parts,
		)

		if text == "" {
			continue
		}

		response.Message = text
		response.Duration = calculateResponseDuration(
			message,
			messageByID,
		)

		return response
	}

	fmt.Fprintln(
		os.Stderr,
		"herdr-telegram: no assistant text found in OpenCode export",
	)

	return response
}

func calculateResponseDuration(
	assistant OpenCodeMessage,
	messageByID map[string]OpenCodeMessage,
) time.Duration {
	assistantCreated := assistant.Info.Time.Created
	assistantCompleted := assistant.Info.Time.Completed

	if assistantCreated <= 0 || assistantCompleted <= 0 {
		return 0
	}

	if assistantCompleted < assistantCreated {
		return 0
	}

	/*
		Prefer end-to-end duration:
			user.created -> assistant.completed

		The assistant's parentID identifies the user message that
		triggered this response.
	*/
	if assistant.Info.ParentID != "" {
		if parent, exists := messageByID[assistant.Info.ParentID]; exists {
			userCreated := parent.Info.Time.Created

			if userCreated > 0 && assistantCompleted >= userCreated {
				return time.Duration(
					assistantCompleted-userCreated,
				) * time.Millisecond
			}
		}
	}

	/*
		If the parent message cannot be resolved, fall back to the
		actual assistant generation interval rather than reporting
		an incorrect Herdr lifecycle duration.
	*/
	return time.Duration(
		assistantCompleted-assistantCreated,
	) * time.Millisecond
}

func extractAssistantText(
	parts []OpenCodePart,
) string {
	var textParts []string

	for _, part := range parts {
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

func runCommandToTempFile(
	ctx context.Context,
	cmd *exec.Cmd,
) ([]byte, string, error) {
	tempFile, err := os.CreateTemp(
		"",
		"herdr-opencode-output-*.json",
	)

	if err != nil {
		return nil, "", fmt.Errorf(
			"create temporary output file: %w",
			err,
		)
	}

	tempPath := tempFile.Name()

	defer func() {
		_ = os.Remove(tempPath)
	}()

	cmd.Stdout = tempFile

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err = cmd.Run()

	if closeErr := tempFile.Close(); err == nil && closeErr != nil {
		err = fmt.Errorf(
			"close temporary output file: %w",
			closeErr,
		)
	}

	if err != nil {
		return nil, stderr.String(), err
	}

	output, err := os.ReadFile(tempPath)

	if err != nil {
		return nil, stderr.String(), fmt.Errorf(
			"read temporary output file: %w",
			err,
		)
	}

	return output, stderr.String(), nil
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
	case statusDone, statusIdle:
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
