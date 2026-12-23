package claude

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

const (
	initLine = `{"type":"system","subtype":"init","session_id":"s","tools":[],"mcp_servers":[],"skills":[]}`
	delta    = `{"type":"stream_event","session_id":"s","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"part"}}}`
	partial  = `{"type":"assistant","session_id":"s","message":{"content":[{"type":"text","text":"intermediate"}]}}`
	final    = `{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":" Δ\r\n "}`
	failure  = `{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"` + secret + `"}`
	ack      = `{"type":"control_response","response":{"subtype":"success","request_id":"stop-1"}}`
	request  = `{"type":"control_request","request_id":"permission-7","request":{"subtype":"can_use_tool","tool_name":"Write","input":"` + secret + `"}}`
)

func play(code *int, err error, lines ...string) fakeTransport {
	return fakeTransport{run: func(_ Request, consume func([]byte) bool) (*int, error) {
		for _, line := range lines {
			consume([]byte(line))
		}
		return code, err
	}}
}

func TestOnlyMatchingFinalSuppliesOutput(t *testing.T) {
	stale := strings.ReplaceAll(failure, `"s"`, `"old"`)
	events, err := record(t, t.Context(), play(new(int), nil, initLine, delta, partial, stale, final))
	if err != nil {
		t.Fatal(err)
	}
	got := terminal(t, events, 0, executor.Completed)
	if got.FinalResponse != " Δ\r\n " {
		t.Fatalf("final text changed: %q", got.FinalResponse)
	}
	var text []string
	for _, e := range events {
		if e.Kind == executor.PartialText {
			text = append(text, e.Text)
		}
	}
	if !slices.Equal(text, []string{"part", "intermediate"}) {
		t.Fatalf("partial events = %q", text)
	}
}

func TestStreamDeltasFollowedByFullAssistantBlockDeduplicates(t *testing.T) {
	d1 := `{"type":"stream_event","session_id":"s","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello "}}}`
	d2 := `{"type":"stream_event","session_id":"s","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"world\nsecond"}}}`
	full := `{"type":"assistant","session_id":"s","message":{"content":[{"type":"text","text":"hello world\nsecond"}]}}`
	events, err := record(t, t.Context(), play(new(int), nil, initLine, d1, d2, full, final))
	if err != nil {
		t.Fatal(err)
	}
	var text []string
	for _, e := range events {
		if e.Kind == executor.PartialText {
			text = append(text, e.Text)
		}
	}
	if !slices.Equal(text, []string{"hello ", "world\nsecond"}) {
		t.Fatalf("partial events = %q, want deltas only without duplicate full block", text)
	}
}

// Redacted Claude 2.1.353 frame shape recorded in M7.10, section 4.
const denied = `{"type":"system","subtype":"permission_denied","session_id":"s","message":"[redacted outside target]"}`

func TestSystemPermissionDenied(t *testing.T) {
	events, err := record(t, t.Context(), play(new(int), nil, initLine, denied, final))
	if err != nil {
		t.Fatal(err)
	}
	got := terminal(t, events, 0, executor.Failed)
	if got.Reason != "Claude Code tool permission denied" || got.FinalResponse != "" ||
		len(events) != 4 || events[1].Kind != executor.Diagnostic || events[1].Text != got.Reason {
		t.Fatalf("unexpected denial events: %+v", events)
	}
}

// Claude Code adds system lines with fields of any shape, also in mid-run.
func TestSystemLinesAreSkipped(t *testing.T) {
	const (
		// As 2.1.357 prints it with --safe-mode.
		invalidate = `{"type":"system","subtype":"ui_invalidate","event":"ui.render","uuid":"u","session_id":"s","written_at":"2026-01-01T00:00:00.000Z"}`
		unknown    = `{"type":"system","subtype":"new","session_id":7,"message":"text","request":[],"result":{},"is_error":"no"}`
	)
	events, err := record(t, t.Context(), play(new(int), nil, initLine, invalidate, unknown, final))
	if err != nil {
		t.Fatal(err)
	}
	terminal(t, events, 0, executor.Completed)
	events, err = record(t, t.Context(), play(new(int), nil, initLine, invalidate, denied, unknown, final))
	if err != nil || terminal(t, events, 0, executor.Failed).Reason != permissionDenied {
		t.Fatal(events, err)
	}
	// More lines are wanted until a result or a block, and not after.
	for name, end := range map[string]string{"result": final, "block": request} {
		stream := turn{ctx: t.Context(), send: func(executor.Event) {}}
		for i, step := range []struct {
			line string
			more bool
		}{{invalidate, true}, {initLine, true}, {unknown, true}, {end, false}, {invalidate, false}, {unknown, false}} {
			if stream.consume([]byte(step.line)) != step.more || stream.invalid {
				t.Fatal(name, i)
			}
		}
	}
}

func TestPermissionAfterResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		tail   string
		reject bool
	}{
		{"sessionless request", request, true},
		{"late denial", denied, true},
		{"unrelated denial", strings.Replace(denied, `"s"`, `"old"`, 1), false},
		{"matching session request", strings.Replace(request, "{", `{"session_id":"s",`, 1), true},
		{"unrelated session request", strings.Replace(request, "{", `{"session_id":"old",`, 1), false},
		{"trailing metadata", `{"type":"rate_limit_event","session_id":"s"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := record(t, t.Context(), play(new(int), nil, initLine, final, tc.tail))
			if !tc.reject {
				if err != nil {
					t.Fatal(err)
				}
				if got := terminal(t, events, 0, executor.Completed); got.FinalResponse != " Δ\r\n " {
					t.Fatalf("final text changed: %q", got.FinalResponse)
				}
				if len(events) != 3 {
					t.Fatalf("tail emitted unexpected events: %+v", events)
				}
				return
			}
			if err == nil {
				t.Fatal("late permission request did not invalidate the result")
			}
			if !slices.ContainsFunc(events, func(e executor.Event) bool {
				return e.Kind == executor.PermissionRequested || e.Kind == executor.Diagnostic
			}) {
				t.Fatal("late permission request was not surfaced")
			}
			if slices.ContainsFunc(events, func(e executor.Event) bool { return e.Kind == executor.Terminal }) {
				t.Fatal("invalid stream emitted a terminal result")
			}
		})
	}
}

func TestUnresolvedStreams(t *testing.T) {
	for name, transport := range map[string]fakeTransport{
		"partial only":          play(new(int), nil, initLine, partial),
		"denial without result": play(new(int), nil, initLine, denied),
		"malformed denial":      play(new(int), nil, initLine, `{"type":"system","subtype":"permission_denied","message":{}}`, final),
		"assistant string":      play(new(int), nil, initLine, strings.Replace(denied, "system", "assistant", 1), final),
		"wrong session":         play(new(int), nil, initLine, strings.ReplaceAll(final, `"s"`, `"old"`)),
		"bad JSON":              play(new(int), nil, initLine, secret, final),
		"oversize":              play(new(int), nil, initLine, strings.Repeat(" ", MaxLineBytes)+partial, final),
		"oversize first":        play(new(int), nil, strings.Repeat(" ", MaxLineBytes)+`{"type":"system","subtype":"x"}`, initLine, final),
		"no error flag":         play(new(int), nil, initLine, strings.Replace(final, `"is_error":false,`, "", 1)),
		"missing session":       play(new(int), nil, initLine, strings.Replace(final, `"session_id":"s",`, "", 1)),
		"duplicate":             play(new(int), nil, initLine, final, final),
		"conflict":              play(new(int), nil, initLine, final, failure),
		"malformed tail":        play(new(int), nil, initLine, final, "{"),
		"lost exit":             play(nil, nil, initLine, final),
		"cleanup failure":       play(new(int), errors.New(secret), initLine, final),
	} {
		t.Run(name, func(t *testing.T) {
			events, err := record(t, t.Context(), transport)
			if err == nil {
				t.Fatal("missing adapter error")
			}
			for _, e := range events {
				if e.Kind == executor.Terminal {
					t.Fatal("unresolved stream emitted a terminal result")
				}
			}
		})
	}
}

func TestFailedTurns(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  int
		lines []string
	}{
		{"nonzero exit", 2, []string{final}},
		{"provider error", 1, []string{ack, failure}},
		{"empty response", 0, []string{strings.Replace(final, "Δ", "", 1)}},
		{"unanswered permission", 0, []string{request, final}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events, err := record(t, t.Context(), play(&tc.code, nil, append([]string{initLine}, tc.lines...)...))
			if err != nil {
				t.Fatal(err)
			}
			terminal(t, events, tc.code, executor.Failed)
			for _, e := range events {
				if e.Kind == executor.Acknowledged {
					t.Fatal("unsolicited acknowledgement")
				}
			}
			if tc.lines[0] == request && (events[1].Kind != executor.PermissionRequested || events[1].RequestID != "permission-7") {
				t.Fatal("lost permission request ID")
			}
		})
	}
}

func TestUncertainCleanupWithholdsCompletion(t *testing.T) {
	events, err := record(t, t.Context(), play(new(int),
		errors.Join(executor.ErrCleanup, errors.New(secret)), initLine, final))
	if !errors.Is(err, executor.ErrCleanup) {
		t.Fatal("cleanup uncertainty was lost")
	}
	if slices.ContainsFunc(events, func(e executor.Event) bool { return e.Kind == executor.Terminal }) {
		t.Fatal("unconfirmed cleanup emitted a terminal result")
	}
}

func TestDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		events, err := record(t, ctx, fakeTransport{run: func(_ Request, line func([]byte) bool) (*int, error) {
			line([]byte(initLine))
			line([]byte(final))
			<-ctx.Done()
			return new(int), nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		got := terminal(t, events, 0, executor.Failed)
		if got.Reason != "Claude Code timed out" {
			t.Fatalf("wrong timeout reason: %s", got.Reason)
		}
	})
}

func TestInterrupt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		end    string
		status executor.Status
	}{
		{"ack alone", "", ""},
		{"error after acknowledgement", failure, executor.Interrupted},
		{"late success", final, executor.Cancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events, err := record(t, ctx, fakeTransport{run: func(_ Request, line func([]byte) bool) (*int, error) {
				line([]byte(initLine))
				cancel()
				line([]byte(strings.Replace(ack, "stop-1", "unrelated", 1)))
				line([]byte(ack))
				line([]byte(partial))
				if tc.end != "" {
					line([]byte(tc.end))
				}
				return new(int), nil
			}})
			if len(events) < 4 || events[1].Kind != executor.Acknowledged || events[1].RequestID != "stop-1" ||
				events[2].Kind != executor.PartialText || events[3].Kind != executor.ProcessExited {
				t.Fatalf("incorrect interrupt sequence: %+v", events)
			}
			if tc.end == "" {
				if err == nil || len(events) != 4 {
					t.Fatal("acknowledgement completed an attempt")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			terminal(t, events, 0, tc.status)
		})
	}
}
