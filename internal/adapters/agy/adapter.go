// Package agy translates one Antigravity (agy) ACP session per attempt.
package agy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/executor"
)

// AskPermission asks the user whether a write or edit to a project-relative
// path may proceed.
type AskPermission func(context.Context, executor.AttemptKey, string, string) bool

// Adapter runs one Antigravity ACP attempt at read-only or workspace-write.
type Adapter struct {
	Ask          AskPermission
	Level        Level
	Instructions bool
	Model        string
	Effort       string
	// PrivateDir holds per-attempt private configuration folders (<PrivateDir>/<attemptID>).
	// Must be supplied by the caller.
	PrivateDir string
	Transport  Transport

	// Unexported timing overrides for tests; zero values use the design defaults.
	startTimeout  time.Duration
	cancelTimeout time.Duration
	inputGrace    time.Duration
	termGrace     time.Duration
	usageTimeout  time.Duration
}

var _ executor.Adapter = Adapter{}

func (a Adapter) effStartTimeout() time.Duration {
	if a.startTimeout > 0 {
		return a.startTimeout
	}
	return defaultStartTimeout
}

func (a Adapter) effCancelTimeout() time.Duration {
	if a.cancelTimeout > 0 {
		return a.cancelTimeout
	}
	return defaultCancelTimeout
}

func (a Adapter) effInputGrace() time.Duration {
	if a.inputGrace > 0 {
		return a.inputGrace
	}
	return defaultInputGrace
}

func (a Adapter) effTermGrace() time.Duration {
	if a.termGrace > 0 {
		return a.termGrace
	}
	return defaultTermGrace
}

var versionLine = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func (a Adapter) Detect(ctx context.Context) (executor.Capabilities, error) {
	var caps executor.Capabilities
	if a.Transport == nil {
		return caps, errors.New("AGY transport unavailable")
	}
	path, out, err := a.Transport.Probe(ctx, "--version")
	if errors.Is(err, executor.ErrCleanup) {
		return caps, executor.ErrCleanup
	}
	if err != nil || path == "" {
		return caps, errors.New("AGY executable unavailable")
	}
	found := strings.TrimSpace(string(out))
	if !versionLine.MatchString(found) {
		return caps, errors.New("unrecognized AGY version")
	}
	if found != TestedVersion {
		return caps, UnsupportedVersionError{Found: found, Tested: TestedVersion}
	}
	caps.Executable = path
	caps.Version = found
	caps.Interrupt = executor.Available
	// Whether agy is signed in stays unknown: agy usage took up to 37 seconds in trials.

	return caps, nil
}

