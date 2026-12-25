package app

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workspace"
)

const (
	autoResumeCheckInterval = 30 * time.Second

	reasonAutoResumePending          = "Checking whether Vela can resume this run automatically."
	reasonAutoResumeCredit           = "Automatic resume is not used for a credit limit, because waiting does not lift it."
	reasonAutoResumeNoReset          = "Automatic resume cannot be planned because the reset time is unknown."
	reasonAutoResumeStepPolicy       = "Automatic resume is only allowed for read-only or read-files steps without MCP servers."
	reasonAutoResumeChangedFiles     = "Automatic resume cannot be planned because the limited attempt changed workspace files."
	reasonAutoResumeRestarted        = "Vela restarted after this run was confirmed. Resume it manually to allow automatic resume again."
	reasonAutoResumeCancelled        = "Automatic resume was cancelled. You can still resume the run manually."
	reasonAutoResumeWaitSlot         = "Waiting for a free run slot."
	reasonAutoResumeWaitWorkspace    = "Waiting for another run in this workspace to finish."
	reasonAutoResumePlanChanged      = "The workflow, project settings, agent profile or executable changed after confirmation."
	reasonAutoResumeTrustRemoved     = "Workflow review is no longer valid. Review and resume the run manually."
	reasonAutoResumeWorkspaceChanged = "Workspace files or Git state changed since the checkpoint."
	reasonAutoResumeSurvivors        = "Another run in this workspace may still have a running process."
	reasonAutoResumeFailed           = "Automatic resume could not start. Resume the run manually."
)

var (
	errAutoResumePlanChanged = errors.New("confirmed plan no longer matches")
	errAutoResumeSurvivor    = errors.New("workspace has possible survivor processes")
	errAutoResumeCancelled   = errors.New("automatic resume plan was cancelled")
)

// AutoResumeStatus describes the automatic-resume state of one run.
type AutoResumeStatus struct {
	Enabled   bool   `json:"enabled"`
	Used      int    `json:"used"`
	Max       int    `json:"max"`
	PlannedMS int64  `json:"plannedMs"`
	Waiting   bool   `json:"waiting"`
	Reason    string `json:"reason,omitempty"`
}

type autoResumePlan struct {
	sequence  int64
	due       time.Time
	waiting   bool
	cancelled bool
	reason    string
}

// AttachAutoResumeCallbacks wires UI event emission and dropped-plan
// notifications. Deliberately not a bound method.
func AttachAutoResumeCallbacks(r *Runs, onChange func(runID string), onDropped func(runID string, sequence int64, reason string)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.onAutoResumeChange = onChange
	r.onAutoResumeDrop = onDropped
	r.mu.Unlock()
}

