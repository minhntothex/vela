package desktop

import (
	"context"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/events"
)

func TestNotifierAgentQuestions(t *testing.T) {
	ctx := context.Background()
	var sent []Notification
	var opened []string
	var current *PendingQuestion

	n := NewNotifier(NotifierConfig{
		Enabled: func(context.Context) bool { return true },
		Describe: func(context.Context, string) (RunDescriptor, bool) {
			return RunDescriptor{
				WorkflowName:    "Feature review",
				ProjectName:     "atlas",
				CurrentStepID:   "plan",
				Status:          "running",
				PendingQuestion: current,
			}, true
		},
		Send:    func(note Notification) error { sent = append(sent, note); return nil },
		OpenRun: func(runID string) { opened = append(opened, runID) },
	})

	// 1. First question request notifies once, naming the step and never any question text.
	current = &PendingQuestion{ID: "q-1", StepID: "plan"}
	n.HandleBatch(ctx, events.Batch{
		RunID:        "run-1",
		LastSequence: 3,
		Events:       []events.RunEvent{{RunID: "run-1", Sequence: 3, Status: "running"}},
	})
	if len(sent) != 1 {
		t.Fatalf("sent = %d, want 1", len(sent))
	}
	if sent[0].Kind != "agent_question" || sent[0].Title != "Question from agent" || sent[0].StepID != "plan" {
		t.Fatalf("unexpected notification: %+v", sent[0])
	}
	if !strings.Contains(sent[0].Body, "Step plan asks a question") || !strings.Contains(sent[0].Body, "Waiting for your answer") {
		t.Fatalf("unexpected body: %q", sent[0].Body)
	}

	// 2. Duplicate event for the same request does not notify again.
	n.HandleBatch(ctx, events.Batch{
		RunID:        "run-1",
		LastSequence: 3,
		Events:       []events.RunEvent{{RunID: "run-1", Sequence: 3, Status: "running"}},
	})
	if len(sent) != 1 {
		t.Fatalf("duplicate event sent another notification: %d", len(sent))
	}

	// 3. Step-level event while waiting does not notify.
	n.HandleBatch(ctx, events.Batch{
		RunID:        "run-1",
		LastSequence: 4,
		Events:       []events.RunEvent{{RunID: "run-1", StepID: "plan", Sequence: 4, Status: "running"}},
	})
	if len(sent) != 1 {
		t.Fatalf("step event sent notification: %d", len(sent))
	}

	// 4. After answer (PendingQuestion == nil), running event does not notify.
	current = nil
	n.HandleBatch(ctx, events.Batch{
		RunID:        "run-1",
		LastSequence: 4,
		Events:       []events.RunEvent{{RunID: "run-1", Sequence: 4, Status: "running"}},
	})
	if len(sent) != 1 {
		t.Fatalf("post-answer event sent notification: %d", len(sent))
	}

	// 5. A second question request later in the same run notifies again.
	current = &PendingQuestion{ID: "q-2", StepID: "review"}
	n.HandleBatch(ctx, events.Batch{
		RunID:        "run-1",
		LastSequence: 5,
		Events:       []events.RunEvent{{RunID: "run-1", Sequence: 5, Status: "running"}},
	})
	if len(sent) != 2 || sent[1].StepID != "review" || !strings.Contains(sent[1].Body, "Step review asks a question") {
		t.Fatalf("second request notification = %+v", sent)
	}

	// 6. Clicking opens the run.
	n.HandleResponse(sent[1].RunID)
	if len(opened) != 1 || opened[0] != "run-1" {
		t.Fatalf("opened = %v, want [run-1]", opened)
	}
}

func TestGapWithRunningEventStillReportsAnApproval(t *testing.T) {
	var sent []Notification
	n := NewNotifier(NotifierConfig{
		Send: func(note Notification) error { sent = append(sent, note); return nil },
		Describe: func(context.Context, string) (RunDescriptor, bool) {
			return RunDescriptor{Status: "awaiting_approval"}, true
		},
	})
	n.HandleBatch(t.Context(), events.Batch{
		RunID: "run-1", Gap: true, LastSequence: 7,
		Events: []events.RunEvent{{RunID: "run-1", Sequence: 4, Status: "running"}},
	})
	if len(sent) != 1 || sent[0].Kind != "awaiting_approval" {
		t.Fatalf("sent = %+v", sent)
	}
}
