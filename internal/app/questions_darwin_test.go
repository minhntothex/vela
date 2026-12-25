package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestAppQuestionInteractionsSecretsAndRestart(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "vela.db")
	ws, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	artStore, err := artifacts.Open(t.TempDir(), 1<<20)
	check(t, err)

	m := open(t, dbPath) // knownSecret = "opaque-private-marker"
	hub := events.NewHub(events.HubConfig{})
	defer hub.Close()
	r := NewRuns(m, artStore, nil)
	r.hub = hub

	def := workflow.Definition{
		Version: 1, Name: "App Questions",
		Steps: []workflow.Step{
			{ID: "ask", Type: workflow.Agent, Agent: "claude", Questions: true, Prompt: "ask"},
		},
	}
	ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-1", Definition: def}
	check(t, m.db.SaveWorkflowVersion(ctx, ver))
	_, err = m.db.CreateRunSnapshot(ctx, "r-q1", ver.ID, ws, nil)
	check(t, err)
	_, err = m.db.StartRun(ctx, "r-q1")
	check(t, err)
	k1 := executor.AttemptKey{RunID: "r-q1", StepID: "ask", AttemptID: "a1"}
	check(t, m.db.BeginAttempt(ctx, k1))

	// Question containing a known secret is redacted in storage & QuestionInteractions,
	// while the original inquiry passed to the adapter keeps its original text.
	origInq := executor.Inquiry{
		RequestID: "req-1",
		Questions: []executor.Question{{Question: "Use opaque-private-marker?"}},
	}
	ansDone := make(chan []string, 1)
	errDone := make(chan error, 1)
	go func() {
		ans, err := r.askQuestion(ctx, k1, "claude", origInq)
		ansDone <- ans
		errDone <- err
	}()

	var items []QuestionInteraction
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		items, err = r.QuestionInteractions(ctx, "r-q1")
		check(t, err)
		if len(items) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(items) != 1 || !items[0].Interactive {
		t.Fatalf("QuestionInteractions = %+v", items)
	}
	if strings.Contains(items[0].Questions[0].Question, "opaque-private-marker") {
		t.Fatalf("secret leaked in QuestionInteractions: %+v", items[0].Questions)
	}
	if origInq.Questions[0].Question != "Use opaque-private-marker?" {
		t.Fatal("original inquiry text was mutated")
	}

	// Secret in answer is refused with the run-input credential sentence.
	if err := r.AnswerQuestion(ctx, AnswerQuestionRequest{
		RunID: "r-q1", QuestionID: items[0].ID, Answers: []string{"use opaque-private-marker"},
	}); err == nil || err.Error() != "Remove credentials from the answer." {
		t.Fatalf("secret answer err = %v", err)
	}
	// Blank or oversized answer refused.
	if err := r.AnswerQuestion(ctx, AnswerQuestionRequest{
		RunID: "r-q1", QuestionID: items[0].ID, Answers: []string{"   "},
	}); err == nil {
		t.Fatal("accepted blank answer")
	}
	if err := r.AnswerQuestion(ctx, AnswerQuestionRequest{
		RunID: "r-q1", QuestionID: items[0].ID, Answers: []string{strings.Repeat("x", maxQuestionAnswerBytes+1)},
	}); err == nil {
		t.Fatal("accepted oversized answer")
	}

	// Valid answer persists and delivers once.
	check(t, r.AnswerQuestion(ctx, AnswerQuestionRequest{
		RunID: "r-q1", QuestionID: items[0].ID, Answers: []string{"yes"},
	}))
	if err := r.AnswerQuestion(ctx, AnswerQuestionRequest{
		RunID: "r-q1", QuestionID: items[0].ID, Answers: []string{"no"},
	}); err == nil {
		t.Fatal("accepted second answer")
	}
	gotAns := <-ansDone
	if gotErr := <-errDone; gotErr != nil || len(gotAns) != 1 || gotAns[0] != "yes" {
		t.Fatalf("delivered = %v, %v", gotAns, gotErr)
	}

	// Restart of app with a pending question: QuestionInteractions reports Interactive=false,
	// and InterruptAbandoned cancels the pending question.
	_, err = m.db.CreateRunSnapshot(ctx, "r-q2", ver.ID, ws, nil)
	check(t, err)
	_, err = m.db.StartRun(ctx, "r-q2")
	check(t, err)
	k2 := executor.AttemptKey{RunID: "r-q2", StepID: "ask", AttemptID: "a2"}
	check(t, m.db.BeginAttempt(ctx, k2))
	_, err = m.db.OpenQuestion(ctx, k2, "claude", "req-2", []executor.Question{{Question: "Still here?"}}, time.Now().Add(30*time.Minute))
	check(t, err)
	cp2, err := m.db.LoadCheckpoint(ctx, "r-q2")
	check(t, err)
	check(t, m.db.Close())

	m2 := open(t, dbPath)
	r2 := NewRuns(m2, artStore, nil)
	r2.hub = hub
	items2, err := r2.QuestionInteractions(ctx, "r-q2")
	check(t, err)
	if len(items2) != 1 || items2[0].Interactive {
		t.Fatalf("after restart QuestionInteractions = %+v", items2)
	}
	check(t, m2.db.InterruptAbandoned(ctx, "r-q2", cp2.LastSequence))
	items2, err = r2.QuestionInteractions(ctx, "r-q2")
	check(t, err)
	if len(items2) != 0 {
		t.Fatalf("pending question after recovery = %+v", items2)
	}
}
