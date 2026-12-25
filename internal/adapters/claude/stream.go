package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/executor"
)

// MaxLineBytes is also the framing limit for the injected stdout reader.
const MaxLineBytes = 1 << 20

type frame struct {
	Type      string
	Subtype   string
	SessionID string `json:"session_id"`
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype string
		Tool    string `json:"tool_name"`
		Input   json.RawMessage
		Server  struct{ Name string } `json:"mcp_server"`
	}
	Response struct {
		Subtype   string
		RequestID string `json:"request_id"`
	}
	Message json.RawMessage
	Event   struct {
		Type  string
		Delta struct{ Type, Text string }
	}
	Result   string
	Errors   json.RawMessage
	IsError  *bool             `json:"is_error"`
	NumTurns *int              `json:"num_turns"`
	Stop     string            `json:"stop_reason"`
	Denials  []json.RawMessage `json:"permission_denials"`
}

// Fixed reasons for a run that cannot be checked before the agent starts.
const (
	unexpectedStart = "Claude Code offered tools, MCP servers, skills or commands that this step does not allow"
	missingStart    = "Claude Code did not report its tools before it started"
)

type turn struct {
	// tools and servers are what the first frame may list.
	tools, servers []string
	keep           bool
	from           string
	inquiries      int
	// refused ends the attempt with this reason and stops the process.
	refused string

	permission       func(frame) []byte
	reply            []byte
	ctx              context.Context
	send             func(executor.Event)
	session          string
	result           *executor.Result
	failure          string
	invalid          bool
	blocked          bool
	denied           bool
	acknowledged     bool
	streamed         string
	streamedOverflow bool
	resetsAt         int64 // Of the last rejected rate limit event.
}

func (t *turn) reject() bool {
	t.invalid = true
	t.send(executor.Event{Kind: executor.Diagnostic, Text: "Invalid Claude Code stream"})
	return false
}

func (t *turn) refuse(reason string) bool {
	t.refused = reason
	t.invalid = true
	return false
}