// StartAutoResume runs a single wall-clock checker every 30 seconds.
// Deliberately not a bound method.
func StartAutoResume(r *Runs) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(autoResumeCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.checkAutoResumes(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func (r *Runs) now() time.Time {
	r.mu.Lock()
	clock := r.clock
	r.mu.Unlock()
	if clock != nil {
		return clock().Round(0)
	}
	// Strip the monotonic reading so sleep does not pause wall-clock checks.
	return time.Now().Round(0)
}

func (r *Runs) setClock(clock func() time.Time) {
	r.mu.Lock()
	r.clock = clock
	r.mu.Unlock()
}

func (r *Runs) setConfirmedPlan(runID string, plan *launchPlan) {
	if r == nil || runID == "" || plan == nil || plan.frozen.AutoResumeMax <= 0 {
		return
	}
	r.mu.Lock()
	if r.confirmed == nil {
		r.confirmed = make(map[string]*launchPlan)
	}
	r.confirmed[runID] = plan
	_, hadPlan := r.autoResume[runID]
	delete(r.autoResume, runID)
	cb := r.onAutoResumeChange
	r.mu.Unlock()
	if hadPlan && cb != nil {
		cb(runID)
	}
}

func (r *Runs) clearAutoResumeOnStop(runID string, terminal bool) {
	if r == nil || runID == "" {
		return
	}
	r.mu.Lock()
	if terminal {
		delete(r.confirmed, runID)
	}
	_, hadPlan := r.autoResume[runID]
	delete(r.autoResume, runID)
	cb := r.onAutoResumeChange
	r.mu.Unlock()
	if hadPlan && cb != nil {
		cb(runID)
	}
}

func isTerminalStatus(status storage.Status) bool {
	switch status {
	case storage.Completed, storage.Failed, storage.Cancelled, storage.Interrupted:
		return true
	default:
		return false
	}
}

func autoResumeIneligibleReason(c storage.Checkpoint, snap storage.RunSnapshot, detail storage.RunDetail, hasConfirmed bool) string {
	limit := detail.UsageLimit
	if limit.Kind != executor.LimitUsage {
		return reasonAutoResumeCredit
	}
	if limit.ResetsMS <= 0 {
		return reasonAutoResumeNoReset
	}
	sourceID := snap.Version.Definition.SourceID(limit.StepID)
	rec, ok := snap.Frozen.Agents[sourceID]
	if !ok || (rec.Level != "read-only" && rec.Level != "read-files") || rec.MCPServers {
		return reasonAutoResumeStepPolicy
	}
	if limit.ChangedWorkspace {
		return reasonAutoResumeChangedFiles
	}
	if c.AutoResumes >= snap.Frozen.AutoResumeMax {
		return fmt.Sprintf("Automatic resume reached its limit of %d resumes for this run.", snap.Frozen.AutoResumeMax)
	}
	if !hasConfirmed {
		return reasonAutoResumeRestarted
	}
	return ""
}

// afterWorkerEnd runs after the workspace lease is released and the worker is
// removed from r.active. It clears confirmed state for finished runs and plans
// automatic resume for runs paused at a usage limit.
func (r *Runs) afterWorkerEnd(runID string) {
	notifyChange := false
	defer func() {
		r.mu.Lock()
		delete(r.autoResumeSettling, runID)
		cb := r.onAutoResumeChange
		r.mu.Unlock()
		if notifyChange && cb != nil {
			cb(runID)
		}
	}()
	ctx := context.Background()
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		r.mu.Lock()
		delete(r.confirmed, runID)
		if _, had := r.autoResume[runID]; had {
			delete(r.autoResume, runID)
			notifyChange = true
		}
		r.mu.Unlock()
		return
	}
	if isTerminalStatus(c.Status) {
		r.mu.Lock()
		delete(r.confirmed, runID)
		if _, had := r.autoResume[runID]; had {
			delete(r.autoResume, runID)
			notifyChange = true
		}
		r.mu.Unlock()
		return
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil || snap.Frozen.AutoResumeMax <= 0 {
		return
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return
	}
	now := r.now()
	r.mu.Lock()
	if r.closing || c.Status != storage.Paused || detail.UsageLimit == nil {
		if _, had := r.autoResume[runID]; had {
			delete(r.autoResume, runID)
			notifyChange = true
		}
		r.mu.Unlock()
		return
	}
	if existing := r.autoResume[runID]; existing != nil && existing.sequence == c.LastSequence {
		r.mu.Unlock()
		return
	}
	hasConfirmed := r.confirmed[runID] != nil
	reason := autoResumeIneligibleReason(c, snap, detail, hasConfirmed)
	if reason != "" {
		r.autoResume[runID] = &autoResumePlan{
			sequence: c.LastSequence,
			reason:   reason,
		}
	} else {
		resetsAt := time.UnixMilli(detail.UsageLimit.ResetsMS).Round(0)
		due := resetsAt.Add(time.Minute)
		if !resetsAt.After(now) {
			due = now.Add(time.Minute)
		}
		r.autoResume[runID] = &autoResumePlan{
			sequence: c.LastSequence,
			due:      due,
		}
	}
	notifyChange = true
	r.mu.Unlock()
}

// AutoResumeStatus reports the current automatic-resume state of a run.
func (r *Runs) AutoResumeStatus(ctx context.Context, runID string) (AutoResumeStatus, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return AutoResumeStatus{}, errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return AutoResumeStatus{}, errStepTestRefusal
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return AutoResumeStatus{}, mapSafeError(err, errStore)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return AutoResumeStatus{}, mapSafeError(err, errStore)
	}
	if snap.Frozen.AutoResumeMax <= 0 {
		return AutoResumeStatus{}, nil
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return AutoResumeStatus{}, mapSafeError(err, errStore)
	}
	out := AutoResumeStatus{
		Enabled: true,
		Used:    c.AutoResumes,
		Max:     snap.Frozen.AutoResumeMax,
	}
	r.mu.Lock()
	active := r.hasActiveRunLocked(runID) || r.autoResumeSettling[runID]
	plan := r.autoResume[runID]
	var copied autoResumePlan
	hasPlan := false
	if plan != nil && plan.sequence == c.LastSequence {
		copied = *plan
		hasPlan = true
	}
	hasConfirmed := r.confirmed[runID] != nil
	r.mu.Unlock()

	if c.Status != storage.Paused || detail.UsageLimit == nil {
		return out, nil
	}
	if active {
		out.Reason = reasonAutoResumePending
		return out, nil
	}
	if hasPlan {
		if !copied.due.IsZero() {
			out.PlannedMS = copied.due.UnixMilli()
		}
		out.Waiting = copied.waiting
		out.Reason = copied.reason
		return out, nil
	}
	out.Reason = autoResumeIneligibleReason(c, snap, detail, hasConfirmed)
	return out, nil
}

// CancelAutoResume cancels a planned automatic resume. The user can still
// resume the run manually.
func (r *Runs) CancelAutoResume(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return errStepTestRefusal
	}
	var cb func(string)
	changed := false
	r.mu.Lock()
	if plan := r.autoResume[runID]; plan != nil && !plan.due.IsZero() {
		plan.due = time.Time{}
		plan.waiting = false
		plan.cancelled = true
		plan.reason = reasonAutoResumeCancelled
		cb = r.onAutoResumeChange
		changed = true
	}
	r.mu.Unlock()
	if changed && cb != nil {
		cb(runID)
	}
	return nil
}

