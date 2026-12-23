package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

func TestUnresolvedStreams(t *testing.T) {
	const startError = `{"id":2,"error":{"code":-32603,"message":"secret"}}`
	cases := []struct {
		name string
		in   []string
	}{
		{"disconnect", []string{started, final}},
		{"bad JSON", []string{started, `{"method":"turn/completed"`}},
		{"missing thread", []string{started, strings.Replace(completed, `"threadId":"T",`, "", 1)}},
		{"missing turn", []string{started, strings.Replace(completed, `"id":"U",`, "", 1)}},
		{"unknown status", []string{started, final, strings.Replace(completed, `"status":"completed"`, `"status":"idle"`, 1)}},
		{"wrong thread", []string{started, final, strings.Replace(completed, `"T"`, `"other"`, 1)}},
		{"wrong turn", []string{started, final, strings.Replace(completed, `"U"`, `"other"`, 1)}},
		{"commentary only", []string{started, strings.Replace(final, "final_answer", "commentary", 1), completed}},
		{"blank final ID", []string{started, strings.Replace(final, `"I"`, `" \t"`, 1), completed}},
		{"blank final text", []string{started, strings.Replace(final, `"VELA_OK"`, `"\n \u2003"`, 1), completed}},
		{"conflicting final", []string{started, final, strings.Replace(final, "VELA_OK", "secret", 1), completed}},
		{"malformed start reply", []string{`{"id":2,"result":{"turn":{}}}`}},
		{"null start error", []string{`{"id":2,"error":null}`}},
		{"start error after an item", []string{final, startError}},
		{"start error after an approval", []string{approval, startError}},
		{"start error after a turn notice", []string{`{"method":"turn/started","params":{"threadId":"T","turn":{"id":"U"}}}`, startError}},
		{"malformed ID", []string{`{"id":null,"result":{}}`}},
		{"long ID", []string{`{"id":"` + strings.Repeat("x", 256) + `","method":"anything"}`}},
		{"missing args", []string{started, `{"method":"turn/completed","params":null}`}},
		{"oversized frame", []string{strings.Repeat("x", MaxFrameBytes+1)}},
		{"buffer count", repeat(final, maxEarly+1)},
		{"buffer bytes", repeat(strings.Replace(final, "VELA_OK", strings.Repeat("x", MaxFrameBytes-1024), 1), 2)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &script{frames: append([]string{initialized, thread}, tc.in...)}
			events, err := run(t.Context(), attempt(t), s)
			if err == nil || strings.Contains(err.Error(), "secret") || !s.closed {
				t.Fatalf("err=%v closed=%t", err, s.closed)
			}
			for _, e := range events {
				if e.Kind == executor.Terminal {
					t.Fatal("unresolved stream produced a terminal result")
				}
			}
		})
	}
}

func repeat(message string, count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = message
	}
	return out
}

func TestCancellationRequiresMatchingTerminal(t *testing.T) {
	const ack = `{"id":3,"result":{}}`
	for _, tc := range []struct {
		name  string
		early bool
		after []string
		want  executor.Status
	}{
		{"after bind", false, []string{ack, ack, strings.Replace(interrupted, `"U"`, `"old"`, 1), interrupted}, executor.Interrupted},
		{"before bind", true, []string{ack, interrupted}, executor.Interrupted},
		{"ack then EOF", false, []string{ack}, ""},
		{"completed after cancel", false, []string{ack, final, completed}, executor.Cancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &script{frames: append([]string{initialized, thread, started}, tc.after...)}
			s.beforeRead = func(s *script, _ context.Context) {
				if (tc.early && len(s.frames) == len(tc.after)+1) || len(s.frames) == len(tc.after) {
					cancel()
				}
			}
			events, err := run(ctx, attempt(t), s)
			if len(s.sent) != 5 || s.sent[4].Method == nil || *s.sent[4].Method != "turn/interrupt" {
				t.Fatalf("interrupt missing, writes=%d, err=%v", len(s.sent), err)
			}
			var args map[string]string
			if json.Unmarshal(s.sent[4].Params, &args) != nil || args["threadId"] != "T" || args["turnId"] != "U" {
				t.Fatal("interrupt sent to wrong turn")
			}
			if len(events) == 0 || events[0].Kind != executor.Acknowledged {
				t.Fatal("missing interrupt acknowledgement")
			}
			if tc.want == "" {
				if len(events) != 1 || err == nil {
					t.Fatalf("ack or disconnect completed the attempt: %+v %v", events, err)
				}
			} else if err != nil || len(events) != 2 || events[1].Kind != executor.Terminal ||
				events[1].Result.Status != tc.want || events[1].Result.FinalResponse != "" {
				t.Fatalf("interrupt outcome %+v %v", events, err)
			}
		})
	}
}

