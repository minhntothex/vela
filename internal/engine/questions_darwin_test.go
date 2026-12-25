package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestEngineAgentQuestionsFlows(t *testing.T) {
	ctx := t.Context()
	ws, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	artStore, err := artifacts.Open(t.TempDir(), 1<<20)
	check(t, err)
	store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "vela.db"))
	check(t, err)
	defer store.Close()

	def := workflow.Definition{
		Version: 1, Name: "Questions",
		Steps: []workflow.Step{
			{ID: "ask", Type: workflow.Agent, Agent: "claude", Questions: true, Prompt: "ask"},
		},
	}
	ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-q", Definition: def}
	check(t, store.SaveWorkflowVersion(ctx, ver))

	// 1. Answered: two questions at once + two sequential requests; secrets redacted in log.
	_, err = store.CreateRunSnapshot(ctx, "q-ans", ver.ID, ws, nil)
	check(t, err)
	var logs []string
	var askCount int
	sched := &Scheduler{
		Snapshots:      store,
		Artifacts:      artStore,
		CheckSurvivors: noSurvivors,
		LogSecrets:     []string{"TOPSECRET"},
		OnLog:          func(_ executor.AttemptKey, e artifacts.LogEntry) { logs = append(logs, e.Text) },
		Ask: func(_ context.Context, _ executor.AttemptKey, provider string, inq executor.Inquiry) ([]string, error) {
			askCount++
			if provider != "claude" {
				t.Fatalf("provider = %q", provider)
			}
			out := make([]string, len(inq.Questions))
			for i := range inq.Questions {
				out[i] = "ans-TOPSECRET"
			}
			return out, nil
		},
		Adapter: func(string, string) executor.Adapter {
			return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
				a1, err := a.Ask(ctx, executor.Inquiry{
					RequestID: "r1",
					Questions: []executor.Question{{Question: "Q1 TOPSECRET?"}, {Question: "Q2?"}},
				})
				if err != nil || len(a1) != 2 {
					t.Fatalf("ask 1: %v %v", a1, err)
				}
				a2, err := a.Ask(ctx, executor.Inquiry{
					RequestID: "r2",
					Questions: []executor.Question{{Question: "Q3?"}},
				})
				if err != nil || len(a2) != 1 {
					t.Fatalf("ask 2: %v %v", a2, err)
				}
				emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed, FinalResponse: "all good"}})
				return nil
			}}
		},
	}
	out, err := sched.Run(ctx, "q-ans")
	check(t, err)
	if out.Status != Completed || askCount != 2 {
		t.Fatalf("answered: status=%s askCount=%d", out.Status, askCount)
	}
	joined := strings.Join(logs, "\n")
	if strings.Contains(joined, "TOPSECRET") || !strings.Contains(joined, "Question:") || !strings.Contains(joined, "Answer:") {
		t.Fatalf("logs not redacted or missing Q/A: %q", joined)
	}

	// 2. Expired / unanswered -> fails with No one answered and logs No one answered.
	_, err = store.CreateRunSnapshot(ctx, "q-exp", ver.ID, ws, nil)
	check(t, err)
	logs = nil
	sched.Ask = func(context.Context, executor.AttemptKey, string, executor.Inquiry) ([]string, error) {
		return nil, executor.ErrUnanswered
	}
	sched.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
			_, err := a.Ask(ctx, executor.Inquiry{RequestID: "r1", Questions: []executor.Question{{Question: "Wait?"}}})
			emit(executor.Event{Key: a.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed, Reason: err.Error()}})
			return nil
		}}
	}
	out, err = sched.Run(ctx, "q-exp")
	if err == nil || out.Status != Failed || out.Steps[0].Attempts[0].Reason != executor.Unanswered {
		t.Fatalf("expired: status=%s reason=%q err=%v", out.Status, out.Steps[0].Attempts[0].Reason, err)
	}
	if !strings.Contains(strings.Join(logs, "\n"), executor.Unanswered) {
		t.Fatalf("missing No one answered log: %v", logs)
	}

	// 3. Cancelled while waiting on a question.
	_, err = store.CreateRunSnapshot(ctx, "q-cancel", ver.ID, ws, nil)
	check(t, err)
	asked := make(chan struct{})
	sched.Ask = func(askCtx context.Context, _ executor.AttemptKey, _ string, _ executor.Inquiry) ([]string, error) {
		close(asked)
		<-askCtx.Done()
		return nil, askCtx.Err()
	}
	sched.Adapter = func(string, string) executor.Adapter {
		return scriptedAgent{run: func(ctx context.Context, a executor.Attempt, emit func(executor.Event)) error {
			_, err := a.Ask(ctx, executor.Inquiry{RequestID: "r1", Questions: []executor.Question{{Question: "Cancel me?"}}})
			return err
		}}
	}
	go func() {
		<-asked
		_ = sched.Cancel(ctx, "q-cancel")
	}()
	out, err = sched.Run(ctx, "q-cancel")
	if err == nil || out.Status != Cancelled {
		t.Fatalf("cancel: status=%s err=%v", out.Status, err)
	}

	// 4. Scheduler.Ask nil when step has questions: true -> fails before turn.
	_, err = store.CreateRunSnapshot(ctx, "q-nil", ver.ID, ws, nil)
	check(t, err)
	sched.Ask = nil
	out, err = sched.Run(ctx, "q-nil")
	if err == nil || out.Status != Failed {
		t.Fatalf("nil Ask: status=%s err=%v", out.Status, err)
	}
}
