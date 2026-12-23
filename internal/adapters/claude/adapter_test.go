package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

const secret = "SYNTHETIC_SECRET"

type fakeTransport struct {
	probe func(...string) (string, []byte, error)
	run   func(Request, func([]byte) bool) (*int, error)
}

func (f fakeTransport) Probe(_ context.Context, args ...string) (string, []byte, error) {
	return f.probe(args...)
}

func (f fakeTransport) Run(_ context.Context, r Request, line func([]byte) bool) (*int, process.StderrSummary, error) {
	code, err := f.run(r, line)
	return code, process.StderrSummary{}, err
}

func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		version, auth string
		login, stop   executor.Availability
	}{
		{"2.1.346", `{"loggedIn":true}`, executor.Available, executor.Available},
		{"2.1.346", `{"loggedIn":false}`, executor.Unavailable, executor.Available},
		{"2.1.353", "invalid", executor.Unknown, executor.Available},
		{"2.1.347", "invalid", executor.Unknown, executor.Unknown},
	} {
		a := Adapter{Transport: fakeTransport{probe: func(args ...string) (string, []byte, error) {
			switch strings.Join(args, " ") {
			case "--version":
				return "/tools/claude", []byte(tc.version + " (Claude Code)\n"), nil
			case "auth status --json":
				return "/tools/claude", []byte(tc.auth), nil
			default:
				t.Fatalf("unexpected probe %v", args)
				return "", nil, nil
			}
		}}}
		got, err := a.Detect(t.Context())
		want := executor.Capabilities{Executable: "/tools/claude", Version: tc.version, Authentication: tc.login, Interrupt: tc.stop}
		if err != nil || got != want {
			t.Fatalf("Detect = %+v, %v, want %+v", got, err, want)
		}
	}
	for _, failure := range []error{nil, errors.New(secret)} {
		a := Adapter{Transport: fakeTransport{probe: func(...string) (string, []byte, error) {
			return "claude", []byte(secret), failure
		}}}
		if got, err := a.Detect(t.Context()); err == nil || strings.Contains(err.Error(), secret) || got != (executor.Capabilities{}) {
			t.Fatal("expected a sanitized detection error")
		}
	}
}

var attempt = executor.Attempt{
	Key:       executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "one"},
	Workspace: "workspace with spaces",
	Prompt:    "quoted \"Δ\"\r\n" + secret,
}

func TestProfileArgs(t *testing.T) {
	var args []string
	tr := fakeTransport{run: func(r Request, _ func([]byte) bool) (*int, error) {
		args = r.Args
		return nil, errors.New("stop after capture")
	}}
	a := Adapter{Transport: tr}
	_ = a.Run(t.Context(), attempt, func(executor.Event) {})
	if !slices.Contains(args, "--safe-mode") || slices.Contains(args, "--model") || slices.Contains(args, "--effort") {
		t.Fatal(args)
	}
	// --tools and its value stay last.
	want := slices.Insert(slices.Clone(args), len(args)-2, "--model", "sonnet", "--effort", "max")
	a.Model, a.Effort = "sonnet", "max"
	_ = a.Run(t.Context(), attempt, func(executor.Event) {})
	if !slices.Equal(args, want) {
		t.Fatal(args)
	}
	for _, bad := range []Adapter{{Model: "--tools"}, {Effort: "ultra"}} {
		bad.Transport = tr
		args = nil
		if err := bad.Run(t.Context(), attempt, func(executor.Event) {}); err == nil || args != nil {
			t.Fatal("invalid option reached transport")
		}
	}
}

func TestRunRejectsIncompleteAttempt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*executor.Attempt)
	}{
		{"missing run ID", func(a *executor.Attempt) { a.Key.RunID = "" }},
		{"blank step ID", func(a *executor.Attempt) { a.Key.StepID = " \t " }},
		{"missing attempt ID", func(a *executor.Attempt) { a.Key.AttemptID = "" }},
		{"empty workspace", func(a *executor.Attempt) { a.Workspace = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := attempt
			tc.change(&input)
			transport := fakeTransport{
				probe: func(...string) (string, []byte, error) {
					t.Error("invalid attempt called Probe")
					return "", nil, nil
				},
				run: func(Request, func([]byte) bool) (*int, error) {
					t.Error("invalid attempt called Run")
					return new(int), nil
				},
			}
			err := (Adapter{Transport: transport}).Run(t.Context(), input, func(executor.Event) {
				t.Error("invalid attempt emitted an event")
			})
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Fatal("expected a sanitized validation error")
			}
		})
	}
}

