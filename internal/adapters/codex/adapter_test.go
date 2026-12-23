package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

func TestWorkspaceWritePolicy(t *testing.T) {
	write := strings.Replace(thread, "readOnly", "workspaceWrite", 1)
	for _, reply := range []string{write, thread} {
		s := &script{frames: []string{initialized, reply, started, approval, final, completed}}
		a := Adapter{Transport: &transport{session: s}, WorkspaceWrite: true, ProjectInstructions: true, MCPServers: true, Skills: true}
		err := a.Run(t.Context(), attempt(t), func(executor.Event) {})
		if reply != thread {
			if err == nil || len(s.sent) != 3 {
				t.Fatal("accepted unsafe thread")
			}
			continue
		}
		if err != nil || len(s.sent) != 5 {
			t.Fatalf("write turn: %v", err)
		}
		for i, want := range map[int][]string{
			2: {`"sandbox":"read-only"`, `"approvalPolicy":"on-request"`},
			3: {`"sandboxPolicy":{"excludeSlashTmp":true,"excludeTmpdirEnvVar":true,"networkAccess":false,"type":"workspaceWrite","writableRoots":[]}`},
			4: {`"decision":"decline"`},
		} {
			data, _ := json.Marshal(s.sent[i])
			for _, part := range want {
				if !strings.Contains(string(data), part) {
					t.Fatalf("missing %s in %s", part, data)
				}
			}
		}
	}
}

type transport struct {
	session   *script
	probe     string
	probeErr  error
	workspace string
}

func (t *transport) Probe(context.Context) (string, []byte, error) {
	return "/bin/codex", []byte(t.probe), t.probeErr
}
func (t *transport) Open(_ context.Context, workspace string) (Session, error) {
	t.workspace = workspace
	return t.session, nil
}

type script struct {
	frames     []string
	sent       []frame
	beforeRead func(*script, context.Context)
	closed     bool
	closeErr   error
	sendErr    string // The method whose write fails.
}

func (s *script) Send(_ context.Context, line []byte) error {
	var f frame
	if line[len(line)-1] != '\n' || json.Unmarshal(line, &f) != nil {
		return errors.New("bad JSONL")
	}
	if s.sendErr != "" && f.Method != nil && *f.Method == s.sendErr {
		return errors.New("write failed")
	}
	s.sent = append(s.sent, f)
	return nil
}
func (s *script) Receive(ctx context.Context) ([]byte, error) {
	if s.beforeRead != nil {
		s.beforeRead(s, ctx)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(s.frames) == 0 {
		return nil, io.EOF
	}
	line := s.frames[0]
	s.frames = s.frames[1:]
	return []byte(line), nil
}
func (s *script) StderrSummary() process.StderrSummary { return process.StderrSummary{} }

func (s *script) Close(context.Context) error {
	s.closed = true
	return s.closeErr
}

const (
	initialized = `{"id":0,"result":{"userAgent":"codex"}}`
	thread      = `{"id":1,"result":{"thread":{"id":"T"},"sandbox":{"type":"readOnly"},"approvalPolicy":"on-request"}}`
	started     = `{"id":2,"result":{"turn":{"id":"U","status":"inProgress"}}}`
	final       = `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"I","type":"agentMessage","phase":"final_answer","text":"VELA_OK"}}}`
	completed   = `{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"completed"}}}`
	failed      = `{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"failed","error":{"message":"secret"}}}}`
	interrupted = `{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"interrupted"}}}`
	approval    = `{"id":0,"method":"item/commandExecution/requestApproval","params":{"threadId":"T","turnId":"U","command":"secret"}}`
)

func attempt(t *testing.T) executor.Attempt {
	return executor.Attempt{Key: executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}, Workspace: t.TempDir(), Prompt: "Δ\r\nPlan\n"}
}

func run(ctx context.Context, a executor.Attempt, s *script) ([]executor.Event, error) {
	var events []executor.Event
	a1 := Adapter{Transport: &transport{session: s}, Model: "synthetic", Effort: "xhigh", ProjectInstructions: true, MCPServers: true, Skills: true}
	err := a1.Run(ctx, a, func(e executor.Event) {
		events = append(events, e)
	})
	return events, err
}