// sameRemainingPlan compares the confirmed plan against a current resume plan
// for steps from from onward. Finished rows, resolved text and pending
// references may legitimately differ after a pause.
func sameRemainingPlan(confirmed, current *launchPlan, from int) bool {
	if confirmed == nil || current == nil {
		return false
	}
	if confirmed.key != current.key || confirmed.frozen.Workspace != current.frozen.Workspace ||
		confirmed.frozen.AutoResumeMax != current.frozen.AutoResumeMax ||
		!reflect.DeepEqual(confirmed.frozen.Worktree, current.frozen.Worktree) ||
		!reflect.DeepEqual(confirmed.frozen.Agents, current.frozen.Agents) {
		return false
	}
	remaining := make(map[string]bool)
	for i := max(from, 0); i < len(current.definition.Steps); i++ {
		remaining[current.definition.Steps[i].ID] = true
	}
	confirmedSteps := make(map[string]StepPreview, len(confirmed.preview.Steps))
	for _, row := range confirmed.preview.Steps {
		confirmedSteps[row.ID] = row
	}
	for _, row := range current.preview.Steps {
		if !remaining[row.ID] {
			continue
		}
		orig, ok := confirmedSteps[row.ID]
		if !ok {
			return false
		}
		if orig.Executable != row.Executable || orig.Profile != row.Profile ||
			orig.Policy != row.Policy || !reflect.DeepEqual(orig.Capabilities, row.Capabilities) {
			return false
		}
		if row.Executable != "" && !sameBinary(confirmed.binaries[orig.Executable], current.binaries[row.Executable]) {
			return false
		}
	}
	return true
}

type dueAutoResume struct {
	runID    string
	sequence int64
}

