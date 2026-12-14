package executor_test

import (
	"sync"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestMatchingTerminalOnly(t *testing.T) {
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "second"}
	completion := executor.NewCompletion(key)
	want := executor.Result{Status: executor.Completed, FinalResponse: "plan Δ\n"}
	final := executor.Event{Key: key, Kind: executor.Terminal, Result: want}

	// Even a misleading success payload or a clean process exit is insufficient.
	for _, kind := range []executor.EventKind{
		executor.Acknowledged, executor.PromptAccepted, executor.Idle,
		executor.PartialText, executor.Activity, executor.Diagnostic,
		executor.PermissionRequested, executor.QuestionAsked, executor.ProcessExited, "unknown",
	} {
		event := final
		event.Kind = kind
		event.Text = "partial"
		if kind == executor.ProcessExited {
			event.ExitCode = new(int)
		}
		reject(t, completion, event)
	}
	for _, other := range []executor.AttemptKey{
		{RunID: "run", StepID: "plan", AttemptID: "first"},
		{RunID: "run", StepID: "review", AttemptID: "second"},
		{RunID: "other", StepID: "plan", AttemptID: "second"},
	} {
		event := final
		event.Key = other
		reject(t, completion, event)
	}
	for _, status := range []executor.Status{"", "running", "unknown"} {
		event := final
		event.Result.Status = status
		reject(t, completion, event)
	}

	if got, ok := completion.Accept(final); !ok || got != want {
		t.Fatalf("matching result = %+v, accepted = %t", got, ok)
	}
	reject(t, completion, final)
	reject(t, completion, executor.Event{Key: key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed}})
}

func TestIncompleteIdentityCannotMatchItself(t *testing.T) {
	for _, key := range []executor.AttemptKey{
		{StepID: "plan", AttemptID: "1"},
		{RunID: "run", AttemptID: "1"},
		{RunID: "run", StepID: "plan", AttemptID: " "},
	} {
		reject(t, executor.NewCompletion(key), executor.Event{
			Key: key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed},
		})
	}
}

func TestUnsuccessfulOutcomeIsFinal(t *testing.T) {
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "1"}
	for _, status := range []executor.Status{executor.Failed, executor.Interrupted, executor.Cancelled} {
		t.Run(string(status), func(t *testing.T) {
			completion := executor.NewCompletion(key)
			reject(t, completion, executor.Event{Key: key, Kind: executor.Acknowledged, RequestID: "0"})
			reject(t, completion, executor.Event{Key: key, Kind: executor.PartialText, Text: "unfinished"})

			want := executor.Result{Status: status, Reason: "stopped"}
			event := executor.Event{Key: key, Kind: executor.Terminal, Result: want}
			event.Result.FinalResponse = "unfinished"
			if got, ok := completion.Accept(event); !ok || got != want {
				t.Fatalf("terminal result = %+v, accepted = %t", got, ok)
			}
			reject(t, completion, executor.Event{Key: key, Kind: executor.Idle})
			reject(t, completion, event)
			event.Result.Status = executor.Completed
			reject(t, completion, event)
		})
	}
}

func TestConcurrentResultsAcceptedOnce(t *testing.T) {
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "1"}
	completion := executor.NewCompletion(key)
	var wg sync.WaitGroup
	accepted := make(chan executor.Result, 2)
	for _, status := range []executor.Status{executor.Completed, executor.Interrupted} {
		wg.Go(func() {
			event := executor.Event{Key: key, Kind: executor.Terminal, Result: executor.Result{Status: status}}
			if result, ok := completion.Accept(event); ok {
				accepted <- result
			}
		})
	}
	wg.Wait()
	if got := len(accepted); got != 1 {
		t.Fatalf("accepted %d terminal results, want one", got)
	}
}

func reject(t *testing.T, c *executor.Completion, event executor.Event) {
	t.Helper()
	if got, ok := c.Accept(event); ok || got != (executor.Result{}) {
		t.Fatalf("unexpected result %+v (accepted=%t) for %+v", got, ok, event)
	}
}