func TestProviderError(t *testing.T) {
	const message = "model unavailable for this account"
	notify := `{"method":"error","params":{"threadId":"T","turnId":"U","error":{"message":"model unavailable for this account"}}}`
	for _, tc := range []struct {
		frames   []string
		want     string
		rejected bool
	}{
		{[]string{started, strings.Replace(failed, "secret", message, 1)}, message, false},
		{[]string{started, notify, strings.Replace(failed, "secret", "", 1)}, message, false},
		{[]string{started, strings.Replace(notify, `"U"`, `"stale"`, 1), strings.Replace(failed, "secret", "", 1)}, "", false},
		{[]string{started, notify, final, completed}, "", false},
		{[]string{`{"id":2,"error":{"message":"model unavailable for this account"}}`}, message, false},
	} {
		a := attempt(t)
		var got string
		a.ProviderError = func(text string) { got = text }
		_, err := run(t.Context(), a, &script{frames: append([]string{initialized, thread}, tc.frames...)})
		if err != nil || got != tc.want {
			t.Fatal(err, got)
		}
	}
}

// Nothing ran when Codex refused the turn or the request could not be sent, so
// the failure is definite. A write that failed part way is not.
func TestNoTurn(t *testing.T) {
	a := Adapter{ProjectInstructions: true, MCPServers: true, Skills: true}

	refusedTurn := &script{frames: []string{initialized, thread, `{"id":2,"error":{"code":-32602,"message":"secret"}}`}}
	o := exchange(t.Context(), t, a, attempt(t), refusedTurn)
	want := executor.Result{Status: executor.Failed, Reason: string(turnRefused)}
	if o.err != nil || len(o.events) != 1 || o.events[0].Result != want || len(o.provider) != 1 || o.provider[0] != "secret" {
		t.Fatalf("refused turn: %v %+v %v", o.err, o.events, o.provider)
	}

	big := attempt(t)
	big.Prompt = strings.Repeat("x", MaxFrameBytes)
	exchange(t.Context(), t, a, big, &script{frames: []string{initialized, thread}}).refused(t, requestTooLarge)

	broken := &script{frames: []string{initialized, thread}, sendErr: "turn/start"}
	o = exchange(t.Context(), t, a, attempt(t), broken)
	if o.err == nil || len(o.events) != 0 {
		t.Fatalf("failed write: %v %+v", o.err, o.events)
	}

	// Cancelled while waiting for the reply: the refusal does not replace it.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	late := &script{frames: []string{initialized, thread, `{"id":2,"error":{"message":"secret"}}`},
		beforeRead: func(s *script, _ context.Context) {
			if len(s.frames) == 1 {
				cancel()
			}
		}}
	o = exchange(ctx, t, a, attempt(t), late)
	if !errors.Is(o.err, context.Canceled) || len(o.events) != 0 {
		t.Fatalf("cancelled: %v %+v", o.err, o.events)
	}
}

func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		output, want string
		interrupt    executor.Availability
	}{
		{"codex-cli 0.177.3\n", "0.177.3", executor.Available},
		{"codex-cli 0.179.0\n", "0.179.0", executor.Available},
		{"codex-cli 0.180.0\n", "0.180.0", executor.Available},
		{"codex-cli 0.200.0-rc.1", "0.200.0-rc.1", executor.Unknown},
		{"secret", "", executor.Unknown},
	} {
		caps, err := (Adapter{Transport: &transport{probe: tc.output}}).Detect(t.Context())
		if tc.want == "" {
			if err == nil || strings.Contains(err.Error(), tc.output) {
				t.Fatalf("version error = %v", err)
			}
		} else if err != nil || caps.Executable != "/bin/codex" || caps.Version != tc.want ||
			caps.Interrupt != tc.interrupt || caps.Authentication != executor.Unknown ||
			caps.Questions != executor.Unknown || caps.Permissions != executor.Unavailable {
			t.Fatalf("capabilities = %+v, error = %v", caps, err)
		}
	}
	_, err := (Adapter{Transport: &transport{probeErr: errors.New("secret")}}).Detect(t.Context())
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsanitized or absent probe error: %v", err)
	}
}

func TestInvalidAttemptDoesNotOpen(t *testing.T) {
	for _, mutate := range []func(*executor.Attempt){
		func(a *executor.Attempt) { a.Key.RunID = " " },
		func(a *executor.Attempt) { a.Key.StepID = "" },
		func(a *executor.Attempt) { a.Key.AttemptID = "\t" },
		func(a *executor.Attempt) { a.Workspace = "." },
		func(a *executor.Attempt) { a.Workspace = filepath.Join(a.Workspace, "missing") },
		func(a *executor.Attempt) {
			a.Workspace = filepath.Join(a.Workspace, "file")
			if err := os.WriteFile(a.Workspace, nil, 0600); err != nil {
				t.Fatal(err)
			}
		},
		func(a *executor.Attempt) { a.Prompt = "\xff" },
	} {
		a := attempt(t)
		mutate(&a)
		tr := &transport{}
		err := (Adapter{Transport: tr}).Run(t.Context(), a, func(executor.Event) { t.Fatal("unexpected event") })
		if err == nil || tr.workspace != "" {
			t.Fatalf("invalid attempt opened: %v", err)
		}
	}
}

