package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
)

// Executions exposes consistent run snapshots, ordered replay, paginated history,
// and bounded attempt log reads without requiring a WebView.
type Executions struct {
	m        *Management
	store    *artifacts.Store
	hub      *events.Hub
	mu       sync.RWMutex
	saveFile SaveFileFunc
}

// ReplayPage holds a bounded, strictly ordered slice of durable run events.
type ReplayPage struct {
	RunID        string            `json:"runId"`
	Events       []events.RunEvent `json:"events"`
	LastSequence int64             `json:"lastSequence"`
	HasMore      bool              `json:"hasMore"`
}

// LogReadRequest bounds one forward, backward, or filtered attempt log read.
type LogReadRequest struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Cursor    int64  `json:"cursor"`
	Limit     int    `json:"limit"`
	MaxBytes  int    `json:"maxBytes"`
	Backward  bool   `json:"backward"`
	Stream    string `json:"stream"`
	Query     string `json:"query"`
}

// NewExecutions creates the execution read/stream service and connects post-commit
// storage transitions to the event hub. When a run enters awaiting_approval, the
// pending approval gate is persisted before notifying subscribers so snapshots
// loaded in response to the event already include the open decision request.
func NewExecutions(m *Management, store *artifacts.Store, hub *events.Hub) *Executions {
	if hub == nil {
		hub = events.NewHub(events.HubConfig{})
	}
	e := &Executions{m: m, store: store, hub: hub}
	m.db.SetEventHook(func(committed []storage.RunEvent) {
		if runID, stepID, ok := awaitingApprovalStep(committed); ok && store != nil {
			if _, err := ensurePendingGate(context.Background(), m.db, store, runID, stepID); err != nil {
				hub.PublishLog(events.LogChunk{
					RunID:     runID,
					StepID:    stepID,
					AttemptID: "approval",
					Stream:    "system",
					Text:      "Approval gate could not be opened automatically; reopen approval review after verifying workspace state.",
				})
			}
		}
		for _, ev := range committed {
			hub.PublishEvent(toHubEvent(ev))
		}
	})
	return e
}

func awaitingApprovalStep(committed []storage.RunEvent) (runID, stepID string, ok bool) {
	var runAwaiting bool
	for _, ev := range committed {
		if ev.Status != storage.AwaitingApproval {
			continue
		}
		if ev.Key.StepID != "" {
			runID = ev.Key.RunID
			stepID = ev.Key.StepID
		} else {
			runAwaiting = true
		}
	}
	return runID, stepID, runAwaiting && runID != "" && stepID != ""
}

func toHubEvent(ev storage.RunEvent) events.RunEvent {
	status := string(ev.Status)
	return events.RunEvent{
		RunID:      ev.Key.RunID,
		Sequence:   ev.Sequence,
		StepID:     ev.Key.StepID,
		AttemptID:  ev.Key.AttemptID,
		Status:     status,
		RecordedAt: ev.RecordedAt,
		Terminal:   events.IsTerminalRunEvent(ev.Key.StepID, status),
	}
}

func (e *Executions) redact(value string) string {
	if len(e.m.secrets) == 0 || value == "" {
		return value
	}
	return redact.Text(value, e.m.secrets...)
}

// ListRuns returns a keyset-paginated slice of run summaries ordered newest-first.
func (e *Executions) ListRuns(ctx context.Context, filter storage.HistoryFilter) (storage.HistoryPage, error) {
	page, err := e.m.db.ListRuns(ctx, filter)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidCursor) || errors.Is(err, storage.ErrInvalidFilter) {
			return storage.HistoryPage{}, errInvalid
		}
		return storage.HistoryPage{}, errStore
	}
	for i := range page.Items {
		page.Items[i].ProjectName = e.redact(page.Items[i].ProjectName)
		page.Items[i].WorkflowName = e.redact(page.Items[i].WorkflowName)
		page.Items[i].FailureReason = e.redact(page.Items[i].FailureReason)
		page.Items[i].CurrentStepID = e.redact(page.Items[i].CurrentStepID)
		page.Items[i].CurrentStepName = e.redact(page.Items[i].CurrentStepName)
	}
	return page, nil
}

