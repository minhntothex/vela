package claude

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestClaudeAskUserQuestion(t *testing.T) {
	zero := 0
	initWithAsk := `{"type":"system","subtype":"init","session_id":"s1","tools":["AskUserQuestion"],"mcp_servers":[],"skills":[],"slash_commands":[]}`
	askFrame := `{"type":"control_request","request_id":"req-q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which env?","header":"Env","options":[{"label":"dev","description":"Dev"},{"label":"prod","description":"Prod"}],"multiSelect":true}]}}}`
	doneFrame := `{"type":"result","subtype":"success","session_id":"s1","is_error":false,"result":"answered","stop_reason":"end_turn"}`

	// 1. Answered question (multi-select comma+space) at ReadOnly level; never calls permission Ask.
	var gotArgs []string
	var sentReply []byte
	permCalled := false
	a := Adapter{
		Level: ReadOnly,
		Ask: func(context.Context, executor.AttemptKey, string, string) bool {
			permCalled = true
			return false
		},
		Transport: fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
			gotArgs = slices.Clone(r.Args)
			line([]byte(initWithAsk))
			line([]byte(askFrame))
			sentReply = r.Reply()
			line([]byte(doneFrame))
			return &zero, nil
		}},
	}
	att := attempt
	att.Ask = func(_ context.Context, inq executor.Inquiry) ([]string, error) {
		if inq.RequestID != "req-q1" || len(inq.Questions) != 1 || inq.Questions[0].Question != "Which env?" || !inq.Questions[0].MultiSelect {
			t.Fatalf("unexpected inquiry: %+v", inq)
		}
		return []string{"dev, prod"}, nil
	}
	var term executor.Result
	if err := a.Run(t.Context(), att, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if permCalled {
		t.Fatal("AskUserQuestion routed to permission Ask")
	}
	if term.Status != executor.Completed || term.FinalResponse != "answered" {
		t.Fatalf("term = %+v", term)
	}
	toolsIdx := slices.Index(gotArgs, "--tools")
	if toolsIdx < 0 || gotArgs[toolsIdx+1] != "AskUserQuestion" {
		t.Fatalf("args = %v", gotArgs)
	}
	var reply struct {
		Response struct {
			Response struct {
				Behavior     string `json:"behavior"`
				UpdatedInput struct {
					Answers map[string]string `json:"answers"`
				} `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal(sentReply, &reply); err != nil {
		t.Fatalf("unmarshal reply %q: %v", sentReply, err)
	}
	if reply.Response.Response.Behavior != "allow" || reply.Response.Response.UpdatedInput.Answers["Which env?"] != "dev, prod" {
		t.Fatalf("unexpected reply: %s", sentReply)
	}

	// 2. ErrUnanswered -> fixed reason No one answered.
	attUnans := attempt
	attUnans.Ask = func(context.Context, executor.Inquiry) ([]string, error) {
		return nil, executor.ErrUnanswered
	}
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		line([]byte(initWithAsk))
		line([]byte(askFrame))
		if !r.Stop() {
			t.Fatal("expected Stop() after refusal")
		}
		return &zero, nil
	}}
	if err := a.Run(t.Context(), attUnans, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason != executor.Unanswered {
		t.Fatalf("unanswered term = %+v", term)
	}

	// 3. Unshowable question (duplicate texts) -> fixed reason.
	dupFrame := `{"type":"control_request","request_id":"req-q2","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Same?"},{"question":"Same?"}]}}}`
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		line([]byte(initWithAsk))
		line([]byte(dupFrame))
		return &zero, nil
	}}
	if err := a.Run(t.Context(), att, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason != executor.UnshowableAsk {
		t.Fatalf("unshowable term = %+v", term)
	}

	// 4. Without Ask: AskUserQuestion is never added to --tools.
	var noAskArgs []string
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		noAskArgs = slices.Clone(r.Args)
		line([]byte(`{"type":"system","subtype":"init","session_id":"s1","tools":[],"mcp_servers":[],"skills":[],"slash_commands":[]}`))
		line([]byte(doneFrame))
		return &zero, nil
	}}
	if err := a.Run(t.Context(), attempt, func(executor.Event) {}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(noAskArgs, " "), "AskUserQuestion") {
		t.Fatalf("AskUserQuestion leaked when Ask is nil: %v", noAskArgs)
	}
}
