package desktop

import (
	"context"
	"testing"

	"github.com/minhntothex/vela/internal/events"
)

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
