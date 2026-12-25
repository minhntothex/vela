package main

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// The events are the store's own: the descriptor depends on their order.
func TestUsageLimitDescriptor(t *testing.T) {
	for _, requested := range []bool{false, true} {
		ctx := t.Context()
		db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "vela.db"))
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		check(err)
		t.Cleanup(func() { db.Close() })
		check(db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{ID: "v", WorkflowID: "w", Definition: workflow.Definition{
			Version: 1, Name: "limit", Steps: []workflow.Step{{ID: "work", Type: workflow.Agent, Agent: "codex", Prompt: "Work."}},
		}}))
		_, err = db.CreateRunSnapshot(ctx, "r", "v", t.TempDir(), nil)
		check(err)
		_, err = db.StartRun(ctx, "r")
		check(err)
		key := executor.AttemptKey{RunID: "r", StepID: "work", AttemptID: "a"}
		check(db.BeginAttempt(ctx, key))
		if requested {
			check(db.RequestControl(ctx, "r", storage.PauseRequested, true))
		}
		cause := storage.UsageLimitError{Limit: executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: time.Unix(1798207200, 0)}}
		_, err = db.CommitOutcome(ctx, key, storage.Failed, cause, nil, storage.OutcomeOptions{PauseAtLimit: true})
		check(err)
		snap, err := db.LoadRunDetail(ctx, "r")
		check(err)

		got := usageLimit(ctx, db, snap)
		if got == nil || got.Agent != "codex" || got.Sequence != snap.LastSequence || !got.ResetsAt.Equal(time.Unix(1798207200, 0)) {
			t.Fatalf("requested %t: limit = %+v", requested, got)
		}
		unknown, failed := snap, snap
		unknown.UsageLimit = &storage.UsageLimit{Agent: "claude"}
		if got := usageLimit(ctx, db, unknown); got == nil || !got.ResetsAt.IsZero() {
			t.Fatalf("unknown time = %+v", got)
		}
		failed.Status = storage.Failed
		if got := usageLimit(ctx, db, failed); got != nil {
			t.Fatalf("failed run = %+v", got)
		}

		// The user pauses a resumed run before its next attempt.
		check(db.ResumeRun(ctx, "r", snap.LastSequence))
		check(db.RequestControl(ctx, "r", storage.PauseRequested, true))
		key.AttemptID = "b"
		if err := db.BeginAttempt(ctx, key); !errors.Is(err, storage.ErrPaused) {
			t.Fatal(err)
		}
		snap, err = db.LoadRunDetail(ctx, "r")
		check(err)
		if got := usageLimit(ctx, db, snap); snap.Status != storage.Paused || snap.UsageLimit == nil || got != nil {
			t.Fatalf("requested pause: %s %+v", snap.Status, got)
		}
	}
}
