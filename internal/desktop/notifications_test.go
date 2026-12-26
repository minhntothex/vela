package desktop

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/events"
)

func TestLimitNotifications(t *testing.T) {
	var sent []Notification
	desc := RunDescriptor{Status: "paused", CurrentStepID: "l-limit"}
	n := NewNotifier(NotifierConfig{
		Describe: func(context.Context, string) (RunDescriptor, bool) { return desc, true },
		Send:     func(note Notification) error { sent = append(sent, note); return nil },
	})
	batch := events.Batch{RunID: "r", Events: []events.RunEvent{{RunID: "r", Sequence: 7, Status: "paused"}}}
	n.HandleBatch(t.Context(), batch)
	if len(sent) != 0 {
		t.Fatalf("ordinary pause notified: %v", sent)
	}
	desc.LimitReached = true
	n.HandleBatch(t.Context(), batch)
	n.HandleBatch(t.Context(), events.Batch{RunID: "r", Gap: true, LastSequence: 8})
	if len(sent) != 1 || sent[0].Kind != "loop_limit" || sent[0].StepID != "l-limit" {
		t.Fatalf("expected one limit notification: %v", sent)
	}
	if strings.Contains(sent[0].Title+sent[0].Body, "l-limit") {
		t.Fatalf("limit notification shows the record ID: %+v", sent[0])
	}
	n2 := NewNotifier(NotifierConfig{
		Describe: func(context.Context, string) (RunDescriptor, bool) { return desc, true },
		Send:     func(note Notification) error { sent = append(sent, note); return nil },
	})
	if len(sent) != 1 {
		t.Fatalf("reopening notified without an event: %v", sent)
	}
	desc.Status = "running"
	n2.HandleBatch(t.Context(), events.Batch{RunID: "delayed", Events: []events.RunEvent{{RunID: "delayed", Sequence: 10, Status: "paused"}}})
	if len(sent) != 1 {
		t.Fatalf("delayed notification: %v", sent)
	}
	desc.Status = "paused"
	n2.HandleBatch(t.Context(), events.Batch{RunID: "other", Gap: true, LastSequence: 11,
		Events: []events.RunEvent{{RunID: "other", Sequence: 9, Status: "awaiting_approval"}},
	})
	if len(sent) != 2 || sent[1].Kind != "loop_limit" {
		t.Fatalf("gap did not notify: %v", sent)
	}
}

func TestNotifierDispatchesAndDeduplicates(t *testing.T) {
	ctx := t.Context()
	enabled := true
	var sent, emitted []Notification
	var opened []string

	notifier := NewNotifier(NotifierConfig{
		Enabled: func(context.Context) bool { return enabled },
		Describe: func(_ context.Context, runID string) (RunDescriptor, bool) {
			return RunDescriptor{
				WorkflowName:  "Feature delivery",
				ProjectName:   "atlas-api",
				CurrentStepID: "approve",
				FailureReason: "timeout",
				Status:        "awaiting_approval",
			}, true
		},
		Send:    func(n Notification) error { sent = append(sent, n); return nil },
		Emit:    func(n Notification) { emitted = append(emitted, n) },
		OpenRun: func(runID string) { opened = append(opened, runID) },
	})

	// Step-level transitions and plain running events should not notify.
	notifier.HandleBatch(ctx, events.Batch{
		RunID: "r1",
		Events: []events.RunEvent{
			{RunID: "r1", Sequence: 1, Status: "running"},
			{RunID: "r1", Sequence: 2, StepID: "plan", Status: "completed"},
		},
	})
	if len(sent) != 0 || len(emitted) != 0 {
		t.Fatalf("unexpected notifications for non-notifiable events: sent=%+v emitted=%+v", sent, emitted)
	}

	// Pending approval notifies once and deduplicates repeat delivery.
	approvalBatch := events.Batch{
		RunID: "r1",
		Events: []events.RunEvent{
			{RunID: "r1", Sequence: 3, StepID: "approve", Status: "awaiting_approval"},
			{RunID: "r1", Sequence: 4, Status: "awaiting_approval"},
		},
	}
	notifier.HandleBatch(ctx, approvalBatch)
	notifier.HandleBatch(ctx, approvalBatch)
	if len(sent) != 1 || len(emitted) != 1 {
		t.Fatalf("expected 1 deduplicated approval notification, got sent=%d emitted=%d", len(sent), len(emitted))
	}
	if sent[0].Kind != "awaiting_approval" || sent[0].Title != "Approval required" || sent[0].RunID != "r1" ||
		sent[0].Body != "Feature delivery · atlas-api · Pending decision at approve" {
		t.Fatalf("unexpected approval notification: %+v", sent[0])
	}

	// Disabled setting suppresses delivery without poisoning deduplication.
	enabled = false
	notifier.HandleBatch(ctx, events.Batch{
		RunID:  "r2",
		Events: []events.RunEvent{{RunID: "r2", Sequence: 5, Status: "failed"}},
	})
	if len(sent) != 1 || len(emitted) != 1 {
		t.Fatalf("notifications fired while disabled: sent=%d emitted=%d", len(sent), len(emitted))
	}

	// Re-enabling allows failure and completion notifications.
	enabled = true
	notifier.HandleBatch(ctx, events.Batch{
		RunID:  "r2",
		Events: []events.RunEvent{{RunID: "r2", Sequence: 5, Status: "failed"}},
	})
	notifier.HandleBatch(ctx, events.Batch{
		RunID:  "r3",
		Events: []events.RunEvent{{RunID: "r3", Sequence: 6, Status: "completed"}},
	})
	if len(sent) != 3 || sent[1].Kind != "failed" || sent[2].Kind != "completed" {
		t.Fatalf("unexpected notifications: %+v", sent)
	}

	// Gap fallback detects awaiting_approval from snapshot.
	notifier.HandleBatch(ctx, events.Batch{
		RunID:        "r4",
		Gap:          true,
		LastSequence: 9,
	})
	if len(sent) != 4 || sent[3].RunID != "r4" || sent[3].Kind != "awaiting_approval" {
		t.Fatalf("gap fallback did not notify awaiting approval: %+v", sent)
	}

	// Clicking an OS notification routes to OpenRun; blank IDs are ignored.
	notifier.HandleResponse("   ")
	notifier.HandleResponse("r1")
	if len(opened) != 1 || opened[0] != "r1" {
		t.Fatalf("unexpected opened runs: %v", opened)
	}
}