func (r *Runs) checkAutoResumes(ctx context.Context) {
	now := r.now()
	var due []dueAutoResume
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return
	}
	for runID, plan := range r.autoResume {
		if plan == nil || plan.due.IsZero() || plan.cancelled || now.Before(plan.due) {
			continue
		}
		if r.autoResumeInFlight[runID] {
			continue
		}
		r.autoResumeInFlight[runID] = true
		due = append(due, dueAutoResume{runID: runID, sequence: plan.sequence})
	}
	r.mu.Unlock()

	for _, item := range due {
		r.attemptAutoResume(ctx, item.runID, item.sequence)
		r.mu.Lock()
		delete(r.autoResumeInFlight, item.runID)
		r.mu.Unlock()
	}
}

func (r *Runs) dropAutoResume(runID string, sequence int64, reason string, notify bool) {
	var onChange func(string)
	var onDrop func(string, int64, string)
	shouldNotify := false
	changed := false
	r.mu.Lock()
	plan := r.autoResume[runID]
	if plan != nil && plan.sequence == sequence {
		if reason == "" {
			delete(r.autoResume, runID)
			changed = true
		} else if !plan.due.IsZero() {
			plan.due = time.Time{}
			plan.waiting = false
			plan.reason = reason
			changed = true
			shouldNotify = notify && !r.closing
		}
		onChange = r.onAutoResumeChange
		onDrop = r.onAutoResumeDrop
	}
	r.mu.Unlock()
	if changed && onChange != nil {
		onChange(runID)
	}
	if shouldNotify && onDrop != nil {
		onDrop(runID, sequence, reason)
	}
}

func (r *Runs) markAutoResumeWaiting(runID string, sequence int64, reason string) {
	var onChange func(string)
	changed := false
	r.mu.Lock()
	plan := r.autoResume[runID]
	if plan != nil && plan.sequence == sequence && !plan.due.IsZero() && !plan.cancelled {
		if !plan.waiting || plan.reason != reason {
			plan.waiting = true
			plan.reason = reason
			changed = true
			onChange = r.onAutoResumeChange
		}
	}
	r.mu.Unlock()
	if changed && onChange != nil {
		onChange(runID)
	}
}

