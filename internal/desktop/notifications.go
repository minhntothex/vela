package desktop

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/minhntothex/vela/internal/events"
)

const maxSeenNotifications = 512

// Notification describes a sanitized run notification suitable for native OS
// banners and in-app toasts. Opening a notification navigates to RunID.
type Notification struct {
	ID       string `json:"id"`
	RunID    string `json:"runId"`
	StepID   string `json:"stepId,omitempty"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Sequence int64  `json:"sequence"`
}

// RunDescriptor summarizes redacted display metadata for a run.
type RunDescriptor struct {
	WorkflowName  string
	ProjectName   string
	TestStep      string
	CurrentStepID string
	FailureReason string
	Status        string
	LimitReached  bool
	// UsageLimit is set when a usage limit has just paused the run.
	UsageLimit *UsageLimit
	// PendingQuestion is set when an agent question request is waiting for an answer.
	PendingQuestion *PendingQuestion
}

// PendingQuestion identifies one open agent question request without its text.
type PendingQuestion struct {
	ID     string
	StepID string
}

// UsageLimit describes the subscription limit that paused a run.
type UsageLimit struct {
	Agent    string
	ResetsAt time.Time // Zero when unknown. Shown in its own time zone.
	Sequence int64     // Of the pause, so that each one notifies once.
}

// NotifierConfig injects storage, OS delivery, and navigation hooks so
// notification routing can be tested without Wails or a native window.
type NotifierConfig struct {
	Enabled  func(ctx context.Context) bool
	Describe func(ctx context.Context, runID string) (RunDescriptor, bool)
	Send     func(Notification) error
	Emit     func(Notification)
	OpenRun  func(runID string)
}

// Notifier turns durable run lifecycle batches into deduplicated completion,
// failure, and pending-decision notifications and routes clicks to the run.
type Notifier struct {
	cfg   NotifierConfig
	mu    sync.Mutex
	seen  map[string]struct{}
	order []string
}

func NewNotifier(cfg NotifierConfig) *Notifier {
	return &Notifier{
		cfg:  cfg,
		seen: make(map[string]struct{}),
	}
}

// HandleBatch inspects committed run events in batch and dispatches at most
// one notification per (runID, sequence) when notifications are enabled.
func (n *Notifier) HandleBatch(ctx context.Context, batch events.Batch) {
	if n == nil || batch.RunID == "" {
		return
	}
	var candidate *events.RunEvent
	for i := range batch.Events {
		ev := &batch.Events[i]
		if ev.StepID != "" {
			continue
		}
		if _, _, ok := classifyNotification(ev.Status); ok || ev.Status == "paused" || ev.Status == "running" {
			candidate = ev
		}
	}

	var desc RunDescriptor
	var hasDesc bool
	// If a slow-consumer gap dropped a non-terminal awaiting_approval or question transition,
	// consult the current snapshot so pending decisions still notify.
	if batch.Gap && batch.LastSequence > 0 && n.cfg.Describe != nil {
		desc, hasDesc = n.cfg.Describe(ctx, batch.RunID)
		if hasDesc {
			_, _, notify := classifyNotification(desc.Status)
			atLimit := desc.Status == "paused" && (desc.LimitReached || desc.UsageLimit != nil)
			asking := desc.Status == "running" && desc.PendingQuestion != nil && desc.PendingQuestion.ID != ""
			if atLimit || asking || (candidate == nil || candidate.Status == "running") && notify {
				ev := events.RunEvent{
					RunID:    batch.RunID,
					Sequence: batch.LastSequence,
					Status:   desc.Status,
				}
				candidate = &ev
			}
		}
	}
	if candidate == nil {
		return
	}
	if !hasDesc && n.cfg.Describe != nil {
		desc, hasDesc = n.cfg.Describe(ctx, candidate.RunID)
	}
	kind, title, ok := classifyNotification(candidate.Status)
	stepID := desc.CurrentStepID
	switch candidate.Status {
	case "paused":
		if !hasDesc || desc.Status != "paused" {
			return
		}
		switch {
		case desc.UsageLimit != nil:
			kind, title, ok = "usage_limit", "Usage limit reached", true
		case desc.LimitReached && desc.CurrentStepID != "":
			kind, title, ok = "loop_limit", "Loop limit reached", true
		default:
			return
		}
	case "running":
		if !hasDesc || desc.Status != "running" || desc.PendingQuestion == nil || desc.PendingQuestion.ID == "" {
			return
		}
		kind, title, ok = "agent_question", "Question from agent", true
		if desc.PendingQuestion.StepID != "" {
			stepID = desc.PendingQuestion.StepID
		}
	}
	if !ok || n.cfg.Enabled != nil && !n.cfg.Enabled(ctx) {
		return
	}
	id := fmt.Sprintf("vela:%s:%d", candidate.RunID, candidate.Sequence)
	seenID := id
	switch kind {
	case "loop_limit":
		seenID = "limit:" + candidate.RunID + ":" + desc.CurrentStepID
	case "usage_limit":
		// A batch with a gap ends at another sequence than the pause.
		seenID = fmt.Sprintf("usage:%s:%d", candidate.RunID, desc.UsageLimit.Sequence)
	case "agent_question":
		seenID = "question:" + candidate.RunID + ":" + desc.PendingQuestion.ID
		id = seenID
	}
	if !n.markSeen(seenID) {
		return
	}
	note := Notification{
		ID:       id,
		RunID:    candidate.RunID,
		StepID:   stepID,
		Kind:     kind,
		Title:    title,
		Body:     formatNotificationBody(kind, candidate.RunID, desc),
		Sequence: candidate.Sequence,
	}
	if n.cfg.Send != nil {
		_ = n.cfg.Send(note)
	}
	if n.cfg.Emit != nil {
		n.cfg.Emit(note)
	}
}

// NotifyAutoResumeStopped notifies once per (runID, sequence) when a planned
// automatic resume is dropped at its due time.
func (n *Notifier) NotifyAutoResumeStopped(ctx context.Context, runID string, sequence int64, reason string) {
	if n == nil || runID == "" || reason == "" {
		return
	}
	if n.cfg.Enabled != nil && !n.cfg.Enabled(ctx) {
		return
	}
	seenID := fmt.Sprintf("auto_resume:%s:%d", runID, sequence)
	if !n.markSeen(seenID) {
		return
	}
	var desc RunDescriptor
	if n.cfg.Describe != nil {
		desc, _ = n.cfg.Describe(ctx, runID)
	}
	var parts []string
	if name := strings.TrimSpace(desc.WorkflowName); name != "" {
		parts = append(parts, name)
	} else {
		parts = append(parts, "Run "+runID)
	}
	if proj := strings.TrimSpace(desc.ProjectName); proj != "" {
		parts = append(parts, proj)
	}
	parts = append(parts, reason)
	note := Notification{
		ID:       seenID,
		RunID:    runID,
		StepID:   desc.CurrentStepID,
		Kind:     "auto_resume_stopped",
		Title:    "Automatic resume stopped",
		Body:     strings.Join(parts, " · "),
		Sequence: sequence,
	}
	if n.cfg.Send != nil {
		_ = n.cfg.Send(note)
	}
	if n.cfg.Emit != nil {
		n.cfg.Emit(note)
	}
}

// HandleResponse routes an activated OS notification back to its run.
func (n *Notifier) HandleResponse(runID string) {
	if n == nil || n.cfg.OpenRun == nil {
		return
	}
	id := strings.TrimSpace(runID)
	if id == "" {
		return
	}
	n.cfg.OpenRun(id)
}

func (n *Notifier) markSeen(id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, exists := n.seen[id]; exists {
		return false
	}
	if len(n.order) >= maxSeenNotifications {
		oldest := n.order[0]
		n.order = n.order[1:]
		delete(n.seen, oldest)
	}
	n.seen[id] = struct{}{}
	n.order = append(n.order, id)
	return true
}

func classifyNotification(status string) (kind, title string, notify bool) {
	switch status {
	case "completed":
		return "completed", "Run completed", true
	case "failed":
		return "failed", "Run failed", true
	case "interrupted":
		return "failed", "Run interrupted", true
	case "awaiting_approval":
		return "awaiting_approval", "Approval required", true
	default:
		return "", "", false
	}
}

func formatNotificationBody(kind, runID string, desc RunDescriptor) string {
	var parts []string
	if step := strings.TrimSpace(desc.TestStep); step != "" {
		parts = append(parts, "Test of step "+step)
	} else if name := strings.TrimSpace(desc.WorkflowName); name != "" {
		parts = append(parts, name)
	} else {
		parts = append(parts, "Run "+runID)
	}
	if proj := strings.TrimSpace(desc.ProjectName); proj != "" {
		parts = append(parts, proj)
	}
	switch kind {
	case "usage_limit":
		agent := desc.UsageLimit.Agent
		switch agent {
		case "claude":
			agent = "Claude Code"
		case "codex":
			agent = "Codex"
		case "agy":
			agent = "Antigravity"
		}
		reset := "reset time unknown"
		if at := desc.UsageLimit.ResetsAt; !at.IsZero() {
			reset = "resets " + at.Format("Jan 2 at 15:04")
		}
		parts = append(parts, agent, reset)
	case "loop_limit":
		parts = append(parts, "Continue with the last result or cancel the run")
	case "agent_question":
		step := ""
		if desc.PendingQuestion != nil {
			step = strings.TrimSpace(desc.PendingQuestion.StepID)
		}
		if step == "" {
			step = strings.TrimSpace(desc.CurrentStepID)
		}
		if step != "" {
			parts = append(parts, "Step "+step+" asks a question · Waiting for your answer")
		} else {
			parts = append(parts, "Asks a question · Waiting for your answer")
		}
	case "awaiting_approval":
		if step := strings.TrimSpace(desc.CurrentStepID); step != "" {
			parts = append(parts, "Pending decision at "+step)
		} else {
			parts = append(parts, "Pending decision")
		}
	case "failed":
		if reason := strings.TrimSpace(desc.FailureReason); reason != "" {
			parts = append(parts, reason)
		}
	}
	return strings.Join(parts, " · ")
}