func TestProfileDefaultsAndRefusals(t *testing.T) {
	s := &script{frames: []string{initialized, thread, started, final, completed}}
	tr := &transport{session: s}
	if err := (Adapter{Transport: tr, ProjectInstructions: true, MCPServers: true, Skills: true}).Run(t.Context(), attempt(t), func(executor.Event) {}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(s.sent[2].Params), `"model"`) || strings.Contains(string(s.sent[3].Params), `"effort"`) {
		t.Fatal("overrode server defaults")
	}
	for _, bad := range []Adapter{{Model: "bad\nmodel"}, {Effort: "max"}} {
		tr.workspace = ""
		bad.Transport = tr
		if err := bad.Run(t.Context(), attempt(t), func(executor.Event) {}); err == nil || tr.workspace != "" {
			t.Fatal("invalid option opened transport")
		}
	}
}

func TestReplay(t *testing.T) {
	// M0.3 retained event selections, so the envelopes and item IDs here
	// reconstruct that trace. Added interleavings exercise the correlation.
	for _, tc := range []struct {
		name   string
		frames []string
		status executor.Status
		answer string
	}{
		{"success", []string{
			strings.Replace(final, `"U"`, `"stale"`, 1), final, final, completed,
			`{"id":"2","result":{"turn":{"id":"unrelated","status":"inProgress"}}}`,
			`{"id":3,"result":{}}`, started, completed,
		}, executor.Completed, "VELA_OK"},
		{"failure", []string{started, final, `{"method":"error","params":{"threadId":"T","turnId":"U","error":{"message":"secret"}}}`, failed}, executor.Failed, ""},
		{"permission", []string{approval, started, approval, strings.Replace(final, "VELA_OK", "VELA_DENIED", 1), completed}, executor.Completed, "VELA_DENIED"},
		{"interrupt", []string{started, interrupted}, executor.Interrupted, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &script{frames: append([]string{thread, initialized, thread}, tc.frames...)}
			a := attempt(t)
			ev, err := run(t.Context(), a, s)
			if err != nil || !s.closed {
				t.Fatalf("run: %v, closed=%t", err, s.closed)
			}
			var results []executor.Result
			for _, e := range ev {
				if e.Key != a.Key || strings.Contains(e.Text, "secret") || strings.Contains(e.Result.Reason, "secret") {
					t.Fatalf("invalid event: %+v", e)
				}
				if e.Kind == executor.Terminal {
					results = append(results, e.Result)
				}
			}
			if len(results) != 1 || results[0].Status != tc.status || results[0].FinalResponse != tc.answer {
				t.Fatalf("terminal results = %+v", results)
			}
			if tc.name == "permission" {
				reply := s.sent[len(s.sent)-1]
				if reply.Method != nil || string(reply.ID) != "0" || string(reply.Result) != `{"decision":"decline"}` ||
					len(ev) != 2 || ev[0].Kind != executor.PermissionRequested || ev[0].RequestID != "n:0" {
					t.Fatalf("permission reply/events = %+v, %+v", reply, ev)
				}
			}
			var params struct {
				Cwd, Model, Sandbox, ApprovalPolicy string
				Ephemeral                           bool
			}
			if json.Unmarshal(s.sent[2].Params, &params) != nil || params.Cwd != a.Workspace || params.Model != "synthetic" ||
				params.Sandbox != "read-only" || params.ApprovalPolicy != "on-request" || !params.Ephemeral {
				t.Fatalf("thread options: %s", s.sent[2].Params)
			}
			var turnParams struct {
				ThreadID string
				Effort   string
				Input    []struct{ Text string }
			}
			if json.Unmarshal(s.sent[3].Params, &turnParams) != nil || turnParams.ThreadID != "T" ||
				turnParams.Effort != "xhigh" || len(turnParams.Input) != 1 || turnParams.Input[0].Text != a.Prompt {
				t.Fatalf("turn input: %s", s.sent[3].Params)
			}
		})
	}
}