func (t *turn) consume(line []byte) bool {
	if t.invalid {
		return false
	}
	if len(line) > MaxLineBytes || !utf8.Valid(line) {
		return t.reject()
	}
	// Claude Code adds system lines with fields of any shape, so only the type is
	// read, except for the first frame and, after it, a denied permission.
	var head struct{ Type, Subtype string }
	if json.Unmarshal(line, &head) == nil && head.Type == "system" && head.Subtype != "init" &&
		(t.session == "" || head.Subtype != "permission_denied") {
		return t.result == nil && !t.blocked
	}
	var f frame
	if json.Unmarshal(line, &f) != nil || f.Type == "" {
		return t.reject()
	}
	denial := f.Type == "system" && f.Subtype == "permission_denied"
	var message struct{ Content json.RawMessage }
	if denial {
		var text string
		if json.Unmarshal(f.Message, &text) != nil || strings.TrimSpace(text) == "" {
			return t.reject()
		}
	} else if len(f.Message) > 0 && json.Unmarshal(f.Message, &message) != nil {
		return t.reject()
	}
	if f.Type == "system" && f.Subtype == "init" {
		if t.session != "" || strings.TrimSpace(f.SessionID) == "" {
			return t.reject()
		}
		if (t.keep || t.from != "") && !executor.ValidSessionID(f.SessionID) {
			return t.reject()
		}
		if t.from != "" && f.SessionID == t.from {
			return t.refuse("Claude Code reused the source session instead of forking")
		}
		if !t.expected(line) {
			return t.refuse(unexpectedStart)
		}
		t.session = f.SessionID
		t.send(executor.Event{Kind: executor.Activity})
		return true
	}
	// Control frames in the capture lack session IDs. They belong to the
	// dedicated pipes for this attempt. Other sessions cannot supply a result.
	if t.session == "" {
		if t.from != "" && f.Type == "result" && f.IsError != nil && *f.IsError && f.NumTurns != nil && *f.NumTurns == 0 {
			msg := resultErrorText(f)
			if strings.Contains(msg, "No conversation found with session ID") {
				return t.refuse(executor.SessionUnavailable)
			}
			if msg != "" {
				t.failure = msg
				return false
			}
		}
		return t.refuse(missingStart)
	}
	if f.SessionID != "" && f.SessionID != t.session {
		return t.result == nil && !t.blocked
	}
	if t.result != nil {
		// A permission request on this turn contradicts its final result.
		if denial || f.Type == "result" || (f.Type == "control_request" && f.Request.Subtype == "can_use_tool") {
			return t.reject()
		}
		return false
	}
	switch f.Type {
	case "system":
		if denial && !t.denied {
			t.denied = true
			t.send(executor.Event{Kind: executor.Diagnostic, Text: permissionDenied})
		}
	case "control_request":
		if f.Request.Subtype != "can_use_tool" {
			return t.reject()
		}
		if t.permission != nil && strings.TrimSpace(f.RequestID) != "" {
			t.reply = t.permission(f)
			return true
		}
		t.blocked = true
		t.send(executor.Event{Kind: executor.PermissionRequested, RequestID: f.RequestID, Text: "Claude Code requested tool permission"})
	case "control_response":
		if !t.acknowledged && t.ctx.Err() != nil && f.Response.RequestID == "stop-1" && f.Response.Subtype == "success" {
			t.acknowledged = true
			t.send(executor.Event{Kind: executor.Acknowledged, RequestID: f.Response.RequestID})
		}
	case "assistant":
		var content []struct{ Type, Text string }
		if f.SessionID == "" || json.Unmarshal(message.Content, &content) != nil {
			return t.reject()
		}
		for _, block := range content {
			if block.Type != "text" || block.Text == "" {
				continue
			}
			// Skip or trim text already streamed via content_block_delta.
			if !t.streamedOverflow && t.streamed != "" {
				if strings.HasPrefix(t.streamed, block.Text) {
					t.streamed = t.streamed[len(block.Text):]
					continue
				}
				if strings.HasPrefix(block.Text, t.streamed) {
					rem := block.Text[len(t.streamed):]
					t.streamed = ""
					if rem != "" {
						t.send(executor.Event{Kind: executor.PartialText, Text: rem})
					}
					continue
				}
				t.streamed = ""
			}
			t.streamedOverflow = false
			t.send(executor.Event{Kind: executor.PartialText, Text: block.Text})
		}
	case "stream_event":
		if f.SessionID == "" {
			return t.reject()
		}
		d := f.Event.Delta
		if f.Event.Type == "content_block_delta" && d.Type == "text_delta" && d.Text != "" {
			if !t.streamedOverflow {
				if len(t.streamed)+len(d.Text) <= MaxLineBytes {
					t.streamed += d.Text
				} else {
					t.streamed = ""
					t.streamedOverflow = true
				}
			}
			t.send(executor.Event{Kind: executor.PartialText, Text: d.Text})
		}
	case "rate_limit_event":
		t.rateLimit(line)
	case "result":
		if f.SessionID == "" || f.IsError == nil || f.Subtype == "" {
			return t.reject()
		}
		result := t.decodeResult(f, line)
		t.result = &result
		return false
	}
	return !t.blocked
}

const permissionDenied = "Claude Code tool permission denied"

// rateLimit and usageLimit decode apart from frame: a field of an unexpected
// type means that nothing is known, not that the stream is invalid.
func (t *turn) rateLimit(line []byte) {
	var event struct {
		Info struct {
			Status   string
			ResetsAt int64
		} `json:"rate_limit_info"`
	}
	// The error is ignored on purpose: a rejected event with a malformed time
	// still replaces the earlier one, and leaves the time unknown.
	_ = json.Unmarshal(line, &event)
	if event.Info.Status == "rejected" {
		t.resetsAt = event.Info.ResetsAt
	}
}

func (t *turn) usageLimit(line []byte) executor.UsageLimit {
	var result struct {
		Status int    `json:"api_error_status"`
		Code   string `json:"api_error"`
	}
	var limit executor.UsageLimit
	if json.Unmarshal(line, &result) != nil {
		return limit
	}
	switch {
	case result.Code == "usage_limit_reached" && result.Status == 429:
		limit.Kind = executor.LimitUsage
	case result.Code == "credits_required":
		limit.Kind = executor.LimitCredits
	default:
		return limit
	}
	limit.ResetsAt = executor.ResetTime(t.resetsAt, time.Now())
	return limit
}

