package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/executor"
)

const maxEarly = 32

// limitTimeout covers the one read of the rate limits after a usage limit.
const limitTimeout = 5 * time.Second

var errProtocol = errors.New("invalid Codex App Server message")

type frame struct {
	ID     json.RawMessage `json:"id"`
	Method *string         `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func rpcID(raw json.RawMessage) (string, bool) {
	// An ID of a server request is kept until the attempt ends.
	if len(raw) == 0 || len(raw) > 256 {
		return "", false
	}
	if raw[0] == '"' {
		var id string
		if json.Unmarshal(raw, &id) == nil && strings.TrimSpace(id) != "" {
			return "s:" + id, true
		}
		return "", false
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return "n:" + strconv.FormatInt(n, 10), err == nil
}

func object(data json.RawMessage, dst any) bool {
	return len(data) > 0 && data[0] == '{' && json.Unmarshal(data, dst) == nil
}

func (s *state) receive(ctx context.Context) (frame, int, error) {
	var f frame
	data, err := s.session.Receive(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return f, 0, ctx.Err()
		}
		return f, 0, errors.New("Codex App Server disconnected before terminal result")
	}
	if len(data) > MaxFrameBytes || !utf8.Valid(data) || !object(bytes.Trim(data, " \t\r\n"), &f) {
		return f, 0, errProtocol
	}
	if len(f.ID) != 0 {
		if _, ok := rpcID(f.ID); !ok {
			return f, 0, errProtocol
		}
	}
	if f.Method == nil {
		if len(f.ID) == 0 || (len(f.Result) == 0) == (len(f.Error) == 0) {
			return f, 0, errProtocol
		}
	} else if *f.Method == "" || len(f.Result) != 0 || len(f.Error) != 0 {
		return f, 0, errProtocol
	}
	return f, len(data), nil
}

type state struct {
	questionState
	session            Session
	emit               func(executor.Event)
	thread, turn       string
	finalID, finalText string
	serverRequests     map[string]struct{}
	failure            string
	// errorInfo is the code of the last error that Codex did not retry.
	errorInfo json.RawMessage
	// started names the server of each start-up notice, empty when unreadable.
	started []string
}

// handshake opens the protocol and returns the home folder Codex reports.
func (s *state) handshake(ctx context.Context) (string, error) {
	if err := s.send(ctx, request(0, "initialize", map[string]any{
		"clientInfo": map[string]string{"name": "vela", "title": "Vela", "version": "0.1"},
	})); err != nil {
		return "", err
	}
	var initialized struct {
		UserAgent string `json:"userAgent"`
		CodexHome string `json:"codexHome"`
	}
	if err := s.reply(ctx, "n:0", &initialized); err != nil {
		return "", err
	}
	if strings.TrimSpace(initialized.UserAgent) == "" {
		return "", errProtocol
	}
	return initialized.CodexHome, s.send(ctx, map[string]any{"method": "initialized", "params": struct{}{}})
}

// initialize opens a thread that holds no more than the switches of a allow.
func (s *state) initialize(ctx context.Context, cwd string, workspace os.FileInfo, a Adapter, sess executor.Session) error {
	codexHome, err := s.handshake(ctx)
	if err != nil {
		return err
	}
	config, off, chosen, err := s.settings(ctx, cwd, a)
	if err != nil {
		return err
	}
	// The thread is read-only even for a step that writes: Codex records a
	// writable thread's project as trusted in the user's configuration, then
	// starts that project's MCP servers. turn/start applies the write sandbox.
	params := map[string]any{"cwd": cwd, "ephemeral": !sess.Keep, "sandbox": "read-only", "approvalPolicy": "on-request", "config": config}
	if a.Model != "" {
		params["model"] = a.Model
	}
	method := "thread/start"
	if sess.From != "" {
		method = "thread/fork"
		params["threadId"] = sess.From
		params["excludeTurns"] = true
	}
	if err := s.send(ctx, request(1, method, params)); err != nil {
		return err
	}
	var started struct {
		Thread struct {
			ID  string
			Cwd json.RawMessage
		}
		Cwd     json.RawMessage
		Sandbox struct {
			Type string
		}
		ApprovalPolicy     string
		InstructionSources json.RawMessage
	}
	f, err := s.wait(ctx, "n:1")
	if err != nil {
		return err
	}
	if len(f.Error) != 0 {
		if sess.From != "" && strings.Contains(strings.ToLower(providerMessage(f.Error)), "no rollout found") {
			return sessionUnavailable
		}
		return threadRejected
	}
	if !object(f.Result, &started) {
		return errProtocol
	}
	if strings.TrimSpace(started.Thread.ID) == "" || started.Sandbox.Type != "readOnly" ||
		started.ApprovalPolicy != "on-request" {
		return errors.New("Codex did not confirm thread and requested sandbox policy")
	}
	if (sess.Keep || sess.From != "") && !executor.ValidSessionID(started.Thread.ID) {
		return errors.New("Codex reported an invalid thread ID")
	}
	if sess.From != "" && started.Thread.ID == sess.From {
		return refusal("Codex reused the source thread instead of forking")
	}
	// Older or minimal replies may omit cwd. Any supplied echo must
	// identify the requested directory, including through macOS symlinks.
	if !matchesWorkspace(started.Cwd, workspace) || !matchesWorkspace(started.Thread.Cwd, workspace) {
		return errors.New("Codex reported a different or invalid workspace")
	}
	s.thread = started.Thread.ID
	if !a.ProjectInstructions {
		if err := checkInstructions(started.InstructionSources, cwd, codexHome); err != nil {
			return err
		}
	}
	if !a.everyServer() {
		return s.checkServers(ctx, off, chosen)
	}
	return nil
}

func matchesWorkspace(raw json.RawMessage, workspace os.FileInfo) bool {
	if raw == nil {
		return true
	}
	var path string
	if json.Unmarshal(raw, &path) != nil || !filepath.IsAbs(path) {
		return false
	}
	echo, err := os.Stat(path)
	return err == nil && os.SameFile(workspace, echo)
}

func (s *state) reply(ctx context.Context, id string, dst any) error {
	f, err := s.wait(ctx, id)
	if err != nil {
		return err
	}
	return s.decodeReply(f, dst)
}

// wait returns the reply to one request and serves what arrives before it.
func (s *state) wait(ctx context.Context, id string) (frame, error) {
	for {
		f, _, err := s.receive(ctx)
		if err != nil {
			return f, err
		}
		if f.Method != nil {
			if *f.Method == "mcpServer/startupStatus/updated" {
				var params struct{ Name string }
				if json.Unmarshal(f.Params, &params) != nil {
					params.Name = ""
				}
				s.started = append(s.started, params.Name)
			}
			if _, err := s.answer(ctx, f); err != nil {
				return f, err
			}
			continue
		}
		if got, _ := rpcID(f.ID); got == id {
			return f, nil
		}
	}
}

func providerMessage(raw json.RawMessage) string {
	var detail struct{ Message string }
	if object(raw, &detail) {
		return strings.TrimSpace(detail.Message)
	}
	return ""
}

// errorInfo returns codexErrorInfo of a turn error, or nil.
func errorInfo(raw json.RawMessage) json.RawMessage {
	var detail struct{ CodexErrorInfo json.RawMessage }
	if !object(raw, &detail) || string(detail.CodexErrorInfo) == "null" {
		return nil
	}
	return detail.CodexErrorInfo
}

func limitKind(info json.RawMessage) executor.LimitKind {
	var code string
	if json.Unmarshal(info, &code) != nil {
		return "" // Absent, or an object, which names another kind of error.
	}
	switch code {
	case "usageLimitExceeded":
		return executor.LimitUsage
	case "apiKeySpendLimitExceeded", "projectSpendLimitExceeded",
		"organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
		return executor.LimitCredits
	}
	return ""
}

// readReset asks when a usage limit ends, which the turn's error does not say.
// Every failure leaves limit as it was.
func (s *state) readReset(ctx context.Context, limit *executor.UsageLimit) {
	ctx, cancel := context.WithTimeout(ctx, limitTimeout)
	defer cancel()
	if s.send(ctx, request(limitRequest, "account/rateLimits/read", nil)) != nil {
		return
	}
	f, err := s.wait(ctx, "n:"+strconv.Itoa(limitRequest))
	type window struct {
		UsedPercent float64
		ResetsAt    int64
	}
	var read struct {
		RateLimits *struct {
			Primary, Secondary   *window
			RateLimitReachedType string
		}
	}
	if err != nil || len(f.Error) != 0 || !object(f.Result, &read) || read.RateLimits == nil {
		return
	}
	if strings.HasSuffix(read.RateLimits.RateLimitReachedType, "credits_depleted") {
		limit.Kind = executor.LimitCredits
	}
	var latest int64
	for _, w := range []*window{read.RateLimits.Primary, read.RateLimits.Secondary} {
		if w == nil || w.UsedPercent < 100 {
			continue
		}
		if w.ResetsAt <= 0 {
			return // The unknown reset may be the later one.
		}
		latest = max(latest, w.ResetsAt)
	}
	limit.ResetsAt = executor.ResetTime(latest, time.Now())
}

func (s *state) decodeReply(f frame, dst any) error {
	if len(f.Error) != 0 {
		s.failure = providerMessage(f.Error)
		return errors.New("Codex App Server rejected request")
	}
	if !object(f.Result, dst) {
		return errProtocol
	}
	return nil
}

func (s *state) answer(ctx context.Context, f frame) (bool, error) {
	if f.Method == nil || len(f.ID) == 0 {
		return false, nil
	}
	id, _ := rpcID(f.ID)
	if _, seen := s.serverRequests[id]; seen {
		return false, nil
	}
	if len(s.serverRequests) >= 128 {
		return false, errors.New("too many Codex App Server requests")
	}
	if s.serverRequests == nil {
		s.serverRequests = make(map[string]struct{})
	}
	s.serverRequests[id] = struct{}{}
	switch *f.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		return true, s.send(ctx, map[string]any{"id": f.ID, "result": map[string]string{"decision": "decline"}})
	default:
		return false, s.send(ctx, map[string]any{"id": f.ID, "error": map[string]any{
			"code": -32601, "message": "Unsupported request",
		}})
	}
}

type earlyEvent struct {
	frame      frame
	permission bool
}

func (s *state) awaitTurn(ctx, startup context.Context) (executor.Result, error) {
	s.initQuestions(ctx)
	defer s.stopQuestions()

	var early []earlyEvent
	earlyBytes := 0
	waitCtx := startup
	var stop context.CancelFunc
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	interruptSent, acknowledged := false, false
	ran := false // A turn or an item showed before the reply to turn/start.
	abortReason := ""

	triggerAbort := func(reason string) {
		if abortReason == "" {
			abortReason = reason
		}
		s.stopQuestions()
		if stop == nil {
			waitCtx, stop = context.WithTimeout(context.WithoutCancel(ctx), shutdownLimit)
		}
	}

	drainAnswered := func() {
		for {
			select {
			case done := <-s.answered:
				if reason := s.handleAskDone(done); reason != "" {
					triggerAbort(reason)
				}
			default:
				return
			}
		}
	}

	for {
		drainAnswered()

		// Between turns: either start a new turn for a queued answer, wait for open questions, or finish.
		if s.turn == "" && s.pendingTurnID == "" {
			if abortReason != "" {
				return executor.Result{Status: executor.Failed, Reason: abortReason}, nil
			}
			// Without a turn there is nothing to interrupt.
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return executor.Result{Status: executor.Failed, Reason: "Codex turn timed out"}, nil
				}
				return executor.Result{Status: executor.Cancelled, Reason: "Codex cancelled"}, nil
			}
			if len(s.queuedAnswers) > 0 {
				turnStartCtx, cancel := context.WithTimeout(ctx, startupLimit)
				err := s.startNextTurn(turnStartCtx)
				cancel()
				if err != nil {
					if errors.Is(err, requestTooLarge) {
						return executor.Result{Status: executor.Failed, Reason: string(requestTooLarge)}, nil
					}
					return executor.Result{}, err
				}
				waitCtx = ctx
				ran = false
				interruptSent, acknowledged = false, false
				continue
			}
			if s.openAsks > 0 {
				select {
				case done := <-s.answered:
					if reason := s.handleAskDone(done); reason != "" {
						s.stopQuestions()
						return executor.Result{Status: executor.Failed, Reason: reason}, nil
					}
				case <-ctx.Done():
				}
				continue
			}
			if s.finalID == "" {
				if s.sawQuestionInTurn && s.ask == nil {
					return executor.Result{Status: executor.Failed, Reason: executor.QuestionsOff}, nil
				}
				return executor.Result{}, errors.New("Codex completed without a final answer")
			}
			return executor.Result{Status: executor.Completed, FinalResponse: s.finalText}, nil
		}

		if ctx.Err() != nil && stop == nil {
			waitCtx, stop = context.WithTimeout(context.WithoutCancel(ctx), shutdownLimit)
		}
		if stop != nil && s.turn != "" && !interruptSent {
			reqID := 3
			if s.pendingTurnID != "" || s.nextID > 1000 {
				reqID = s.nextReqID()
			}
			if err := s.send(waitCtx, request(reqID, "turn/interrupt", map[string]string{
				"threadId": s.thread, "turnId": s.turn,
			})); err != nil {
				return executor.Result{}, err
			}
			s.pendingInterrupt = "n:" + strconv.Itoa(reqID)
			interruptSent = true
		}
		if stop == nil && abortReason == "" {
			if err := s.sendSteerIfReady(waitCtx); err != nil {
				if errors.Is(err, requestTooLarge) {
					triggerAbort(string(requestTooLarge))
				} else {
					return executor.Result{}, err
				}
			}
		}

		f, size, woken, err := s.receiveWakeable(waitCtx)
		if woken {
			continue
		}
		if err != nil {
			if ctx.Err() != nil && stop == nil && errors.Is(err, ctx.Err()) {
				continue // Re-arm the read with the bounded interrupt context.
			}
			if abortReason != "" {
				return executor.Result{Status: executor.Failed, Reason: abortReason}, nil
			}
			return executor.Result{}, err
		}
		if f.Method != nil {
			ran = ran || s.turn == "" && (strings.HasPrefix(*f.Method, "turn/") || strings.HasPrefix(*f.Method, "item/"))
			permission, err := s.answer(waitCtx, f)
			if err != nil {
				return executor.Result{}, err
			}
			if !tracked(f, permission) {
				continue
			}
			if s.turn == "" {
				earlyBytes += size
				// One echo of the prompt may arrive before the reply.
				if len(early) >= maxEarly || earlyBytes > MaxFrameBytes {
					return executor.Result{}, errors.New("Codex early notification buffer exceeded")
				}
				early = append(early, earlyEvent{f, permission})
				continue
			}
			result, done, evErr := s.event(f, permission, ctx.Err())
			if errors.Is(evErr, executor.ErrUnshowableAsk) {
				triggerAbort(executor.UnshowableAsk)
				continue
			}
			if evErr != nil {
				return executor.Result{}, evErr
			}
			if done {
				s.reconcileSteerOnTurnEnd()
				s.turn = ""
				if abortReason != "" {
					return executor.Result{Status: executor.Failed, Reason: abortReason}, nil
				}
				if result.Status != executor.Completed {
					s.stopQuestions()
					return result, nil
				}
				// Continue loop: handles queued answers, open questions, or final completion.
			}
			continue
		}
		id, _ := rpcID(f.ID)
		switch {
		case id == s.pendingTurnID && s.turn == "":
			s.pendingTurnID = ""
			var started struct {
				Turn turnState
			}
			if err := s.decodeReply(f, &started); err != nil {
				// Only an error with nothing of a turn before it shows that none ran.
				if !ran && object(f.Error, &struct{}{}) {
					return executor.Result{}, turnRefused
				}
				return executor.Result{}, err
			}
			if strings.TrimSpace(started.Turn.ID) == "" || started.Turn.Status != "inProgress" {
				return executor.Result{}, errProtocol
			}
			s.turn = started.Turn.ID
			if stop == nil {
				waitCtx = ctx
			}
			for _, early := range early {
				result, done, evErr := s.event(early.frame, early.permission, ctx.Err())
				if errors.Is(evErr, executor.ErrUnshowableAsk) {
					triggerAbort(executor.UnshowableAsk)
					break
				}
				if evErr != nil {
					return executor.Result{}, evErr
				}
				if done {
					s.reconcileSteerOnTurnEnd()
					s.turn = ""
					if abortReason != "" {
						return executor.Result{Status: executor.Failed, Reason: abortReason}, nil
					}
					if result.Status != executor.Completed {
						s.stopQuestions()
						return result, nil
					}
					break
				}
			}
			early = nil
		case s.pendingSteer != nil && id == s.pendingSteer.reqID:
			st := s.pendingSteer
			s.pendingSteer = nil
			if len(f.Error) != 0 {
				// Refused: the turn has ended or takes no input. Keep it for the next one.
				s.queuedAnswers = append([]string{st.text}, s.queuedAnswers...)
				s.noSteer = true
			}
		case id == s.pendingInterrupt && interruptSent && !acknowledged:
			var ack struct{}
			if err := s.decodeReply(f, &ack); err != nil {
				return executor.Result{}, err
			}
			acknowledged = true
			s.emit(executor.Event{Kind: executor.Acknowledged})
		}
	}
}

func tracked(f frame, permission bool) bool {
	switch *f.Method {
	case "turn/completed", "item/completed", "error":
		return f.ID == nil
	default:
		return permission
	}
}

type turnState struct {
	Error  json.RawMessage
	ID     string
	Status string
}

func (s *state) event(f frame, permission bool, cause error) (executor.Result, bool, error) {
	var params struct {
		ThreadID string
		TurnID   string
		Turn     turnState
		Item     json.RawMessage
		Error    json.RawMessage
	}
	if !object(f.Params, &params) || strings.TrimSpace(params.ThreadID) == "" {
		return executor.Result{}, false, errProtocol
	}
	if params.ThreadID != s.thread {
		return executor.Result{}, false, nil
	}
	turn := params.TurnID
	if *f.Method == "turn/completed" {
		turn = params.Turn.ID
	}
	if strings.TrimSpace(turn) == "" {
		return executor.Result{}, false, errProtocol
	}
	if turn != s.turn {
		return executor.Result{}, false, nil
	}
	if permission {
		id, _ := rpcID(f.ID)
		s.emit(executor.Event{Kind: executor.PermissionRequested, RequestID: id, Text: "Codex permission request declined"})
		return executor.Result{}, false, nil
	}
	switch *f.Method {
	case "error":
		s.failure = providerMessage(params.Error)
		// Decoded apart from params: an odd willRetry must not fail the turn.
		var retry struct{ WillRetry *bool }
		if json.Unmarshal(f.Params, &retry) == nil && retry.WillRetry != nil && !*retry.WillRetry {
			s.errorInfo = errorInfo(params.Error)
		}
		s.emit(executor.Event{Kind: executor.Diagnostic, Text: "Codex reported a turn error"})
	case "item/completed":
		var item struct {
			ID, Type, Phase string
			Text            *string
			// The shape of these differs between item types.
			Questions, Content json.RawMessage
		}
		if !object(params.Item, &item) || item.Type == "" {
			return executor.Result{}, false, errProtocol
		}
		if item.Type == "userMessage" {
			var parts []struct{ Type, Text string }
			_ = json.Unmarshal(item.Content, &parts) // Only used to recognize a steered answer.
			for _, part := range parts {
				if part.Type == "text" && part.Text != "" {
					s.turnUserTexts = append(s.turnUserTexts, part.Text)
				}
			}
			return executor.Result{}, false, nil
		}
		var questions []struct {
			Title   string
			Options []string
		}
		if item.Type == "agentMessage" && len(item.Questions) > 0 && json.Unmarshal(item.Questions, &questions) != nil {
			return executor.Result{}, false, errProtocol
		}
		if len(questions) > 0 {
			s.sawQuestionInTurn = true
			if s.ask == nil {
				return executor.Result{}, false, nil
			}
			qs := make([]executor.Question, len(questions))
			for i, q := range questions {
				opts := make([]executor.QuestionOption, len(q.Options))
				for j, opt := range q.Options {
					opts[j] = executor.QuestionOption{Label: opt}
				}
				qs[i] = executor.Question{Question: q.Title, Options: opts}
			}
			reqID := item.ID
			if strings.TrimSpace(reqID) == "" {
				reqID = "q-" + strconv.Itoa(s.nextReqID())
			}
			if err := s.startInquiry(executor.Inquiry{RequestID: reqID, Questions: qs}); err != nil {
				return executor.Result{}, false, err
			}
			return executor.Result{}, false, nil
		}
		if item.Type == "agentMessage" && item.Phase == "final_answer" {
			if item.Text == nil || strings.TrimSpace(*item.Text) == "" {
				if s.sawQuestionInTurn {
					return executor.Result{}, false, nil
				}
				return executor.Result{}, false, errProtocol
			}
			if strings.TrimSpace(item.ID) == "" {
				return executor.Result{}, false, errProtocol
			}
			// An agent that asked can answer once before and once after the reply.
			if !s.sawQuestionInTurn && s.finalID != "" && (s.finalID != item.ID || s.finalText != *item.Text) {
				return executor.Result{}, false, errors.New("ambiguous Codex final answer")
			}
			s.finalID, s.finalText = item.ID, *item.Text
		}
	case "turn/completed":
		status := executor.Status(params.Turn.Status)
		switch status {
		case executor.Completed, executor.Failed, executor.Interrupted:
		default:
			return executor.Result{}, false, errProtocol
		}
		switch {
		case errors.Is(cause, context.DeadlineExceeded):
			return executor.Result{Status: executor.Failed, Reason: "Codex turn timed out"}, true, nil
		case status == executor.Completed:
			if errors.Is(cause, context.Canceled) {
				return executor.Result{Status: executor.Cancelled, Reason: "Codex completed after cancellation"}, true, nil
			}
			return executor.Result{Status: executor.Completed, FinalResponse: s.finalText}, true, nil
		case status == executor.Failed:
			if msg := providerMessage(params.Turn.Error); msg != "" {
				s.failure = msg
			}
			info := errorInfo(params.Turn.Error)
			if info == nil {
				info = s.errorInfo
			}
			return executor.Result{Status: executor.Failed, Reason: "Codex turn failed",
				UsageLimit: executor.UsageLimit{Kind: limitKind(info)}}, true, nil
		default:
			return executor.Result{Status: executor.Interrupted, Reason: "Codex turn interrupted"}, true, nil
		}
	}
	return executor.Result{}, false, nil
}