// Record the public event sequence, including whether completion preceded exit.
func record(t *testing.T, ctx context.Context, transport fakeTransport) ([]executor.Event, error) {
	t.Helper()
	var events []executor.Event
	returned := false
	run := transport.run
	transport.run = func(r Request, line func([]byte) bool) (*int, error) {
		code, err := run(r, line)
		returned = true
		return code, err
	}
	err := (Adapter{Transport: transport}).Run(ctx, attempt, func(e executor.Event) {
		if e.Key != attempt.Key {
			t.Fatal("lost attempt identity")
		}
		if (e.Kind == executor.Terminal || e.Kind == executor.ProcessExited) && !returned {
			t.Fatal("premature completion")
		}
		if e.Kind != executor.Terminal && e.Result != (executor.Result{}) {
			t.Fatal("result on nonterminal event")
		}
		events = append(events, e)
	})
	if strings.Contains(fmt.Sprint(events, err), secret) {
		t.Fatal("secret escaped into events or error")
	}
	return events, err
}

func terminal(t *testing.T, events []executor.Event, code int, status executor.Status) executor.Result {
	t.Helper()
	var count int
	for _, e := range events {
		if e.Kind == executor.Terminal {
			count++
		}
	}
	if count != 1 || len(events) < 2 {
		t.Fatalf("expected one terminal after exit: %+v", events)
	}
	exit, final := events[len(events)-2], events[len(events)-1]
	if exit.Kind != executor.ProcessExited || exit.ExitCode == nil || *exit.ExitCode != code ||
		final.Kind != executor.Terminal || final.Result.Status != status {
		t.Fatalf("unexpected exit or result: %+v", events)
	}
	if status != executor.Completed && (final.Result.FinalResponse != "" || final.Result.Reason == "") {
		t.Fatal("unsuccessful result must explain failure and withhold output")
	}
	return final.Result
}

func TestProviderError(t *testing.T) {
	for _, line := range []string{
		strings.Replace(failure, secret, "model unavailable", 1),
		`{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"errors":["model unavailable"]}`,
	} {
		a := attempt
		var got string
		a.ProviderError = func(text string) { got = text }
		code := 1
		err := (Adapter{Transport: play(&code, nil, initLine, line)}).Run(t.Context(), a, func(executor.Event) {})
		if err != nil || got != "model unavailable" {
			t.Fatal(err, got)
		}
	}
}

func TestReplay(t *testing.T) {
	data, err := os.ReadFile("../../../spikes/claude/macos.json")
	if err != nil {
		t.Fatal(err)
	}
	var traces []struct {
		Attempt string
		Exit    *int
		Events  []json.RawMessage
	}
	if err := json.Unmarshal(data, &traces); err != nil {
		t.Fatal(err)
	}
	for _, trace := range traces {
		t.Run(trace.Attempt, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			events, err := record(t, ctx, fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
				if trace.Attempt == "missing" {
					return nil, errors.New(secret)
				}
				var input struct{ Message struct{ Content string } }
				if r.Workspace != attempt.Workspace || strings.Contains(strings.Join(r.Args, " "), secret) ||
					json.Unmarshal(r.Input, &input) != nil || input.Message.Content != attempt.Prompt {
					t.Fatal("incorrect workspace or prompt transport")
				}
				for _, raw := range trace.Events {
					var meta struct {
						Type   string
						Repeat int
					}
					if err := json.Unmarshal(raw, &meta); err != nil {
						t.Fatal(err)
					}
					if meta.Type == "control_response" {
						cancel()
						if string(r.Interrupt) != `{"type":"control_request","request_id":"stop-1","request":{"subtype":"interrupt"}}`+"\n" {
							t.Fatal("unexpected interrupt")
						}
					}
					// The capture predates the lists that the adapter checks.
					raw = []byte(strings.Replace(string(raw), `"subtype":"init",`,
						`"subtype":"init","tools":[],"mcp_servers":[],"skills":[],`, 1))
					for range max(1, meta.Repeat) {
						open := line(raw)
						if open && (meta.Type == "control_request" || meta.Type == "result") {
							t.Fatal("stdin left open")
						}
					}
				}
				return trace.Exit, nil
			}})
			if trace.Attempt == "missing" {
				if err == nil || len(events) != 0 {
					t.Fatal("missing executable must not produce an exit or result")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var kinds []executor.EventKind
			for _, e := range events {
				kinds = append(kinds, e.Kind)
			}
			switch trace.Attempt {
			case "plan":
				var last struct{ Result string }
				if err := json.Unmarshal(trace.Events[len(trace.Events)-1], &last); err != nil {
					t.Fatal(err)
				}
				got := terminal(t, events, 0, executor.Completed)
				if got.FinalResponse != last.Result || !slices.Contains(kinds, executor.PartialText) {
					t.Fatal("lost captured plan or partial output")
				}
			case "interrupt":
				terminal(t, events, 1, executor.Interrupted)
				if !slices.Contains(kinds, executor.Acknowledged) {
					t.Fatal("missing interrupt acknowledgement")
				}
			case "deny", "permission-eof":
				terminal(t, events, 0, executor.Failed)
				if !slices.Contains(kinds, executor.Diagnostic) ||
					slices.Contains(kinds, executor.PermissionRequested) != (trace.Attempt == "permission-eof") {
					t.Fatalf("incorrect permission handling: %v", kinds)
				}
			default:
				t.Fatal("unhandled trace")
			}
		})
	}
}