func TestUsageLimitNotifications(t *testing.T) {
	var sent []Notification
	var desc RunDescriptor
	n := NewNotifier(NotifierConfig{
		Describe: func(context.Context, string) (RunDescriptor, bool) { return desc, true },
		Send:     func(note Notification) error { sent = append(sent, note); return nil },
	})
	paused := func(sequence int64) events.Batch {
		return events.Batch{RunID: "r", Events: []events.RunEvent{{RunID: "r", Sequence: sequence, Status: "paused"}}}
	}
	zone := time.FixedZone("test", 7*60*60)
	desc = RunDescriptor{Status: "paused", WorkflowName: "Feature", ProjectName: "Demo", CurrentStepID: "work",
		UsageLimit: &UsageLimit{Agent: "claude", ResetsAt: time.Date(2026, 12, 25, 21, 5, 0, 0, zone), Sequence: 7}}
	n.HandleBatch(t.Context(), paused(7))
	want := Notification{ID: "vela:r:7", RunID: "r", StepID: "work", Kind: "usage_limit", Title: "Usage limit reached",
		Body: "Feature · Demo · Claude Code · resets Dec 25 at 21:05", Sequence: 7}
	if len(sent) != 1 || sent[0] != want {
		t.Fatalf("limit: %+v", sent)
	}
	// The same pause again, also as the end of a batch with a gap.
	n.HandleBatch(t.Context(), paused(7))
	n.HandleBatch(t.Context(), events.Batch{RunID: "r", Gap: true, LastSequence: 9})
	if len(sent) != 1 {
		t.Fatalf("one pause notified twice: %+v", sent)
	}
	// A second limit on the same step, found only after a gap.
	desc.UsageLimit = &UsageLimit{Agent: "codex", Sequence: 12}
	n.HandleBatch(t.Context(), events.Batch{RunID: "r", Gap: true, LastSequence: 12,
		Events: []events.RunEvent{{RunID: "r", Sequence: 10, Status: "awaiting_approval"}}})
	if len(sent) != 2 || sent[1].Body != "Feature · Demo · Codex · reset time unknown" {
		t.Fatalf("second limit: %+v", sent)
	}
	// A pause without a fresh limit, and a resumed run, stay silent.
	desc.UsageLimit = nil
	n.HandleBatch(t.Context(), paused(20))
	desc = RunDescriptor{Status: "running", UsageLimit: &UsageLimit{Agent: "claude", Sequence: 30}}
	n.HandleBatch(t.Context(), paused(30))
	if len(sent) != 2 {
		t.Fatalf("unexpected notification: %+v", sent)
	}
	// A protected step fails, and says why.
	desc = RunDescriptor{Status: "failed", FailureReason: "Agent: limit reached"}
	n.HandleBatch(t.Context(), events.Batch{RunID: "p", Events: []events.RunEvent{{RunID: "p", Sequence: 5, Status: "failed"}}})
	if len(sent) != 3 || sent[2].Title != "Run failed" || !strings.HasSuffix(sent[2].Body, "Agent: limit reached") {
		t.Fatalf("protected step: %+v", sent)
	}
}

func TestAutoResumeStoppedNotification(t *testing.T) {
	enabled := false
	var sent []Notification
	n := NewNotifier(NotifierConfig{
		Enabled: func(context.Context) bool { return enabled },
		Describe: func(context.Context, string) (RunDescriptor, bool) {
			return RunDescriptor{WorkflowName: "Feature", ProjectName: "Demo", CurrentStepID: "work"}, true
		},
		Send: func(note Notification) error { sent = append(sent, note); return nil },
	})
	// Suppressed while notifications are off, without poisoning dedup.
	n.NotifyAutoResumeStopped(t.Context(), "r", 7, "Workspace changed.")
	if len(sent) != 0 {
		t.Fatalf("notified while disabled: %+v", sent)
	}
	enabled = true
	n.NotifyAutoResumeStopped(t.Context(), "r", 7, "Workspace changed.")
	n.NotifyAutoResumeStopped(t.Context(), "r", 7, "Workspace changed.")
	if len(sent) != 1 {
		t.Fatalf("expected one deduplicated notification: %+v", sent)
	}
	want := Notification{
		ID:       "auto_resume:r:7",
		RunID:    "r",
		StepID:   "work",
		Kind:     "auto_resume_stopped",
		Title:    "Automatic resume stopped",
		Body:     "Feature · Demo · Workspace changed.",
		Sequence: 7,
	}
	if sent[0] != want {
		t.Fatalf("got %+v, want %+v", sent[0], want)
	}
}

func TestAGYUsageLimitNotificationBody(t *testing.T) {
	body := formatNotificationBody("usage_limit", "r-agy", RunDescriptor{
		WorkflowName: "Audit",
		ProjectName:  "Demo",
		UsageLimit:   &UsageLimit{Agent: "agy"},
	})
	want := "Audit · Demo · Antigravity · reset time unknown"
	if body != want {
		t.Fatalf("got %q, want %q", body, want)
	}
}