func (a Adapter) Run(ctx context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := attempt.Key
	if strings.TrimSpace(key.RunID) == "" || strings.TrimSpace(key.StepID) == "" || strings.TrimSpace(key.AttemptID) == "" {
		return errors.New("AGY requires a complete attempt identity")
	}
	if !utf8.ValidString(attempt.Prompt) {
		return errors.New("invalid UTF-8 prompt")
	}
	if a.Transport == nil {
		return errors.New("AGY transport unavailable")
	}

	send := func(e executor.Event) {
		e.Key = key
		emit(e)
	}
	note := func(text string) { send(executor.Event{Kind: executor.Activity, Text: text}) }
	refuse := func(reason string) error {
		send(executor.Event{Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed, Reason: reason}})
		return nil
	}

	if err := adapters.ValidateOptions("agy", a.Model, a.Effort); err != nil {
		return refuse(err.Error())
	}
	if attempt.Session.Keep && !executor.ValidSessionID(key.AttemptID) {
		return refuse("AGY requires a valid attempt ID to keep a session")
	}
	if attempt.Session.From != "" {
		if !executor.ValidSessionID(attempt.Session.From) || !validAttemptDirName(attempt.Session.From) || attempt.Session.From == key.AttemptID {
			return refuse(executor.SessionUnavailable)
		}
	}
	if _, ok := levelTools[a.Level]; !ok {
		return refuse("Unknown AGY permission level")
	}
	if (a.Level == WorkspaceWrite || a.Level == RunCommands) && a.Ask == nil {
		return refuse("AGY approvals are unavailable")
	}
	if strings.HasPrefix(strings.TrimSpace(attempt.Prompt), "/") {
		return refuse(`A prompt that starts with "/" is not allowed for AGY`)
	}
	if err := validateWorkspace(attempt.Workspace); err != nil {
		return refuse(err.Error())
	}

	var fileListText string
	if a.Level == ReadOnly || a.Level == WorkspaceWrite {
		listText, shown, err := projectFileList(ctx, attempt.Workspace)
		if errors.Is(err, executor.ErrCleanup) {
			return executor.ErrCleanup
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return refuse(err.Error())
		}
		fileListText = listText
		if shown == 1 {
			note("Project file list: 1 file")
		} else {
			note(fmt.Sprintf("Project file list: %d files", shown))
		}
	}

	var instructionsText string
	if a.Instructions {
		data, found, err := adapters.ProjectFile(attempt.Workspace, "AGENTS.md")
		if err != nil {
			return refuse("AGENTS.md must be a regular UTF-8 file of at most 64 KiB in the workspace")
		}
		if !found {
			note("Project instructions: the workspace has no AGENTS.md")
		} else {
			note("Project instructions: AGENTS.md")
			instructionsText = string(data)
		}
	}

	allowQuestions := attempt.Ask != nil
	var privateDir, cwd, fromAGYSession string
	var prepErr error
	if attempt.Session.From != "" {
		privateDir, cwd, fromAGYSession, prepErr = prepareContinuedPrivateDir(
			ctx, a.PrivateDir, attempt.Session.From, key.AttemptID, attempt.Workspace, a.Level, allowQuestions,
		)
	} else {
		privateDir, cwd, prepErr = preparePrivateDir(a.PrivateDir, key.AttemptID, attempt.Workspace, a.Level, allowQuestions)
	}
	if prepErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(prepErr, executor.ErrSessionUnavailable) {
			return refuse(executor.SessionUnavailable)
		}
		return refuse(prepErr.Error())
	}
	keepPrivateDir := false
	defer func() {
		if keepPrivateDir {
			return
		}
		if rmErr := os.RemoveAll(privateDir); rmErr != nil {
			send(executor.Event{Kind: executor.Diagnostic, Text: "Could not remove AGY private folder"})
		}
	}()

	args := []string{
		"acp", "--stdio", "--sandbox", "--disable-telemetry",
		"--gemini-dir=" + privateDir, "--agent", "vela",
	}
	startCtx, cancelStart := context.WithTimeout(ctx, a.effStartTimeout())
	conn, err := a.Transport.Start(startCtx, StartRequest{
		Cwd:  cwd,
		Args: args,
		// AGY reads and writes the temporary folder without a request, so it gets
		// one of its own and not the one that every program of the user shares.
		ExtraEnv:   []string{"AGY_CLI_DISABLE_AUTO_UPDATE=1", "TMPDIR=" + filepath.Join(privateDir, "tmp")},
		InputGrace: a.effInputGrace(),
		TermGrace:  a.effTermGrace(),
	})
	cancelStart()
	if err != nil {
		if errors.Is(err, executor.ErrCleanup) {
			keepPrivateDir = true
			return executor.ErrCleanup
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return refuse("AGY failed to start")
	}

	closeConn := func() error {
		budget := a.effInputGrace() + a.effTermGrace() + 7*time.Second
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
		defer cancel()
		err := conn.Close(closeCtx)
		if errors.Is(err, executor.ErrCleanup) {
			keepPrivateDir = true
		}
		return err
	}

	closed := false
	finishClose := func() error {
		if closed {
			return nil
		}
		closed = true
		err := closeConn()
		stderr := conn.StderrSummary()
		if text := stderr.Text(); text != "" {
			send(executor.Event{Kind: executor.Diagnostic, Text: text})
		}
		send(executor.Event{Kind: executor.ProcessExited, ExitCode: conn.ExitCode()})
		return err
	}
	defer func() {
		if !closed {
			_ = finishClose()
		}
	}()

	providerSpoke := false
	reportProviderErr := func(msg string) {
		if attempt.ProviderError != nil && msg != "" {
			providerSpoke = true
			attempt.ProviderError(msg)
		}
	}
	// reportStderr is for an end that AGY itself did not explain.
	reportStderr := func() {
		if !providerSpoke {
			conn.StderrSummary().ReportError(attempt.ProviderError)
		}
	}

	nextID := 0
	allocID := func() int {
		nextID++
		return nextID
	}

	sessionID := ""
	commandsSeen := false
	var unknownCommand string

	handleStartUpdate := func(msg rpcMessage) {
		if msg.Method != "session/update" {
			return
		}
		var p struct {
			SessionID string `json:"sessionId"`
			Update    struct {
				SessionUpdate     string `json:"sessionUpdate"`
				AvailableCommands []struct {
					Name string `json:"name"`
				} `json:"availableCommands"`
			} `json:"update"`
		}
		if json.Unmarshal(msg.Params, &p) != nil {
			return
		}
		if sessionID != "" && p.SessionID != sessionID {
			return
		}
		if p.Update.SessionUpdate == "available_commands_update" {
			commandsSeen = true
			for _, c := range p.Update.AvailableCommands {
				if !knownCommands[c.Name] && unknownCommand == "" {
					unknownCommand = c.Name
				}
			}
		}
	}

	callStart := func(method string, params any) (json.RawMessage, string, error) {
		id := allocID()
		callCtx, cancel := context.WithTimeout(ctx, a.effStartTimeout())
		defer cancel()
		if err := sendRequest(callCtx, conn, id, method, params); err != nil {
			return nil, "", err
		}
		for {
			line, err := conn.Receive(callCtx)
			if err != nil {
				return nil, "", err
			}
			msg, err := parseRPC(line)
			if err != nil {
				return nil, "AGY returned an invalid protocol message", nil
			}
			if msg.Method != "" && len(msg.ID) == 0 {
				handleStartUpdate(msg)
				continue
			}
			if msg.Method != "" && len(msg.ID) > 0 {
				// Unexpected server request during start: reject without touching attempt.
				_ = sendResponse(callCtx, conn, msg.ID, permissionReplyCancelled())
				continue
			}
			gotID, ok := parseClientID(msg.ID)
			if !ok || gotID != id {
				continue
			}
			if msg.Error != nil {
				if msg.Error.Code == -32000 {
					return nil, "AGY is not signed in. Sign in to agy in a terminal and try again.", nil
				}
				if msg.Error.Code == -32002 {
					return nil, executor.SessionUnavailable, nil
				}
				reportProviderErr(msg.Error.Message)
				return nil, "AGY refused " + method, nil
			}
			return msg.Result, "", nil
		}
	}

	failStart := func(reason string, err error) error {
		closeErr := finishClose()
		if errors.Is(closeErr, executor.ErrCleanup) {
			return executor.ErrCleanup
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reason != "" {
			return refuse(reason)
		}
		reportStderr()
		return refuse("AGY failed during startup")
	}

	// 1. initialize
	initRes, reason, err := callStart("initialize", map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"elicitation": map[string]any{"form": map[string]any{}},
		},
	})
	if err != nil || reason != "" {
		return failStart(reason, err)
	}
	// The executable may have been updated since it was checked.
	var server struct {
		AgentInfo struct {
			Version string `json:"version"`
		} `json:"agentInfo"`
	}
	if json.Unmarshal(initRes, &server) != nil || server.AgentInfo.Version != TestedVersion {
		return failStart(unsupportedVersion(server.AgentInfo.Version), nil)
	}

	// 2. session/new or session/fork
	var sessRes json.RawMessage
	if fromAGYSession != "" {
		sessRes, reason, err = callStart("session/fork", map[string]any{
			"sessionId":  fromAGYSession,
			"cwd":        cwd,
			"mcpServers": []any{},
		})
	} else {
		sessRes, reason, err = callStart("session/new", map[string]any{
			"cwd":        cwd,
			"mcpServers": []any{},
		})
	}
	if err != nil || reason != "" {
		return failStart(reason, err)
	}
	var sessInfo struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(sessRes, &sessInfo) != nil || strings.TrimSpace(sessInfo.SessionID) == "" {
		return failStart("AGY did not return a session ID", nil)
	}
	if fromAGYSession != "" && sessInfo.SessionID == fromAGYSession {
		return failStart("AGY returned the same session ID after fork", nil)
	}
	sessionID = sessInfo.SessionID
	send(executor.Event{Kind: executor.Acknowledged})

	// 3. model
	modelRes, reason, err := callStart("session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  "model",
		"value":     a.Model,
	})
	if err != nil || reason != "" {
		return failStart(reason, err)
	}
	if err := checkConfigValues(modelRes, a.Model, ""); err != nil {
		return failStart(err.Error(), nil)
	}

	// 4. effort (also verify model stayed right)
	effortRes, reason, err := callStart("session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  "thought_level",
		"value":     a.Effort,
	})
	if err != nil || reason != "" {
		return failStart(reason, err)
	}
	if err := checkConfigValues(effortRes, a.Model, a.Effort); err != nil {
		return failStart(err.Error(), nil)
	}

	// 5. available_commands_update
	if !commandsSeen {
		waitCtx, cancel := context.WithTimeout(ctx, a.effStartTimeout())
		for !commandsSeen {
			line, err := conn.Receive(waitCtx)
			if err != nil {
				cancel()
				return failStart("AGY did not advertise its available commands before the prompt", err)
			}
			msg, err := parseRPC(line)
			if err != nil {
				cancel()
				return failStart("AGY returned an invalid protocol message", nil)
			}
			handleStartUpdate(msg)
		}
		cancel()
	}
	if unknownCommand != "" {
		return failStart("AGY advertised an unknown command: "+named(unknownCommand), nil)
	}

	// 6. session/prompt
	var promptParts []string
	promptParts = append(promptParts, ProjectPromptPrefix(a.Level, attempt.Workspace))
	if fileListText != "" {
		promptParts = append(promptParts, fileListText)
	}
	if instructionsText != "" {
		promptParts = append(promptParts, instructionsText)
	}
	promptParts = append(promptParts, attempt.Prompt)
	fullPrompt := strings.Join(promptParts, "\n\n")

	promptID := allocID()
	sendCtx, cancelSend := context.WithTimeout(ctx, a.effStartTimeout())
	err = sendRequest(sendCtx, conn, promptID, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []map[string]any{{"type": "text", "text": fullPrompt}},
	})
	cancelSend()
	if err != nil {
		return failStart("AGY failed to accept the prompt", err)
	}
	send(executor.Event{Kind: executor.PromptAccepted})

	runningTools := map[string]string{}
	seenTools := map[string]bool{}
	approved := map[string]bool{}
	approvedCommand := map[string]string{}
	askQuestionCalls := map[string]*askQuestionToolArgs{}
	inquiries := 0
	questionFail := ""
	breach := ""
	var lastMessageID string
	var lastMessageText strings.Builder
	textAfterLastTool := false
	denied := false
	denyReason := ""
	unknownTool := ""
	protocolReason := ""
	promptFailed := false
	stopReason := ""
	promptDone := false
	cancelling := false

	readCtx := ctx

	var cancelDeadline context.CancelFunc
	defer func() {
		if cancelDeadline != nil {
			cancelDeadline()
		}
	}()

	enterCancel := func() {
		if cancelling {
			return
		}
		cancelling = true
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), a.effCancelTimeout())
		cancelDeadline = ccancel
		readCtx = cctx
		_ = sendNotification(cctx, conn, "session/cancel", map[string]any{"sessionId": sessionID})
	}

	for !promptDone {
		line, err := conn.Receive(readCtx)
		if err != nil {
			if err == io.EOF {
				break
			}
			if !cancelling && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				enterCancel()
				continue
			}
			if cancelling && errors.Is(err, context.DeadlineExceeded) {
				break
			}
			protocolReason = "AGY stream ended with a protocol or framing error"
			break
		}

		msg, err := parseRPC(line)
		if err != nil {
			protocolReason = err.Error()
			break
		}

		// Server-initiated request (has both method and id).
		if msg.Method != "" && len(msg.ID) > 0 {
			if cancelling {
				if msg.Method == "elicitation/create" {
					_ = sendResponse(readCtx, conn, msg.ID, elicitationDecline())
				} else {
					_ = sendResponse(readCtx, conn, msg.ID, permissionReplyCancelled())
				}
				continue
			}
			if msg.Method == "session/request_permission" {
				var pp permissionParams
				if json.Unmarshal(msg.Params, &pp) != nil {
					_ = sendResponse(readCtx, conn, msg.ID, permissionReplyCancelled())
					denied = true
					if denyReason == "" {
						denyReason = "AGY sent an unreadable permission request"
					}
					continue
				}
				reply, foreign, reqDenied, reqReason, reqUnknown, reqCmd := evaluatePermission(readCtx, a, attempt, sessionID, msg.ID, pp, allowQuestions)
				_ = sendResponse(context.WithoutCancel(readCtx), conn, msg.ID, reply)
				if foreign {
					continue
				}
				if ctx.Err() != nil {
					enterCancel()
					continue
				}
				if reqUnknown != "" {
					unknownTool = reqUnknown
					break
				}
				approved[pp.ToolCall.ToolCallID] = !reqDenied
				if !reqDenied && reqCmd != "" {
					approvedCommand[pp.ToolCall.ToolCallID] = reqCmd
				}
				if reqDenied {
					denied = true
					if denyReason == "" {
						denyReason = reqReason
					}
				}
				continue
			}
			if msg.Method == "elicitation/create" {
				reply, foreign, qFail := handleElicitation(readCtx, attempt, sessionID, msg.ID, msg.Params, &inquiries, askQuestionCalls)
				_ = sendResponse(context.WithoutCancel(readCtx), conn, msg.ID, reply)
				if foreign {
					continue
				}
				if ctx.Err() != nil {
					enterCancel()
					continue
				}
				if qFail != "" {
					questionFail = qFail
					break
				}
				continue
			}
			// Unsupported server request: decline.
			_ = sendResponse(readCtx, conn, msg.ID, map[string]any{"action": "decline"})
			denied = true
			if denyReason == "" {
				denyReason = "AGY sent an unsupported request: " + named(msg.Method)
			}
			continue
		}

		// Server notification.
		if msg.Method != "" && len(msg.ID) == 0 {
			if msg.Method != "session/update" {
				continue
			}
			var u struct {
				SessionID string `json:"sessionId"`
				Update    struct {
					SessionUpdate string          `json:"sessionUpdate"`
					MessageID     string          `json:"messageId"`
					ToolCallID    string          `json:"toolCallId"`
					Name          string          `json:"name"`
					Status        string          `json:"status"`
					Args          json.RawMessage `json:"args"`
					RawOutput     json.RawMessage `json:"rawOutput"`
					Content       json.RawMessage `json:"content"`
				} `json:"update"`
			}
			if json.Unmarshal(msg.Params, &u) != nil || u.SessionID != sessionID {
				continue
			}
			switch u.Update.SessionUpdate {
			case "agent_thought_chunk":
				// Thoughts are not shown.
			case "agent_message_chunk":
				var c struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(u.Update.Content, &c) == nil && c.Type == "text" && c.Text != "" {
					send(executor.Event{Kind: executor.PartialText, Text: c.Text})
					if u.Update.MessageID != lastMessageID {
						lastMessageID = u.Update.MessageID
						lastMessageText.Reset()
					}
					lastMessageText.WriteString(c.Text)
					textAfterLastTool = true
				}
			case "tool_call", "tool_call_update":
				tool := u.Update.Name
				// An update may leave the name out, but only of a call that had one.
				if !toolAllowed(a.Level, allowQuestions, tool) && (tool != "" || !seenTools[u.Update.ToolCallID]) || u.Update.ToolCallID == "" {
					unknownTool = named(tool)
					break
				}
				textAfterLastTool = false
				callID := u.Update.ToolCallID
				if tool == "ask_question" && len(u.Update.Args) > 0 {
					var qa askQuestionToolArgs
					if json.Unmarshal(u.Update.Args, &qa) == nil {
						askQuestionCalls[callID] = &qa
					}
				}
				if callID != "" && !seenTools[callID] {
					seenTools[callID] = true
					rel := relativeActivityTarget(attempt.Workspace, u.Update.Args)
					if rel != "" {
						note(tool + " " + rel)
					} else if tool != "" {
						note(tool)
					}
				}
				effTool := tool
				if effTool == "" {
					effTool = runningTools[callID]
				}
				switch u.Update.Status {
				case "in_progress", "pending":
					if callID != "" {
						runningTools[callID] = effTool
					}
					if effTool == "run_command" && u.Update.Status == "in_progress" && approved[callID] {
						breach = checkCommandArgsMatch(u.Update.Args, approvedCommand[callID])
					}
				case "completed":
					breach = unasked(a.Level, tool, runningTools[callID], approved[callID], approvedCommand[callID], u.Update.Args, attempt.Workspace, privateDir)
					delete(runningTools, callID)
				case "failed":
					delete(runningTools, callID)
					if effTool == "run_command" && !approved[callID] && commandRan(u.Update.RawOutput) {
						breach = "AGY ran a command without asking Vela"
					}
					if isPermissionFailure(u.Update.RawOutput, u.Update.Content) {
						denied = true
						if denyReason == "" {
							denyReason = "AGY denied " + effTool + " by permission rule"
						}
					}
				}
			}
			if unknownTool != "" || breach != "" {
				break
			}
			continue
		}

		// Response to a client request.
		gotID, ok := parseClientID(msg.ID)
		if !ok || gotID != promptID {
			// Ignore late or foreign replies.
			continue
		}
		promptDone = true
		if msg.Error != nil {
			reportProviderErr(msg.Error.Message)
			protocolReason = "AGY returned an error for the prompt"
			promptFailed = true
			break
		}
		var res struct {
			StopReason string `json:"stopReason"`
			Usage      *struct {
				InputTokens      int `json:"inputTokens"`
				OutputTokens     int `json:"outputTokens"`
				CachedReadTokens int `json:"cachedReadTokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(msg.Result, &res) != nil {
			protocolReason = "AGY returned an unreadable prompt reply"
			break
		}
		stopReason = res.StopReason
		// AGY also answers end_turn when it could not start its agent, with the
		// error as text and without usage.
		if stopReason == "end_turn" && res.Usage == nil {
			reportProviderErr(lastMessageText.String())
			protocolReason = "AGY ended without a model request"
			promptFailed = true
			break
		}
		if res.Usage != nil {
			note(fmt.Sprintf("Token usage: input %d, output %d, cached %d",
				res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.CachedReadTokens))
		}
	}

	if !promptDone && !cancelling {
		// Closing stdin alone would let a running turn go on during the grace.
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.effCancelTimeout())
		_ = sendNotification(cancelCtx, conn, "session/cancel", map[string]any{"sessionId": sessionID})
		cancel()
	}
	closeErr := finishClose()
	if errors.Is(closeErr, executor.ErrCleanup) {
		return executor.ErrCleanup
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if unknownTool != "" {
		return refuse("AGY called an unlisted tool: " + unknownTool)
	}
	if breach != "" {
		return refuse(breach)
	}
	if questionFail != "" {
		return refuse(questionFail)
	}
	if promptFailed {
		limit, uErr := a.checkUsageLimit(ctx, cwd)
		if errors.Is(uErr, executor.ErrCleanup) {
			keepPrivateDir = true
			return executor.ErrCleanup
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		send(executor.Event{Kind: executor.Terminal, Result: executor.Result{
			Status:     executor.Failed,
			Reason:     protocolReason,
			UsageLimit: limit,
		}})
		return nil
	}
	if protocolReason != "" {
		return refuse(protocolReason)
	}
	if denied {
		return refuse(denyReason)
	}
	if stopReason == "cancelled" {
		send(executor.Event{Kind: executor.Terminal, Result: executor.Result{Status: executor.Cancelled, Reason: "AGY cancelled the attempt"}})
		return nil
	}
	if !promptDone || stopReason != "end_turn" {
		reportStderr()
		return refuse("AGY ended without completing the prompt")
	}
	if len(runningTools) > 0 {
		return refuse("AGY ended while a tool call was still running")
	}
	finalText := lastMessageText.String()
	if !textAfterLastTool || strings.TrimSpace(finalText) == "" {
		return refuse("AGY ended without a final response after the last tool call")
	}
	// AGY also exits with code 0 after SIGTERM.
	if conn.Stopped() {
		return refuse("AGY did not exit by itself after its last answer")
	}
	exitCode := conn.ExitCode()
	if exitCode == nil || *exitCode != 0 {
		return refuse("AGY exited with a nonzero status")
	}
	resultSession := ""
	if attempt.Session.Keep {
		if err := saveKeptSession(privateDir, cwd, sessionID); err != nil {
			return refuse(err.Error())
		}
		keepPrivateDir = true
		resultSession = key.AttemptID
	}
	send(executor.Event{Kind: executor.Terminal, Result: executor.Result{
		Status:        executor.Completed,
		FinalResponse: finalText,
		Session:       resultSession,
	}})
	return nil
}

func isPermissionFailure(rawOutput, content json.RawMessage) bool {
	var rawStr string
	if json.Unmarshal(rawOutput, &rawStr) == nil && strings.Contains(strings.ToLower(rawStr), "permission check failed") {
		return true
	}
	var items []struct {
		Content struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(content, &items) == nil {
		for _, item := range items {
			if strings.Contains(strings.ToLower(item.Content.Text), "permission check failed") {
				return true
			}
		}
	}
	return false
}