// GetRunSnapshot returns a consistent transactional snapshot of one run at LastSequence.
func (e *Executions) GetRunSnapshot(ctx context.Context, runID string) (storage.RunDetail, error) {
	if strings.TrimSpace(runID) == "" {
		return storage.RunDetail{}, errInvalid
	}
	detail, err := e.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidFilter) {
			return storage.RunDetail{}, errInvalid
		}
		return storage.RunDetail{}, mapSafeError(err, errStore)
	}
	detail.ProjectName = e.redact(detail.ProjectName)
	detail.WorkflowName = e.redact(detail.WorkflowName)
	detail.Feedback = e.redact(detail.Feedback)
	for k, v := range detail.Inputs {
		detail.Inputs[k] = e.redact(v)
	}
	for i := range detail.Steps {
		for j := range detail.Steps[i].Attempts {
			detail.Steps[i].Attempts[j].Reason = e.redact(detail.Steps[i].Attempts[j].Reason)
		}
	}
	for i := range detail.Approvals {
		detail.Approvals[i].Feedback = e.redact(detail.Approvals[i].Feedback)
	}
	if detail.PendingApproval != nil {
		detail.PendingApproval.Feedback = e.redact(detail.PendingApproval.Feedback)
	}
	if detail.Worktree != nil && detail.Worktree.Folder != "" {
		if _, statErr := os.Lstat(detail.Worktree.Folder); errors.Is(statErr, os.ErrNotExist) {
			detail.Worktree.Missing = true
		}
	}
	return detail, nil
}

// ReplayRunEvents returns durable lifecycle events strictly after afterSequence.
func (e *Executions) ReplayRunEvents(ctx context.Context, runID string, afterSequence int64, limit int) (ReplayPage, error) {
	if strings.TrimSpace(runID) == "" || afterSequence < 0 {
		return ReplayPage{}, errInvalid
	}
	raw, hasMore, lastSeq, err := e.m.db.EventsAfterLimit(ctx, runID, afterSequence, limit)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidFilter) {
			return ReplayPage{}, errInvalid
		}
		return ReplayPage{}, errStore
	}
	out := make([]events.RunEvent, len(raw))
	for i, ev := range raw {
		out[i] = toHubEvent(ev)
	}
	return ReplayPage{
		RunID:        runID,
		Events:       out,
		LastSequence: lastSeq,
		HasMore:      hasMore,
	}, nil
}

// ReadAttemptLogs returns a bounded page of redacted log entries for a persisted attempt.
func (e *Executions) ReadAttemptLogs(ctx context.Context, req LogReadRequest) (artifacts.LogPage, error) {
	key := executor.AttemptKey{
		RunID:     strings.TrimSpace(req.RunID),
		StepID:    strings.TrimSpace(req.StepID),
		AttemptID: strings.TrimSpace(req.AttemptID),
	}
	if key.RunID == "" || key.StepID == "" || key.AttemptID == "" {
		return artifacts.LogPage{}, errInvalid
	}
	exists, err := e.m.db.AttemptExists(ctx, key)
	if err != nil || !exists {
		return artifacts.LogPage{}, errStore
	}
	page, err := e.store.ReadLogs(key, artifacts.LogReadOptions{
		Cursor:   req.Cursor,
		Limit:    req.Limit,
		MaxBytes: req.MaxBytes,
		Backward: req.Backward,
		Stream:   req.Stream,
		Query:    req.Query,
	})
	if err != nil {
		return artifacts.LogPage{}, errInvalid
	}
	for i := range page.Entries {
		page.Entries[i].Text = e.redact(page.Entries[i].Text)
	}
	return page, nil
}

// Non-bound helpers below keep Go channels and hub types out of Wails IPC bindings.

// AttachExecutionHub connects live attempt log streaming from Runs to Executions.
func AttachExecutionHub(r *Runs, e *Executions) {
	if r == nil || e == nil {
		return
	}
	r.mu.Lock()
	r.hub = e.hub
	r.mu.Unlock()
}

// SubscribeRun returns a batched live subscription scoped to one run.
func SubscribeRun(e *Executions, runID string) *events.Subscription {
	return e.hub.Subscribe(runID)
}

// SubscribeAllRuns returns a batched live subscription across all runs.
func SubscribeAllRuns(e *Executions) *events.Subscription {
	return e.hub.Subscribe("")
}

// ReconnectRun subscribes before loading the consistent snapshot and replays
// any durable events committed past the snapshot cursor so no transition is lost.
func ReconnectRun(ctx context.Context, e *Executions, runID string) (storage.RunDetail, []events.RunEvent, *events.Subscription, error) {
	sub := e.hub.Subscribe(runID)
	snap, err := e.GetRunSnapshot(ctx, runID)
	if err != nil {
		sub.Close()
		return storage.RunDetail{}, nil, nil, err
	}
	var missed []events.RunEvent
	after := snap.LastSequence
	for {
		page, err := e.ReplayRunEvents(ctx, runID, after, 0)
		if err != nil {
			sub.Close()
			return storage.RunDetail{}, nil, nil, err
		}
		missed = append(missed, page.Events...)
		if !page.HasMore || len(page.Events) == 0 {
			break
		}
		after = page.Events[len(page.Events)-1].Sequence
	}
	return snap, missed, sub, nil
}

// ShutdownExecutions detaches the storage event hook and closes all subscriptions.
func ShutdownExecutions(e *Executions) {
	if e == nil {
		return
	}
	if e.m != nil && e.m.db != nil {
		e.m.db.SetEventHook(nil)
	}
	if e.hub != nil {
		e.hub.Close()
	}
}