func (t *turn) decodeResult(f frame, line []byte) executor.Result {
	switch {
	case t.denied:
		return executor.Result{Status: executor.Failed, Reason: permissionDenied}
	case len(f.Denials) != 0 || t.blocked:
		const reason = "Claude Code tool permission denied or unanswered"
		t.send(executor.Event{Kind: executor.Diagnostic, Text: reason})
		return executor.Result{Status: executor.Failed, Reason: reason}
	case *f.IsError && f.Subtype == "error_during_execution" && t.acknowledged:
		return executor.Result{Status: executor.Interrupted, Reason: "Claude Code interrupted"}
	case *f.IsError || f.Subtype != "success":
		var messages []string
		if json.Unmarshal(f.Errors, &messages) == nil && len(messages) > 0 {
			t.failure = strings.TrimSpace(messages[0])
		}
		if t.failure == "" && *f.IsError {
			t.failure = strings.TrimSpace(f.Result)
		}
		result := executor.Result{Status: executor.Failed, Reason: "Claude Code reported failure"}
		if *f.IsError {
			result.UsageLimit = t.usageLimit(line)
		}
		return result
	case strings.TrimSpace(f.Result) == "" || (f.Stop != "" && f.Stop != "end_turn"):
		return executor.Result{Status: executor.Failed, Reason: "Claude Code returned an incomplete response"}
	default:
		return executor.Result{Status: executor.Completed, FinalResponse: f.Result}
	}
}

func resultErrorText(f frame) string {
	var messages []string
	if json.Unmarshal(f.Errors, &messages) == nil && len(messages) > 0 {
		if msg := strings.TrimSpace(messages[0]); msg != "" {
			return msg
		}
	}
	if f.IsError != nil && *f.IsError {
		return strings.TrimSpace(f.Result)
	}
	return ""
}

func (t *turn) answerQuestion(ctx context.Context, a executor.Attempt, f frame) []byte {
	t.inquiries++
	if t.inquiries > executor.MaxInquiriesPerAttempt {
		t.refuse(executor.UnshowableAsk)
		return response(f.RequestID, denial())
	}
	var rawInput map[string]json.RawMessage
	if json.Unmarshal(f.Request.Input, &rawInput) != nil || rawInput == nil {
		t.refuse(executor.UnshowableAsk)
		return response(f.RequestID, denial())
	}
	var questions []executor.Question
	if json.Unmarshal(rawInput["questions"], &questions) != nil {
		t.refuse(executor.UnshowableAsk)
		return response(f.RequestID, denial())
	}
	inq := executor.Inquiry{RequestID: f.RequestID, Questions: questions}
	if executor.ValidateInquiry(inq) != nil {
		t.refuse(executor.UnshowableAsk)
		return response(f.RequestID, denial())
	}
	answers, err := a.Ask(ctx, inq)
	if err != nil {
		switch {
		case errors.Is(err, executor.ErrUnanswered):
			t.refuse(executor.Unanswered)
		case errors.Is(err, executor.ErrUnshowableAsk):
			t.refuse(executor.UnshowableAsk)
		case ctx.Err() != nil:
			// Let context cancellation or timeout end as for a waiting permission.
		default:
			t.refuse(executor.Unanswered)
		}
		return response(f.RequestID, denial())
	}
	if len(answers) != len(inq.Questions) {
		t.refuse(executor.Unanswered)
		return response(f.RequestID, denial())
	}
	answerMap := make(map[string]string, len(inq.Questions))
	for i, q := range inq.Questions {
		answerMap[q.Question] = answers[i]
	}
	encoded, err := json.Marshal(answerMap)
	if err != nil {
		t.refuse(executor.UnshowableAsk)
		return response(f.RequestID, denial())
	}
	rawInput["answers"] = encoded
	return response(f.RequestID, map[string]any{"behavior": "allow", "updatedInput": rawInput})
}

func (t *turn) outcome(exit int) executor.Result {
	switch {
	case t.ctx.Err() == context.DeadlineExceeded:
		return executor.Result{Status: executor.Failed, Reason: "Claude Code timed out"}
	case t.result.Status != executor.Completed:
		return *t.result
	case t.ctx.Err() != nil:
		return executor.Result{Status: executor.Cancelled, Reason: "Claude Code cancelled"}
	case exit != 0:
		return executor.Result{Status: executor.Failed, Reason: "Claude Code exited unsuccessfully"}
	default:
		res := *t.result
		if t.keep {
			res.Session = t.session
		}
		return res
	}
}
