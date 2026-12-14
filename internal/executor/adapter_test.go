package executor_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

type adapterFunc func(func(executor.Event)) error

func (f adapterFunc) Detect(context.Context) (executor.Capabilities, error) {
	return executor.Capabilities{}, nil
}

func (f adapterFunc) Run(_ context.Context, _ executor.Attempt, emit func(executor.Event)) error {
	return f(emit)
}

func TestRunAdapterCompletion(t *testing.T) {
	key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "current"}
	attempt := executor.Attempt{Key: key, Workspace: t.TempDir()}
	accepted := executor.Event{Key: key, Kind: executor.PromptAccepted}
	final := executor.Event{Key: key, Kind: executor.Terminal, Result: executor.Result{
		Status: executor.Completed, FinalResponse: "answer",
	}}
	stale := final
	stale.Key.AttemptID = "previous"
	duplicate := final
	duplicate.Result.FinalResponse = "different answer"
	invalid := final
	invalid.Result.Status = "running"

	for _, tc := range []struct {
		name   string
		events []executor.Event
		err    error
		want   bool
	}{
		{"stale and duplicate", []executor.Event{stale, accepted, invalid, final, duplicate}, nil, true},
		{"accepted only", []executor.Event{accepted}, nil, false},
		{"stale terminal only", []executor.Event{accepted, stale}, nil, false},
		{"uncertain cleanup", []executor.Event{accepted, final}, executor.ErrCleanup, false},
		{"adapter error after result", []executor.Event{accepted, final}, errors.New("read failed"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []executor.Event
			run := adapterFunc(func(emit func(executor.Event)) error {
				for _, event := range tc.events {
					emit(event)
				}
				if !slices.Equal(seen, []executor.Event{accepted}) {
					t.Fatal("stale or premature result reached the sink")
				}
				return tc.err
			})
			err := executor.RunAdapter(t.Context(), run, attempt, func(e executor.Event) { seen = append(seen, e) })
			if (err == nil) != tc.want || tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("unexpected error: %v", err)
			}
			want := []executor.Event{accepted}
			if tc.want {
				want = append(want, final)
			}
			if !slices.Equal(seen, want) {
				t.Fatalf("events = %+v, want %+v", seen, want)
			}
		})
	}
}

func TestRunAdapterValidatesBeforeLaunch(t *testing.T) {
	valid := executor.Attempt{Key: executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "id"}, Workspace: t.TempDir()}
	for _, tc := range []struct {
		name string
		edit func(*executor.Attempt)
	}{
		{"missing run", func(a *executor.Attempt) { a.Key.RunID = "" }},
		{"blank step", func(a *executor.Attempt) { a.Key.StepID = " " }},
		{"missing attempt", func(a *executor.Attempt) { a.Key.AttemptID = "" }},
		{"missing workspace", func(a *executor.Attempt) { a.Workspace = "" }},
		{"relative workspace", func(a *executor.Attempt) { a.Workspace = "sensitive-path" }},
		{"nonexistent workspace", func(a *executor.Attempt) { a.Workspace = filepath.Join(a.Workspace, "sensitive-path") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempt := valid
			tc.edit(&attempt)
			adapter := adapterFunc(func(func(executor.Event)) error {
				t.Fatal("invalid attempt launched")
				return nil
			})
			err := executor.RunAdapter(t.Context(), adapter, attempt, func(executor.Event) { t.Fatal("invalid attempt emitted an event") })
			if err == nil || strings.Contains(err.Error(), "sensitive-path") {
				t.Fatal("expected sanitized validation error")
			}
		})
	}
}