func (r *Runs) attemptAutoResume(ctx context.Context, runID string, sequence int64) {
	r.mu.Lock()
	closing := r.closing
	confirmed := r.confirmed[runID]
	plan := r.autoResume[runID]
	stillPlanned := plan != nil && plan.sequence == sequence && !plan.due.IsZero() && !plan.cancelled
	r.mu.Unlock()
	if closing || !stillPlanned {
		return
	}

	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		r.dropAutoResume(runID, sequence, "", false)
		return
	}
	if c.Status != storage.Paused || c.LastSequence != sequence {
		r.dropAutoResume(runID, sequence, "", false)
		return
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil || snap.Frozen.AutoResumeMax <= 0 {
		r.dropAutoResume(runID, sequence, "", false)
		return
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil || detail.UsageLimit == nil {
		r.dropAutoResume(runID, sequence, "", false)
		return
	}
	if reason := autoResumeIneligibleReason(c, snap, detail, confirmed != nil); reason != "" {
		r.dropAutoResume(runID, sequence, reason, true)
		return
	}
	survivors, err := r.survivorRuns(ctx, snap.Frozen.Workspace, runID)
	if err != nil || len(survivors) > 0 {
		r.dropAutoResume(runID, sequence, reasonAutoResumeSurvivors, true)
		return
	}
	action := ConfirmAction{Kind: "resume"}
	initialPlan, detail, snap, err := r.planExisting(ctx, runID, runID, action)
	if err != nil {
		switch {
		case errors.Is(err, errWorktreeGone), errors.Is(err, errWorktreeCheck):
			r.dropAutoResume(runID, sequence, err.Error(), true)
		case errors.Is(err, ErrReviewRequired):
			r.dropAutoResume(runID, sequence, reasonAutoResumeTrustRemoved, true)
		default:
			r.dropAutoResume(runID, sequence, reasonAutoResumePlanChanged, true)
		}
		return
	}
	if !sameRemainingPlan(confirmed, initialPlan, c.NextStep) {
		r.dropAutoResume(runID, sequence, reasonAutoResumePlanChanged, true)
		return
	}

	_, err = r.launchReviewed(ctx, launchSpec{
		action:       action,
		sourceRunID:  runID,
		execRunID:    runID,
		excludeRunID: runID,
		initialPlan:  initialPlan,
		detail:       detail,
		snap:         snap,
		unattended:   true,
		beforeDispatch: func(dispatchCtx context.Context, checked *launchPlan) error {
			if !sameRemainingPlan(confirmed, checked, c.NextStep) {
				return errAutoResumePlanChanged
			}
			fresh, err := r.m.db.LoadCheckpoint(dispatchCtx, runID)
			if err != nil {
				return err
			}
			if fresh.Status != storage.Paused || fresh.LastSequence != sequence {
				return storage.ErrStale
			}
			if err := workspace.Verify(dispatchCtx, checked.frozen.Workspace, fresh.Workspace); err != nil {
				return err
			}
			r.mu.Lock()
			p := r.autoResume[runID]
			ok := !r.closing && p != nil && p.sequence == sequence && !p.cancelled && !p.due.IsZero()
			r.mu.Unlock()
			if !ok {
				return errAutoResumeCancelled
			}
			return r.m.db.UseAutoResume(dispatchCtx, runID, sequence, snap.Frozen.AutoResumeMax)
		},
		execute: func(runCtx context.Context, s *engine.Scheduler, _ *launchPlan) (engine.Execution, error) {
			return s.Resume(runCtx, runID)
		},
	})
	if err == nil {
		r.dropAutoResume(runID, sequence, "", false)
		return
	}
	if errors.Is(err, errConcurrency) {
		r.markAutoResumeWaiting(runID, sequence, reasonAutoResumeWaitSlot)
		return
	}
	if errors.Is(err, workspace.ErrBusy) {
		r.markAutoResumeWaiting(runID, sequence, reasonAutoResumeWaitWorkspace)
		return
	}
	if errors.Is(err, errAutoResumeCancelled) {
		return
	}
	r.mu.Lock()
	closing = r.closing
	r.mu.Unlock()
	if closing || ctx.Err() != nil {
		r.dropAutoResume(runID, sequence, "", false)
		return
	}
	if errors.Is(err, errControlStale) || errors.Is(err, storage.ErrStale) {
		fresh, loadErr := r.m.db.LoadCheckpoint(ctx, runID)
		if loadErr != nil || fresh.Status != storage.Paused || fresh.LastSequence != sequence {
			r.dropAutoResume(runID, sequence, "", false)
			return
		}
		r.dropAutoResume(runID, sequence, reasonAutoResumeFailed, true)
		return
	}
	switch {
	case errors.Is(err, errWorktreeGone), errors.Is(err, errWorktreeCheck):
		r.dropAutoResume(runID, sequence, err.Error(), true)
	case errors.Is(err, workspace.ErrChanged), errors.Is(err, workspace.ErrUnverified):
		r.dropAutoResume(runID, sequence, reasonAutoResumeWorkspaceChanged, true)
	case errors.Is(err, errAutoResumeSurvivor):
		r.dropAutoResume(runID, sequence, reasonAutoResumeSurvivors, true)
	case errors.Is(err, ErrReviewRequired):
		r.dropAutoResume(runID, sequence, reasonAutoResumeTrustRemoved, true)
	case errors.Is(err, errAutoResumePlanChanged), errors.Is(err, errProfileChanged),
		errors.Is(err, errProfileRemoved), errors.Is(err, errPolicy), errors.Is(err, errStart):
		r.dropAutoResume(runID, sequence, reasonAutoResumePlanChanged, true)
	default:
		r.dropAutoResume(runID, sequence, reasonAutoResumeFailed, true)
	}
}