func TestThreadWorkspaceEcho(t *testing.T) {
	a := attempt(t)
	other := t.TempDir()
	link := filepath.Join(t.TempDir(), "workspace-link")
	if err := os.Symlink(a.Workspace, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		outer, nested any
		ok            bool
	}{
		{"omitted", nil, nil, true},
		{"outer only", a.Workspace, nil, true},
		{"nested symlink", nil, link, true},
		{"both aliases", link, a.Workspace, true},
		{"conflicting outer", other, a.Workspace, false},
		{"conflicting nested", a.Workspace, other, false},
		{"relative", ".", nil, false},
		{"blank", nil, " ", false},
		{"null", json.RawMessage("null"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nested := map[string]any{"id": "T"}
			result := map[string]any{"thread": nested, "sandbox": map[string]string{"type": "readOnly"}, "approvalPolicy": "on-request"}
			if tc.outer != nil {
				result["cwd"] = tc.outer
			}
			if tc.nested != nil {
				nested["cwd"] = tc.nested
			}
			reply, err := json.Marshal(map[string]any{"id": 1, "result": result})
			if err != nil {
				t.Fatal(err)
			}
			const exact = " \r\nΔ answer\n "
			answer, _ := json.Marshal(exact)
			s := &script{frames: []string{initialized, string(reply), started, strings.Replace(final, `"VELA_OK"`, string(answer), 1), completed}}
			events, err := run(t.Context(), a, s)
			if tc.ok {
				if err != nil || len(s.sent) != 4 || len(events) != 1 || events[0].Result.FinalResponse != exact {
					t.Fatalf("dispatch or exact final text lost: %+v %v", events, err)
				}
			} else if err == nil || len(s.sent) != 3 || len(events) != 0 {
				t.Fatalf("invalid workspace dispatched: writes=%d events=%+v err=%v", len(s.sent), events, err)
			}
		})
	}
}

func TestDeadlineAfterTurnStart(t *testing.T) {
	const ack = `{"id":3,"result":{}}`
	for _, tc := range []struct {
		name, terminal string
		cleanupFailed  bool
	}{
		{"completed", completed, false},
		{"interrupted", interrupted, false},
		{"failed", failed, false},
		{"ack then EOF", "", false},
		{"cleanup failed", interrupted, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			s := &script{frames: []string{initialized, thread, started, ack}}
			if tc.terminal != "" {
				s.frames = append(s.frames, final, tc.terminal)
			}
			if tc.cleanupFailed {
				s.closeErr = errors.New("secret")
			}
			s.beforeRead = func(s *script, readCtx context.Context) {
				if readCtx == ctx && len(s.frames) > 0 && s.frames[0] == ack {
					<-readCtx.Done()
				}
			}
			events, err := run(ctx, attempt(t), s)
			if len(s.sent) != 5 || s.sent[4].Method == nil || *s.sent[4].Method != "turn/interrupt" ||
				len(events) == 0 || events[0].Kind != executor.Acknowledged {
				t.Fatalf("missing interrupt exchange, writes=%d events=%+v err=%v", len(s.sent), events, err)
			}
			if tc.terminal == "" || tc.cleanupFailed {
				if len(events) != 1 || !errors.Is(err, context.DeadlineExceeded) ||
					errors.Is(err, ErrCleanup) != tc.cleanupFailed {
					t.Fatalf("unresolved timeout: events=%+v err=%v", events, err)
				}
				return
			}
			want := executor.Result{Status: executor.Failed, Reason: "Codex turn timed out"}
			if err != nil || len(events) != 2 || events[1].Kind != executor.Terminal || events[1].Result != want {
				t.Fatalf("terminal timeout: events=%+v err=%v", events, err)
			}
		})
	}
}

func TestRejectPolicyAndUnsupportedInteraction(t *testing.T) {
	a := attempt(t)
	bad := &script{frames: []string{initialized, strings.Replace(thread, "readOnly", "workspaceWrite", 1)}}
	ev, err := run(t.Context(), a, bad)
	if err == nil || len(ev) != 0 || len(bad.sent) != 3 {
		t.Fatalf("unexpected dispatch: %+v %v", ev, err)
	}
	s := &script{frames: []string{initialized, thread, started,
		strings.ReplaceAll(approval, "commandExecution/requestApproval", "tool/requestUserInput"),
		strings.Replace(approval, `"id":0`, `"id":"0"`, 1), final, completed}, closeErr: errors.New("secret")}
	ev, err = run(t.Context(), a, s)
	if !errors.Is(err, ErrCleanup) || strings.Contains(err.Error(), "secret") || len(ev) != 1 ||
		ev[0].RequestID != "s:0" || len(s.sent) != 6 || len(s.sent[4].Error) == 0 ||
		string(s.sent[5].ID) != `"0"` || string(s.sent[5].Result) != `{"decision":"decline"}` {
		t.Fatalf("interaction or cleanup: events=%+v error=%v writes=%d", ev, err, len(s.sent))
	}
}
