package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/gitrepo"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

const defaultApprovalTTL = 24 * time.Hour

const limitChangedFiles = "The attempt that hit the usage limit changed files, and those changes stay."

var (
	errControlStale           = errors.New("execution state changed; refresh before repeating this action")
	errUnsupportedInteraction = errors.New("interactive tool response is not supported or request is no longer active")
)

type livePermissionEntry struct {
	description string
	runID       string
	session     *engine.RuntimePermissions
	req         engine.PermissionRequest
	deliver     func(allow bool) error
}

// ControlPreviewRequest asks which steps an execution control would run or invalidate.
type ControlPreviewRequest struct {
	RunID  string `json:"runId"`
	Action string `json:"action"`
	StepID string `json:"stepId"`
}

// ControlPreview explains the exact step impact before applying an execution control.
type ControlPreview struct {
	Action           string   `json:"action"`
	Allowed          bool     `json:"allowed"`
	Reason           string   `json:"reason,omitempty"`
	ReusedSteps      []string `json:"reusedSteps,omitempty"`
	StepsToRun       []string `json:"stepsToRun,omitempty"`
	InvalidatedSteps []string `json:"invalidatedSteps,omitempty"`
	Summary          string   `json:"summary"`
	NeedsFeedback    bool     `json:"needsFeedback,omitempty"`
	Sequence         int64    `json:"sequence"`
	// SkippedByCondition steps appear in none of the three lists above.
	SkippedByCondition []string         `json:"skippedByCondition,omitempty"`
	MayBeSkipped       []string         `json:"mayBeSkipped,omitempty"`
	Bypasses           []ApprovalBypass `json:"bypasses,omitempty"`
	// ModelChoices holds, by source step ID, the models and efforts that a
	// rerun or a run again keeps from this run. They cannot be edited here.
	ModelChoices map[string]ModelChoice `json:"modelChoices,omitempty"`
	// UsageLimit is what a resume of a run paused at a usage limit passes. Its
	// reset time stays a number, for the page to show in the user's time zone.
	UsageLimit *storage.UsageLimit `json:"usageLimit,omitempty"`
	// AutoResume is true when the action continues or starts a run with
	// automatic resume enabled.
	AutoResume bool `json:"autoResume,omitempty"`
}

// StepControlRequest binds a retry or skip request to a specific checkpoint sequence.
type StepControlRequest struct {
	RunID    string `json:"runId"`
	StepID   string `json:"stepId"`
	Sequence int64  `json:"sequence"`
}

// LinkedRerunRequest starts a linked child run from StepID with optional literal agent feedback.
type LinkedRerunRequest struct {
	ParentRunID string `json:"parentRunId"`
	StepID      string `json:"stepId"`
	Sequence    int64  `json:"sequence"`
	Feedback    string `json:"feedback"`
}

// ApprovalDecisionRequest submits an explicit workflow decision bound to a gate ID and evidence digest.
type ApprovalDecisionRequest struct {
	RunID           string `json:"runId"`
	StepID          string `json:"stepId"`
	ApprovalID      string `json:"approvalId"`
	EvidenceVersion string `json:"evidenceVersion"`
	Decision        string `json:"decision"`
	Feedback        string `json:"feedback"`
}

// PermissionInteraction describes a pending runtime tool permission and whether the active adapter accepts replies.
type PermissionInteraction struct {
	ID          string `json:"id"`
	StepID      string `json:"stepId"`
	AttemptID   string `json:"attemptId"`
	Provider    string `json:"provider"`
	RequestID   string `json:"requestId"`
	ExpiresMS   int64  `json:"expiresMs"`
	Interactive bool   `json:"interactive"`
	Reason      string `json:"reason,omitempty"`
}

// PermissionResponseRequest answers one live, adapter-supported runtime permission request.
type PermissionResponseRequest struct {
	RunID        string `json:"runId"`
	PermissionID string `json:"permissionId"`
	Allow        bool   `json:"allow"`
}

// RegisterLivePermission attaches an interactive runtime permission responder for a live session.
// Call the returned unregister function when the request closes or the adapter disconnects.
func RegisterLivePermission(r *Runs, session *engine.RuntimePermissions, req engine.PermissionRequest, description string, deliver func(allow bool) error) func() {
	if r == nil || session == nil || req.ID == "" {
		return func() {}
	}
	r.mu.Lock()
	if r.livePermissions == nil {
		r.livePermissions = make(map[string]*livePermissionEntry)
	}
	r.livePermissions[req.ID] = &livePermissionEntry{
		description: description,
		runID:       req.Key.RunID,
		session:     session,
		req:         req,
		deliver:     deliver,
	}
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		delete(r.livePermissions, req.ID)
		r.mu.Unlock()
	}
}

func runResultFromExecution(id string, out engine.Execution, runErr error) RunResult {
	result := RunResult{
		ID:               id,
		Status:           string(out.Status),
		CleanupUncertain: errors.Is(runErr, executor.ErrCleanup),
	}
	if runErr != nil && out.Status != engine.Failed && out.Status != engine.Cancelled && out.Status != engine.Paused {
		result.Status = "unresolved"
	}
	for _, step := range out.Steps {
		if step.Status == engine.AwaitingApproval || step.Status == engine.Failed || step.Status == engine.Cancelled || step.Status == engine.Paused {
			result.Step = step.StepID
			break
		}
	}
	return result
}

func ensurePendingGate(ctx context.Context, db *storage.Store, store *artifacts.Store, runID, stepID string) (opened bool, err error) {
	if existing, err := db.LatestGate(ctx, runID, stepID); err == nil && existing.Decision == "pending" {
		return false, nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, storage.ErrStale) {
		return false, errStore
	}
	decisions := engine.Decisions{Store: db, Artifacts: store}
	if _, err := decisions.OpenGate(ctx, runID, stepID, time.Now().Add(defaultApprovalTTL)); err != nil {
		return false, mapSafeError(err, errControlStale)
	}
	return true, nil
}

func (r *Runs) openPendingGate(ctx context.Context, runID string, out engine.Execution) error {
	if out.Status != engine.AwaitingApproval {
		return nil
	}
	for _, step := range out.Steps {
		if step.Status != engine.AwaitingApproval {
			continue
		}
		opened, err := ensurePendingGate(ctx, r.m.db, r.store, runID, step.StepID)
		if err != nil {
			if r.hub != nil {
				r.hub.PublishLog(events.LogChunk{
					RunID:     runID,
					StepID:    step.StepID,
					AttemptID: "approval",
					Stream:    "system",
					Text:      "Approval gate could not be opened automatically; reopen approval review after verifying workspace state.",
				})
			}
			return err
		}
		if opened && r.hub != nil {
			if cp, cpErr := r.m.db.LoadCheckpoint(ctx, runID); cpErr == nil {
				r.hub.PublishEvent(events.RunEvent{
					RunID:    runID,
					Sequence: cp.LastSequence,
					Status:   string(storage.AwaitingApproval),
				})
			}
		}
		return nil
	}
	return nil
}

func (r *Runs) hasActiveRunLocked(runID string) bool {
	for _, w := range r.active {
		if w.id == runID {
			return true
		}
	}
	return false
}

func (r *Runs) activeByRunID(runID string) *worker {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.active {
		if w.id == runID {
			return w
		}
	}
	return nil
}

// verifyQuiescentCheckpoint is the desktop survivor check for reopened stores.
// Every step process starts only after BeginAttempt commits a running attempt
// (with uncertain=1 by default), and incomplete cleanup, timeout, cancellation,
// or interruption leaves uncertain=1 (while a crash or failed CommitOutcome
// leaves status='running' and uncertain=1). Staying fail-closed, this check
// passes only when no step or attempt is running, no attempt is uncertain, and
// the run is in a quiescent status (or a verified approved boundary).
func (r *Runs) verifyQuiescentCheckpoint(ctx context.Context, runID, workspaceDir string) error {
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return workspace.ErrUnverified
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil || snap.Frozen.Workspace == "" || snap.Frozen.Workspace != workspaceDir {
		return workspace.ErrUnverified
	}
	if err := r.checkCheckpointQuiescent(ctx, c); err != nil {
		return err
	}
	return nil
}

func (r *Runs) checkCheckpointQuiescent(ctx context.Context, c storage.Checkpoint) error {
	for _, step := range c.Steps {
		if step.Status == storage.Running {
			return workspace.ErrUnverified
		}
		for _, attempt := range step.Attempts {
			if attempt.Status == storage.Running {
				return workspace.ErrUnverified
			}
		}
	}
	if c.Uncertain {
		return engine.ErrUnknownOutcome
	}
	switch c.Status {
	case storage.Paused, storage.Failed, storage.Cancelled, storage.Completed, storage.AwaitingApproval:
		return nil
	case storage.Running:
		if r.m.db.CheckApprovedCursor(ctx, c.ID, c.LastSequence) == nil {
			return nil
		}
		return workspace.ErrUnverified
	default:
		return workspace.ErrUnverified
	}
}

func canSkipDefinitionStep(d workflow.Definition, frozen workflow.Frozen, stepID string) bool {
	index := -1
	for i, step := range d.Steps {
		if step.ID == stepID {
			index = i
			break
		}
	}
	if index < 0 || conditionReader(d, stepID) {
		return false
	}
	copyDef := d
	copyDef.Steps = slices.Clone(d.Steps)
	step := &copyDef.Steps[index]
	if step.Disabled || step.Type == workflow.Approval {
		return false
	}
	for _, out := range step.Outputs {
		if out.Required {
			return false
		}
	}
	for name, in := range copyDef.Inputs {
		if in.Required && strings.TrimSpace(frozen.Inputs[name]) == "" {
			return false
		}
	}
	for i, s := range copyDef.Steps {
		if !s.Disabled && s.Type == workflow.Agent {
			copyDef.Steps[i].Prompt = string(frozen.Prompts[d.SourceID(s.ID)])
			copyDef.Steps[i].PromptFile = ""
		}
	}
	step.Disabled = true
	return copyDef.Validate() == nil
}

func limitStep(d workflow.Definition, stepID string) bool {
	return slices.ContainsFunc(d.Steps, func(step workflow.Step) bool { return step.ID == stepID && step.Type.LoopLimit() })
}

// limitRefusal is why skip, retry and rerun refuse a limit record. A record
// whose last round passed is only a paused boundary, not a limit.
func limitRefusal(c storage.Checkpoint) error {
	if c.LimitReached {
		return errLimitReached
	}
	return mapSafeError(errControlStale, errControlStale)
}

func protectedStep(d workflow.Definition, stepID string) bool {
	for _, step := range d.Steps {
		if step.Type == workflow.Approval && !step.Disabled && step.Target == stepID {
			return true
		}
	}
	return false
}

func enabledStepIDs(steps []workflow.Step) []string {
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		if !s.Disabled {
			out = append(out, s.ID)
		}
	}
	return out
}

// loopOf names the loop that a limit record ends.
func loopOf(steps []storage.StepDetail, recordID string) string {
	for _, step := range steps {
		if step.StepID == recordID {
			return step.Loop
		}
	}
	return ""
}

func (r *Runs) canContinueApproved(ctx context.Context, runID string, c storage.Checkpoint) bool {
	return c.Status == storage.Running && r.activeByRunID(runID) == nil &&
		r.m.db.CheckApprovedCursor(ctx, runID, c.LastSequence) == nil
}

// PreviewControl explains which steps will be reused, invalidated, or executed before applying an action.
func (r *Runs) PreviewControl(ctx context.Context, req ControlPreviewRequest) (ControlPreview, error) {
	runID := strings.TrimSpace(req.RunID)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	stepID := strings.TrimSpace(req.StepID)
	if runID == "" || action == "" {
		return ControlPreview{}, errInvalid
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return ControlPreview{}, mapSafeError(err, errStore)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return ControlPreview{}, mapSafeError(err, errStore)
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return ControlPreview{}, mapSafeError(err, errStore)
	}
	if snap.Frozen.Test != nil && action != "cancel" {
		return ControlPreview{Action: action, Sequence: c.LastSequence, Reason: errStepTestRefusal.Error()}, nil
	}
	def := snap.Version.Definition
	steps := def.Steps
	name := func(id string) string { return storage.StepName(detail.Steps, id) }
	out := ControlPreview{Action: action, Sequence: c.LastSequence}
	requested := stepID
	if requested == "" && c.NextStep >= 0 && c.NextStep < len(steps) {
		requested = steps[c.NextStep].ID
	}
	if (action == "skip" || action == "retry" || action == "rerun") && limitStep(def, requested) {
		out.Reason = limitRefusal(c).Error()
		return out, nil
	}
	rerunFrom := ""
	checkProject := func() (string, error) {
		if !snap.Frozen.Managed || detail.ProjectID == "" || detail.WorkflowID == "" {
			return mapSafeError(ErrReviewRequired, errControlStale).Error(), nil
		}
		_, err := r.m.project(ctx, detail.ProjectID)
		if errors.Is(err, ErrProjectRemoved) {
			return err.Error(), nil
		}
		return "", err
	}
	checkReopened := func() string {
		if !r.m.db.Reopened(c) {
			return ""
		}
		if err := r.verifyQuiescentCheckpoint(ctx, runID, snap.Frozen.Workspace); err != nil {
			return mapSafeError(err, errControlStale).Error()
		}
		return ""
	}

	switch action {
	case "pause":
		if c.Status == storage.Running && r.activeByRunID(runID) != nil {
			out.Allowed = true
			out.Summary = "Pause execution cleanly at the next step boundary after the active step completes."
		} else {
			out.Reason = "Only an actively running execution can be paused."
		}
	case "cancel":
		if c.Status == storage.Running || c.Status == storage.Paused || c.Status == storage.AwaitingApproval {
			out.Allowed = true
			out.Summary = "Cancel this execution and prevent any remaining pending steps from starting."
		} else {
			out.Reason = "This execution has already stopped."
		}
	case "continue_limit":
		if c.Status != storage.Paused || c.Uncertain || !c.LimitReached || c.NextStep < 0 || c.NextStep >= len(steps) || !steps[c.NextStep].Type.LoopLimit() || stepID != "" && stepID != steps[c.NextStep].ID {
			out.Reason = errNotAtLimit.Error()
			return out, nil
		}
		reason, projErr := checkProject()
		if projErr != nil {
			return ControlPreview{}, projErr
		}
		if reason == "" {
			reason = checkReopened()
		}
		if reason != "" {
			out.Reason = reason
			return out, nil
		}
		if err := checkStoredWorktree(ctx, snap.Frozen.Worktree); err != nil {
			out.Reason = err.Error()
			return out, nil
		}
		if err := workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace); err != nil {
			out.Reason = mapSafeError(err, errControlStale).Error()
			return out, nil
		}
		out.Allowed = true
		out.Summary = "Continue with the last result and resume the run."
		out.ReusedSteps = enabledStepIDs(steps[:c.NextStep])
		out.StepsToRun = enabledStepIDs(steps[c.NextStep+1:])
	case "resume":
		if c.LimitReached {
			out.Reason = errLimitReached.Error()
			return out, nil
		}
		if c.Uncertain {
			out.Reason = "Attempt outcome is uncertain; inspect persisted state before continuing."
			return out, nil
		}
		if c.NextStep < 0 || c.NextStep >= len(steps) {
			out.Reason = "No remaining steps to resume."
			return out, nil
		}
		if c.Status == storage.Paused {
			reason, projErr := checkProject()
			if projErr != nil {
				return ControlPreview{}, projErr
			}
			if reason != "" {
				out.Reason = reason
				return out, nil
			}
			if reason := checkReopened(); reason != "" {
				out.Reason = reason
				return out, nil
			}
			if err := checkStoredWorktree(ctx, snap.Frozen.Worktree); err != nil {
				out.Reason = err.Error()
				return out, nil
			}
			if err := workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace); err != nil {
				out.Reason = mapSafeError(err, errControlStale).Error()
				return out, nil
			}
			out.Allowed = true
			out.ReusedSteps = enabledStepIDs(steps[:c.NextStep])
			out.StepsToRun = enabledStepIDs(steps[c.NextStep:])
			if steps[c.NextStep].Type.LoopLimit() {
				out.Summary = fmt.Sprintf("Resume to finish loop %s without repeating completed earlier steps.", loopOf(detail.Steps, steps[c.NextStep].ID))
			} else {
				out.Summary = fmt.Sprintf("Resume from step %s without repeating completed earlier steps.", name(steps[c.NextStep].ID))
			}
			if out.UsageLimit = detail.UsageLimit; out.UsageLimit != nil && out.UsageLimit.ChangedWorkspace {
				out.Summary += " " + limitChangedFiles
			}
			break
		}
		if r.canContinueApproved(ctx, runID, c) {
			reason, projErr := checkProject()
			if projErr != nil {
				return ControlPreview{}, projErr
			}
			if reason != "" {
				out.Reason = reason
				return out, nil
			}
			if reason := checkReopened(); reason != "" {
				out.Reason = reason
				return out, nil
			}
			if err := checkStoredWorktree(ctx, snap.Frozen.Worktree); err != nil {
				out.Reason = err.Error()
				return out, nil
			}
			if err := workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace); err != nil {
				out.Reason = mapSafeError(err, errControlStale).Error()
				return out, nil
			}
			out.Allowed = true
			out.ReusedSteps = enabledStepIDs(steps[:c.NextStep])
			out.StepsToRun = enabledStepIDs(steps[c.NextStep:])
			out.Summary = fmt.Sprintf("Continue approved execution from step %s after revalidating evidence.", name(steps[c.NextStep].ID))
			break
		}
		out.Reason = "Only a paused or approved-boundary execution can be resumed."
	case "retry":
		if c.Uncertain {
			out.Reason = "Attempt outcome is uncertain and cannot be retried automatically."
			return out, nil
		}
		if c.Status != storage.Failed || c.NextStep < 0 || c.NextStep >= len(steps) {
			out.Reason = "Only a failed step can be retried."
			return out, nil
		}
		target := steps[c.NextStep].ID
		if stepID != "" && stepID != target {
			out.Reason = fmt.Sprintf("Only the failed step (%s) can be retried in place; use Rerun from step for earlier steps.", name(target))
			return out, nil
		}
		if exemptedTarget(def, c, target) {
			out.Reason = reasonExemptRetry
			return out, nil
		}
		if protectedStep(def, target) {
			out.Reason = "Approval-protected steps require a linked rerun through the approval gate."
			return out, nil
		}
		reason, projErr := checkProject()
		if projErr != nil {
			return ControlPreview{}, projErr
		}
		if reason != "" {
			out.Reason = reason
			return out, nil
		}
		if reason := checkReopened(); reason != "" {
			out.Reason = reason
			return out, nil
		}
		if err := checkStoredWorktree(ctx, snap.Frozen.Worktree); err != nil {
			out.Reason = err.Error()
			return out, nil
		}
		if err := workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace); err != nil {
			out.Reason = mapSafeError(err, errControlStale).Error()
			return out, nil
		}
		out.Allowed = true
		out.ReusedSteps = enabledStepIDs(steps[:c.NextStep])
		out.StepsToRun = enabledStepIDs(steps[c.NextStep:])
		out.Summary = fmt.Sprintf("Retry failed step %s in place, keeping previous attempt history and logs.", name(target))
	case "skip":
		if c.Uncertain {
			out.Reason = "Attempt outcome is uncertain; skipping is blocked."
			return out, nil
		}
		if (c.Status != storage.Paused && c.Status != storage.Failed) || c.NextStep < 0 || c.NextStep >= len(steps) {
			out.Reason = "Only a paused or failed current step can be skipped."
			return out, nil
		}
		target := steps[c.NextStep].ID
		if stepID != "" && stepID != target {
			out.Reason = fmt.Sprintf("Only the current stopped step (%s) can be skipped.", name(target))
			return out, nil
		}
		if !canSkipDefinitionStep(def, snap.Frozen, target) {
			out.Reason = "This step produces required outputs or is an approval gate and cannot be skipped."
			if conditionReader(def, target) {
				out.Reason = reasonConditionReader
			}
			return out, nil
		}
		if reason := checkReopened(); reason != "" {
			out.Reason = reason
			return out, nil
		}
		out.Allowed = true
		out.ReusedSteps = enabledStepIDs(steps[:c.NextStep])
		if c.NextStep+1 < len(steps) {
			out.StepsToRun = enabledStepIDs(steps[c.NextStep+1:])
			out.Summary = fmt.Sprintf("Mark step %s as skipped and leave the run paused at %s.", name(target), name(steps[c.NextStep+1].ID))
		} else {
			out.Summary = fmt.Sprintf("Mark final step %s as skipped and complete the run.", name(target))
		}
	case "rerun":
		if c.Uncertain {
			out.Reason = "Attempt outcome is uncertain; linked rerun is blocked until reviewed."
			return out, nil
		}
		if c.Status != storage.Completed && c.Status != storage.Failed && c.Status != storage.Cancelled {
			out.Reason = "Stop the active execution before starting a linked rerun."
			return out, nil
		}
		if stepID == "" {
			if c.NextStep < len(steps) {
				stepID = steps[c.NextStep].ID
			} else if len(steps) > 0 {
				stepID = steps[0].ID
			}
		}
		probe := storage.RerunRequest{ParentID: runID, RunID: "preview-child", StepID: stepID, Sequence: c.LastSequence}
		start, startErr := storage.RerunStart(snap, probe)
		if startErr != nil || start > c.NextStep {
			out.Reason = "This step cannot be rerun from the current checkpoint (earlier completed steps or approval rules apply)."
			return out, nil
		}
		reason, projErr := checkProject()
		if projErr != nil {
			return ControlPreview{}, projErr
		}
		if reason != "" {
			out.Reason = reason
			return out, nil
		}
		if reason := checkReopened(); reason != "" {
			out.Reason = reason
			return out, nil
		}
		if err := checkStoredWorktree(ctx, snap.Frozen.Worktree); err != nil {
			out.Reason = err.Error()
			return out, nil
		}
		if err := workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace); err != nil {
			out.Reason = mapSafeError(err, errControlStale).Error()
			return out, nil
		}
		out.Allowed = true
		rerunFrom = steps[start].ID
		out.ReusedSteps = enabledStepIDs(steps[:start])
		out.StepsToRun = enabledStepIDs(steps[start:])
		for i := start; i < len(c.Steps); i++ {
			if c.Steps[i].Status == storage.Completed || c.Steps[i].Status == storage.AwaitingApproval {
				out.InvalidatedSteps = append(out.InvalidatedSteps, c.Steps[i].StepID)
			}
		}
		for _, s := range steps {
			if s.ID == stepID && s.Type == workflow.Agent {
				out.NeedsFeedback = true
				break
			}
		}
		out.Summary = fmt.Sprintf("Create a linked rerun starting from %s. Completed upstream steps are reused; downstream steps and approvals run fresh.", name(steps[start].ID))
	case "run_again":
		if c.Status == storage.Running || c.Status == storage.Paused || c.Status == storage.AwaitingApproval {
			out.Reason = "Wait for or cancel this run before starting a fresh run."
			return out, nil
		}
		reason, projErr := checkProject()
		if projErr != nil {
			return ControlPreview{}, projErr
		}
		if reason != "" {
			out.Reason = reason
			return out, nil
		}
		out.Allowed = true
		out.StepsToRun = enabledStepIDs(steps)
		out.Summary = "Start a brand new run from step 1 with a fresh snapshot. No prior attempts, outputs, or approvals are reused."
	default:
		return ControlPreview{}, errInvalid
	}
	if out.Allowed && action != "pause" && action != "cancel" {
		if action != "skip" && snap.Frozen.AutoResumeMax > 0 {
			out.AutoResume = true
		}
		prior := continuation(snap, c, ConfirmAction{Kind: action, StepID: rerunFrom})
		frozen := snap.Frozen
		switch action {
		case "skip":
			// The current step is skipped by hand, so no condition decides it.
			prior.from++
		case "run_again":
			// The new run reviews context again, so its values are not known here.
			frozen.Context = map[string]workflow.ContextReference{}
		}
		applyForecast(&out, def, forecast(def, frozen, prior), prior.from)
		// Say the refusal here, not after the user has chosen the action.
		switch action {
		case "rerun", "run_again":
			choices, err := keptChoices(def, frozen, prior)
			if err != nil {
				return ControlPreview{Action: action, Sequence: c.LastSequence, Reason: err.Error()}, nil
			}
			out.ModelChoices = choices
		case "resume", "retry", "continue_limit":
			refusal, err := r.recordRefusal(ctx, def, frozen, prior)
			if err != nil {
				return ControlPreview{}, err
			}
			if refusal != nil {
				return ControlPreview{Action: action, Sequence: c.LastSequence, Reason: refusal.Error()}, nil
			}
		}
	}
	return out, nil
}

// PauseRun requests a clean pause at the next step boundary for an active run.
func (r *Runs) PauseRun(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return errStepTestRefusal
	}
	w := r.activeByRunID(runID)
	if w == nil {
		return errControlStale
	}
	if err := w.scheduler.Pause(ctx, runID); err != nil {
		return errControlStale
	}
	return nil
}

// CancelActiveRun cancels a running, paused, or approval-waiting execution by run ID.
func (r *Runs) CancelActiveRun(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return errInvalid
	}
	if w := r.activeByRunID(runID); w != nil {
		if err := w.scheduler.Cancel(ctx, runID); err != nil {
			w.cancel()
		}
		return nil
	}
	if err := r.m.db.RequestControl(ctx, runID, storage.CancelRequested, false); err != nil {
		return errControlStale
	}
	r.clearAutoResumeOnStop(runID, true)
	return nil
}

// SkipStep marks a permitted paused or failed current step as skipped without dispatching the next step.
func (r *Runs) SkipStep(ctx context.Context, req StepControlRequest) error {
	runID := strings.TrimSpace(req.RunID)
	stepID := strings.TrimSpace(req.StepID)
	if runID == "" || stepID == "" || req.Sequence <= 0 {
		return errInvalid
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return mapSafeError(err, errStore)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return mapSafeError(err, errStore)
	}
	if snap.Frozen.Test != nil {
		return errStepTestRefusal
	}
	if limitStep(snap.Version.Definition, stepID) {
		return limitRefusal(c)
	}
	if r.m.db.Reopened(c) {
		if err := r.verifyQuiescentCheckpoint(ctx, runID, snap.Frozen.Workspace); err != nil {
			return mapSafeError(err, errControlStale)
		}
	}
	s := &engine.Scheduler{
		Snapshots:      r.m.db,
		Artifacts:      r.store,
		CheckSurvivors: r.verifyQuiescentCheckpoint,
		AllowSkip: func(_, id string) bool {
			return canSkipDefinitionStep(snap.Version.Definition, snap.Frozen, id)
		},
	}
	if err := s.Skip(ctx, runID, stepID, req.Sequence); err != nil {
		if !canSkipDefinitionStep(snap.Version.Definition, snap.Frozen, stepID) && conditionReader(snap.Version.Definition, stepID) {
			return errors.New(reasonConditionReader)
		}
		return errControlStale
	}
	terminal := false
	if after, loadErr := r.m.db.LoadCheckpoint(ctx, runID); loadErr == nil {
		terminal = isTerminalStatus(after.Status)
	}
	r.clearAutoResumeOnStop(runID, terminal)
	return nil
}

// ReopenApproval verifies current evidence and opens a fresh pending approval gate
// when an approval checkpoint has an expired or missing pending request.
func (r *Runs) ReopenApproval(ctx context.Context, runID, stepID string) (storage.ApprovalSummary, error) {
	runID = strings.TrimSpace(runID)
	stepID = strings.TrimSpace(stepID)
	if runID == "" || stepID == "" {
		return storage.ApprovalSummary{}, errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return storage.ApprovalSummary{}, errStepTestRefusal
	}
	decisions := engine.Decisions{Store: r.m.db, Artifacts: r.store}
	gate, err := decisions.OpenGate(ctx, runID, stepID, time.Now().Add(defaultApprovalTTL))
	if err != nil {
		return storage.ApprovalSummary{}, mapSafeError(err, errControlStale)
	}
	evidence := make([]storage.ArtifactSummary, 0, len(gate.Scope.Evidence))
	for _, m := range gate.Scope.Evidence {
		evidence = append(evidence, storage.ArtifactSummary{
			RunID:     m.Key.RunID,
			StepID:    m.Key.StepID,
			AttemptID: m.Key.AttemptID,
			Name:      m.Name,
			Source:    string(m.Source),
			Filename:  m.Filename,
			Size:      m.Size,
			SHA256:    hex.EncodeToString(m.SHA256[:]),
		})
	}
	return storage.ApprovalSummary{
		ID:              gate.ID,
		StepID:          gate.Scope.StepID,
		Target:          gate.Scope.Target,
		Action:          gate.Scope.Action,
		Decision:        gate.Decision,
		Feedback:        gate.Feedback,
		EvidenceVersion: hex.EncodeToString(gate.EvidenceVersion[:]),
		ExpiresMS:       gate.ExpiresMS,
		CreatedMS:       gate.CreatedMS,
		DecidedMS:       gate.DecidedMS,
		Evidence:        evidence,
	}, nil
}

// planExisting enforces the same trust, project, version, and binary checks
// as StartRun before any continuation, retry, linked rerun, approval dispatch, or run-again.
func (r *Runs) planExisting(ctx context.Context, runID, execRunID string, action ConfirmAction) (*launchPlan, storage.RunDetail, storage.RunSnapshot, error) {
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, mapSafeError(err, errStore)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, mapSafeError(err, errStore)
	}
	if !snap.Frozen.Managed || detail.ProjectID == "" || detail.WorkflowID == "" {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, ErrReviewRequired
	}
	var stored *workflow.Definition
	if action.Kind != "run_again" {
		stored = &snap.Version.Definition
	}
	v, err := r.m.prepareFrom(ctx, detail.ProjectID, detail.WorkflowID, snap.Frozen.Inputs, false, stored)
	if err != nil {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, err
	}
	expectedProject := snap.Frozen.Workspace
	if snap.Frozen.Worktree != nil {
		expectedProject = snap.Frozen.Worktree.Project
	}
	if !v.review.Trusted || v.key.VersionID != snap.Version.ID || v.frozen.Workspace != expectedProject {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, ErrReviewRequired
	}
	if snap.Frozen.Worktree != nil && action.Kind != "run_again" {
		if err := checkStoredWorktree(ctx, snap.Frozen.Worktree); err != nil {
			return nil, storage.RunDetail{}, storage.RunSnapshot{}, err
		}
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, mapSafeError(err, errStore)
	}
	l, err := r.planFrom(ctx, RunRequest{
		ProjectID:  detail.ProjectID,
		WorkflowID: detail.WorkflowID,
		VersionID:  snap.Version.ID,
		Digest:     v.key.Digest,
		Inputs:     snap.Frozen.Inputs,
		AutoResume: snap.Frozen.AutoResumeMax > 0,
		Worktree:   snap.Frozen.Worktree != nil,
		runID:      execRunID,
	}, continuation(snap, c, action))
	if err != nil {
		return nil, storage.RunDetail{}, storage.RunSnapshot{}, err
	}
	return l, detail, snap, nil
}

type launchSpec struct {
	action         ConfirmAction
	sourceRunID    string
	execRunID      string
	parentRunID    string
	excludeRunID   string
	initialPlan    *launchPlan
	detail         storage.RunDetail
	snap           storage.RunSnapshot
	survivors      []storage.WorkspaceRisk
	unattended     bool
	beforeDispatch func(ctx context.Context, checked *launchPlan) error
	execute        func(runCtx context.Context, s *engine.Scheduler, checked *launchPlan) (engine.Execution, error)
}

// runReviewed enforces trusted review, an existing project, native confirmation, unique worker
// reservation, workspace lease acquisition, and post-confirmation plan stability before
// committing any state transition or launching execution asynchronously.
// It returns once step dispatch has started (so UI controls stay usable and child runs
// open immediately), while reporting all admission and pre-dispatch errors synchronously.
func (r *Runs) runReviewed(
	ctx context.Context,
	action ConfirmAction,
	sourceRunID string,
	execRunID string,
	parentRunID string,
	beforeDispatch func(ctx context.Context, checked *launchPlan) error,
	execute func(runCtx context.Context, s *engine.Scheduler, checked *launchPlan) (engine.Execution, error),
) (RunResult, error) {
	initialPlan, detail, snap, err := r.planExisting(ctx, sourceRunID, execRunID, action)
	if err != nil {
		return RunResult{}, mapSafeError(err, errControlStale)
	}
	excludeRunID := sourceRunID
	if action.Kind == "run_again" {
		excludeRunID = ""
	}
	survivors, err := r.survivorRuns(ctx, initialPlan.frozen.Workspace, excludeRunID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errControlStale)
	}
	shown := initialPlan.preview
	if initialPlan.preview.Worktree != nil && initialPlan.preview.Worktree.New {
		lacks, err := fillWorktreeLacks(ctx, initialPlan.repo, initialPlan.preview.Worktree)
		if err != nil {
			return RunResult{}, mapSafeError(err, errControlStale)
		}
		shown.Worktree = lacks
	}
	if len(survivors) > 0 {
		addWarning(&shown, survivorWarning)
	}
	if action.Kind == "resume" && detail.UsageLimit != nil && detail.UsageLimit.ChangedWorkspace {
		addWarning(&shown, limitChangedFiles)
	}
	confirmAction := action
	if name := storage.StepName(detail.Steps, action.StepID); name != action.StepID {
		confirmAction.DisplayStep = name
	}
	confirmCtx, tooLong := confirmationContext(WithConfirmAction(ctx, confirmAction))
	if r.confirm == nil || !r.confirm(confirmCtx, initialPlan.review, shown, true) {
		if *tooLong {
			return RunResult{}, errConfirmationTooLong
		}
		if ctx.Err() != nil {
			return RunResult{}, errStart
		}
		return RunResult{}, mapSafeError(errDeclined, errStart)
	}
	if ctx.Err() != nil {
		return RunResult{}, errStart
	}
	return r.launchReviewed(ctx, launchSpec{
		action:         action,
		sourceRunID:    sourceRunID,
		execRunID:      execRunID,
		parentRunID:    parentRunID,
		excludeRunID:   excludeRunID,
		initialPlan:    initialPlan,
		detail:         detail,
		snap:           snap,
		survivors:      survivors,
		beforeDispatch: beforeDispatch,
		execute:        execute,
	})
}

// launchReviewed performs reservation, lease acquisition, second planning,
// survivor checks and asynchronous launch for both confirmed manual controls
// and unattended automatic resumes.
func (r *Runs) launchReviewed(ctx context.Context, spec launchSpec) (RunResult, error) {
	action := spec.action
	sourceRunID := spec.sourceRunID
	execRunID := spec.execRunID
	parentRunID := spec.parentRunID
	excludeRunID := spec.excludeRunID
	initialPlan := spec.initialPlan
	detail := spec.detail
	snap := spec.snap

	r.mu.Lock()
	if r.hasActiveRunLocked(execRunID) || (parentRunID != "" && r.hasActiveRunLocked(parentRunID)) {
		r.mu.Unlock()
		return RunResult{}, mapSafeError(errControlStale, errControlStale)
	}
	if r.closing || ctx.Err() != nil {
		r.mu.Unlock()
		return RunResult{}, errStart
	}
	if len(r.active) >= initialPlan.settings.MaxConcurrentRuns {
		r.mu.Unlock()
		return RunResult{}, mapSafeError(errConcurrency, errStart)
	}
	// Background execution must outlive the Wails request context; CancelActiveRun
	// and ShutdownRuns own cancellation and wait on r.wg.
	runCtx, cancel := context.WithCancel(context.Background())
	scheduler := &engine.Scheduler{
		Snapshots:      r.m.db,
		Artifacts:      r.store,
		LogSecrets:     r.m.secrets,
		Ask:            r.askQuestion,
		Revalidate:     engine.Decisions{Store: r.m.db, Artifacts: r.store}.Revalidate,
		CheckSurvivors: r.verifyQuiescentCheckpoint,
		AllowSkip: func(_, stepID string) bool {
			return action.Kind == "continue_limit" && stepID == action.StepID || canSkipDefinitionStep(snap.Version.Definition, snap.Frozen, stepID)
		},
	}
	if r.hub != nil {
		hub := r.hub
		scheduler.OnLog = func(key executor.AttemptKey, entry artifacts.LogEntry) {
			hub.PublishLog(events.LogChunk{
				RunID:     key.RunID,
				StepID:    key.StepID,
				AttemptID: key.AttemptID,
				Seq:       entry.Seq,
				Timestamp: entry.Timestamp,
				Stream:    entry.Stream,
				Text:      entry.Text,
				Offset:    entry.Offset,
				EndOffset: entry.EndOffset,
				Truncated: entry.Truncated,
			})
		}
	}
	key := "run:" + execRunID
	r.active[key] = &worker{id: execRunID, scheduler: scheduler, cancel: cancel}
	r.wg.Add(1)
	r.mu.Unlock()

	launched := false
	var lease *workspace.Lease
	var createdWT *gitrepo.Worktree
	defer func() {
		if launched {
			return
		}
		cancel()
		if lease != nil {
			_ = lease.Release(true)
		}
		r.undoWorktreeIfUnstarted(execRunID, createdWT)
		r.mu.Lock()
		delete(r.active, key)
		r.mu.Unlock()
		r.wg.Done()
	}()

	var checked *launchPlan
	var err error
	newWorktree := initialPlan.preview.Worktree != nil && initialPlan.preview.Worktree.New
	if newWorktree {
		checked, _, _, err = r.planExisting(ctx, sourceRunID, execRunID, action)
		if err != nil {
			return RunResult{}, mapSafeError(err, errStart)
		}
		if !samePlan(initialPlan, checked) {
			return RunResult{}, errStart
		}
		r.mu.Lock()
		closing := r.closing
		full := len(r.active) > checked.settings.MaxConcurrentRuns
		r.mu.Unlock()
		if closing {
			return RunResult{}, errStart
		}
		if full {
			return RunResult{}, mapSafeError(errConcurrency, errStart)
		}
		if ctx.Err() != nil {
			return RunResult{}, errStart
		}
		wt, wtErr := r.createWorktree(ctx, checked)
		if wtErr != nil {
			return RunResult{}, mapSafeError(wtErr, errStart)
		}
		createdWT = &wt
		var leaseErr error
		lease, leaseErr = workspace.Acquire(checked.frozen.Workspace, execRunID, checked.definition.Steps, nil)
		if leaseErr != nil {
			return RunResult{}, mapSafeError(leaseErr, errStart)
		}
		if lease.Path() != checked.frozen.Workspace || lease.Check() != nil {
			return RunResult{}, errStart
		}
	} else {
		var leaseErr error
		lease, leaseErr = workspace.Acquire(snap.Frozen.Workspace, execRunID, snap.Version.Definition.Steps, nil)
		if leaseErr != nil {
			return RunResult{}, mapSafeError(leaseErr, errStart)
		}

		checked, _, _, err = r.planExisting(ctx, sourceRunID, execRunID, action)
		if err != nil {
			return RunResult{}, mapSafeError(err, errStart)
		}
		if !samePlan(initialPlan, checked) || lease.Path() != checked.frozen.Workspace || lease.Check() != nil {
			return RunResult{}, errStart
		}
	}
	r.mu.Lock()
	closing := r.closing
	full := len(r.active) > checked.settings.MaxConcurrentRuns
	r.mu.Unlock()
	if closing {
		return RunResult{}, errStart
	}
	if full {
		return RunResult{}, mapSafeError(errConcurrency, errStart)
	}
	if ctx.Err() != nil {
		return RunResult{}, errStart
	}
	if _, err := r.m.project(ctx, detail.ProjectID); err != nil {
		return RunResult{}, mapSafeError(err, errStart)
	}
	if lease.Check() != nil {
		return RunResult{}, errStart
	}
	if spec.unattended {
		current, err := r.survivorRuns(ctx, checked.frozen.Workspace, excludeRunID)
		if err != nil {
			return RunResult{}, mapSafeError(err, errControlStale)
		}
		if len(current) > 0 {
			return RunResult{}, errAutoResumeSurvivor
		}
	} else {
		if err := r.acknowledgeSurvivors(ctx, checked.frozen.Workspace, excludeRunID, spec.survivors); err != nil {
			return RunResult{}, mapSafeError(err, errControlStale)
		}
	}

	if checked.hasAGY() {
		if err := r.waitAGYSweep(ctx); err != nil {
			return RunResult{}, errStart
		}
		agyDir, err := r.ensureAGYDir()
		if err != nil {
			return RunResult{}, mapSafeError(err, errStart)
		}
		checked.setAGYPrivateDir(agyDir)
	}
	scheduler.RevalidateWorkspace = func(_ context.Context, runID, path string) error {
		allowed := runID == execRunID || (parentRunID != "" && runID == parentRunID)
		if !allowed || path != lease.Path() {
			return workspace.ErrUnverified
		}
		return lease.Check()
	}
	scheduler.ReviewedExecutable = checked.reviewedExecutable
	scheduler.Adapter = func(_, _ string) executor.Adapter { return checked.adapters }

	if spec.beforeDispatch != nil {
		if err := spec.beforeDispatch(ctx, checked); err != nil {
			if spec.unattended {
				return RunResult{}, err
			}
			return RunResult{}, mapSafeError(err, errControlStale)
		}
	}

	var startOnce sync.Once
	started := make(chan struct{})
	signalStarted := func() {
		startOnce.Do(func() { close(started) })
	}
	scheduler.OnStarted = func(string) {
		if !spec.unattended && checked.frozen.AutoResumeMax > 0 {
			r.setConfirmedPlan(execRunID, checked)
		}
		signalStarted()
	}
	earlyErr := make(chan error, 1)
	workerDone := make(chan struct{})

	launched = true
	heldLease := lease
	go func() {
		cleanupUncertain := false
		defer func() {
			cancel()
			if heldLease.Release(!cleanupUncertain) != nil {
				cleanupUncertain = true
			}
			r.undoWorktreeIfUnstarted(execRunID, createdWT)
			r.mu.Lock()
			delete(r.active, key)
			r.autoResumeSettling[execRunID] = true
			r.mu.Unlock()
			r.afterWorkerEnd(execRunID)
			close(workerDone)
			r.wg.Done()
		}()

		out, runErr := spec.execute(runCtx, scheduler, checked)
		cleanupUncertain = errors.Is(runErr, executor.ErrCleanup)
		if runErr == nil || out.ID != "" {
			if gateErr := r.openPendingGate(runCtx, execRunID, out); gateErr != nil {
				r.recordGateError(execRunID, gateErr)
				runErr = errors.Join(runErr, gateErr)
			}
		}
		select {
		case <-started:
		default:
			if runErr != nil {
				earlyErr <- runErr
			} else {
				signalStarted()
			}
		}
	}()

	select {
	case <-started:
		return RunResult{ID: execRunID, Status: string(storage.Running)}, nil
	case err := <-earlyErr:
		<-workerDone
		if spec.unattended {
			return RunResult{}, err
		}
		return RunResult{}, mapSafeError(err, errControlStale)
	}
}

// ResumeRun continues a paused execution or an already-approved gate boundary after full trust confirmation.
func (r *Runs) ResumeRun(ctx context.Context, runID string) (RunResult, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunResult{}, errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return RunResult{}, errStepTestRefusal
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errStore)
	}
	if c.LimitReached {
		return RunResult{}, errLimitReached
	}
	continueApproved := r.canContinueApproved(ctx, runID, c)
	if c.Status != storage.Paused && !continueApproved {
		return RunResult{}, errControlStale
	}
	return r.runReviewed(ctx, ConfirmAction{Kind: "resume"}, runID, runID, "", nil, func(runCtx context.Context, s *engine.Scheduler, _ *launchPlan) (engine.Execution, error) {
		if continueApproved {
			return s.ContinueAfterGate(runCtx, runID)
		}
		return s.Resume(runCtx, runID)
	})
}

// ContinuePastLimit records the decision and resumes under one confirmation.
func (r *Runs) ContinuePastLimit(ctx context.Context, req StepControlRequest) (RunResult, error) {
	runID, stepID := strings.TrimSpace(req.RunID), strings.TrimSpace(req.StepID)
	if runID == "" || stepID == "" || req.Sequence <= 0 {
		return RunResult{}, errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return RunResult{}, errStepTestRefusal
	}
	// Refuse before asking for confirmation. Storage checks again when it writes.
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errStore)
	}
	if c.LastSequence != req.Sequence {
		return RunResult{}, mapSafeError(errControlStale, errControlStale)
	}
	if !c.LimitReached || c.Steps[c.NextStep].StepID != stepID {
		return RunResult{}, errNotAtLimit
	}
	return r.runReviewed(ctx, ConfirmAction{Kind: "continue_limit", StepID: stepID}, runID, runID, "", nil,
		func(runCtx context.Context, s *engine.Scheduler, _ *launchPlan) (engine.Execution, error) {
			if err := s.ContinuePastLimit(runCtx, runID, stepID, req.Sequence); err != nil {
				return engine.Execution{}, err
			}
			c, err := r.m.db.LoadCheckpoint(runCtx, runID)
			if err != nil {
				return engine.Execution{}, err
			}
			if c.Status == storage.Completed {
				return engine.Execution{Run: c.Run}, nil
			}
			return s.Resume(runCtx, runID)
		})
}

// RetryStep retries a failed, non-protected step in place after full trust confirmation.
func (r *Runs) RetryStep(ctx context.Context, req StepControlRequest) (RunResult, error) {
	runID := strings.TrimSpace(req.RunID)
	stepID := strings.TrimSpace(req.StepID)
	if runID == "" || stepID == "" || req.Sequence <= 0 {
		return RunResult{}, errInvalid
	}
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errStore)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errStore)
	}
	if snap.Frozen.Test != nil {
		return RunResult{}, errStepTestRefusal
	}
	if limitStep(snap.Version.Definition, stepID) {
		return RunResult{}, limitRefusal(c)
	}
	if c.Status != storage.Failed || c.LastSequence != req.Sequence || c.Uncertain || c.NextStep >= len(c.Steps) || c.Steps[c.NextStep].StepID != stepID {
		return RunResult{}, errControlStale
	}
	// Refuse before asking for confirmation: the engine would refuse anyway.
	if exemptedTarget(snap.Version.Definition, c, stepID) {
		return RunResult{}, errors.New(reasonExemptRetry)
	}
	return r.runReviewed(ctx, ConfirmAction{Kind: "retry", StepID: stepID}, runID, runID, "", nil, func(runCtx context.Context, s *engine.Scheduler, _ *launchPlan) (engine.Execution, error) {
		return s.Retry(runCtx, runID, stepID, req.Sequence)
	})
}

// RerunFromStep creates and executes a linked child run starting at StepID after full trust confirmation.
func (r *Runs) RerunFromStep(ctx context.Context, req LinkedRerunRequest) (RunResult, error) {
	parentID := strings.TrimSpace(req.ParentRunID)
	stepID := strings.TrimSpace(req.StepID)
	if parentID == "" || stepID == "" || req.Sequence <= 0 {
		return RunResult{}, errInvalid
	}
	if !r.m.public(req.Feedback) {
		return RunResult{}, errInvalid
	}
	if r.isTestRun(ctx, parentID) {
		return RunResult{}, errStepTestRefusal
	}
	c, err := r.m.db.LoadCheckpoint(ctx, parentID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errStore)
	}
	if c.LastSequence != req.Sequence || c.Uncertain {
		return RunResult{}, errControlStale
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, parentID)
	if err != nil {
		return RunResult{}, mapSafeError(err, errStore)
	}
	if limitStep(snap.Version.Definition, stepID) {
		return RunResult{}, limitRefusal(c)
	}
	newID := rand.Text()
	rerunReq := storage.RerunRequest{
		ParentID: parentID,
		RunID:    newID,
		StepID:   stepID,
		Sequence: req.Sequence,
		Feedback: req.Feedback,
	}
	start, startErr := storage.RerunStart(snap, rerunReq)
	if startErr != nil || start < 0 || start >= len(snap.Version.Definition.Steps) || start > c.NextStep {
		return RunResult{}, errControlStale
	}
	confirmStepID := snap.Version.Definition.Steps[start].ID
	return r.runReviewed(ctx, ConfirmAction{Kind: "rerun", StepID: confirmStepID}, parentID, newID, parentID, nil, func(runCtx context.Context, s *engine.Scheduler, checked *launchPlan) (engine.Execution, error) {
		// The child runs with the profiles as they are now, so it records them.
		// A change to a profile or a setting ended the parent's review. The child
		// takes the new one only when its copied content is what was shown;
		// otherwise the store refuses it.
		rerunReq.Agents = checked.frozen.Agents
		if sameContent(snap.Frozen, checked.frozen) {
			rerunReq.ReviewDigest = checked.key.Digest
		}
		return s.Rerun(runCtx, rerunReq)
	})
}

// RunAgain starts a fresh reviewed run from step 1 with a new snapshot and no inherited outputs or approvals.
func (r *Runs) RunAgain(ctx context.Context, runID string) (RunResult, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunResult{}, errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return RunResult{}, errStepTestRefusal
	}
	newID := rand.Text()
	return r.runReviewed(ctx, ConfirmAction{Kind: "run_again"}, runID, newID, "",
		func(runCtx context.Context, checked *launchPlan) error {
			if err := r.m.db.SaveReviewedSnapshot(runCtx, checked.key, newID, checked.frozen); err != nil {
				return errStart
			}
			return nil
		},
		func(runCtx context.Context, s *engine.Scheduler, _ *launchPlan) (engine.Execution, error) {
			return s.Run(runCtx, newID)
		},
	)
}

// DecideApproval records an explicit approval or rejection bound to the shown evidence version.
// For approval, trust, confirmation, worker reservation, and workspace lease are all established
// BEFORE committing the approval decision so a pre-dispatch failure never leaves an orphaned Running run.
func (r *Runs) DecideApproval(ctx context.Context, req ApprovalDecisionRequest) (RunResult, error) {
	runID := strings.TrimSpace(req.RunID)
	stepID := strings.TrimSpace(req.StepID)
	approvalID := strings.TrimSpace(req.ApprovalID)
	evidenceVersion := strings.TrimSpace(req.EvidenceVersion)
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	if runID == "" || stepID == "" || approvalID == "" || evidenceVersion == "" {
		return RunResult{}, errInvalid
	}
	if decision != storage.Approved && decision != storage.Rejected {
		return RunResult{}, errInvalid
	}
	if !r.m.public(req.Feedback) {
		return RunResult{}, errInvalid
	}
	if r.isTestRun(ctx, runID) {
		return RunResult{}, errStepTestRefusal
	}

	gate, err := r.m.db.LatestGate(ctx, runID, stepID)
	if err != nil {
		return RunResult{}, errControlStale
	}
	if gate.ID != approvalID || hex.EncodeToString(gate.EvidenceVersion[:]) != evidenceVersion {
		return RunResult{}, errControlStale
	}

	decisions := engine.Decisions{Store: r.m.db, Artifacts: r.store}
	if decision == storage.Rejected {
		if err := decisions.DecideGate(ctx, gate, storage.Rejected, req.Feedback); err != nil {
			return RunResult{}, mapSafeError(err, errControlStale)
		}
		r.clearAutoResumeOnStop(runID, true)
		return RunResult{
			ID:     runID,
			Status: string(storage.Cancelled),
			Step:   stepID,
		}, nil
	}

	return r.runReviewed(ctx, ConfirmAction{Kind: "approve", StepID: stepID}, runID, runID, "",
		func(runCtx context.Context, checked *launchPlan) error {
			if err := r.verifyQuiescentCheckpoint(runCtx, runID, checked.frozen.Workspace); err != nil {
				return mapSafeError(err, errControlStale)
			}
			freshGate, gErr := r.m.db.LatestGate(runCtx, runID, stepID)
			if gErr != nil || freshGate.ID != approvalID || hex.EncodeToString(freshGate.EvidenceVersion[:]) != evidenceVersion {
				return errControlStale
			}
			if err := decisions.DecideGate(runCtx, freshGate, storage.Approved, req.Feedback); err != nil {
				return mapSafeError(err, errControlStale)
			}
			return nil
		},
		func(runCtx context.Context, s *engine.Scheduler, _ *launchPlan) (engine.Execution, error) {
			return s.ContinueAfterGate(runCtx, runID)
		},
	)
}

func (r *Runs) askPermission(ctx context.Context, key executor.AttemptKey, provider, id, description string) bool {
	session := engine.NewRuntimePermissions(ctx, r.m.db, key, provider)
	until := time.Now().Add(5 * time.Minute)
	req, err := session.Open(id, until)
	if err != nil {
		return false
	}
	answer := make(chan bool, 1)
	unregister := RegisterLivePermission(r, session, req, description, func(allow bool) error {
		answer <- allow
		return nil
	})
	defer unregister()
	select {
	case allow := <-answer:
		return allow
	case <-ctx.Done():
	case <-time.After(time.Until(until)):
	}
	_ = session.Close(req)
	return false
}

// PermissionInteractions reports pending runtime tool permission requests and whether interactive replies are supported.
func (r *Runs) PermissionInteractions(ctx context.Context, runID string) ([]PermissionInteraction, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, errInvalid
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]PermissionInteraction, 0, len(detail.PendingPermissions))
	for _, p := range detail.PendingPermissions {
		entry := r.livePermissions[p.ID]
		interactive := entry != nil && entry.runID == runID
		item := PermissionInteraction{
			ID:          p.ID,
			StepID:      p.StepID,
			AttemptID:   p.AttemptID,
			Provider:    p.Provider,
			RequestID:   p.RequestID,
			ExpiresMS:   p.ExpiresMS,
			Interactive: interactive,
		}
		if interactive {
			item.Reason = redact.Text(entry.description, r.m.secrets...)
		} else {
			item.Reason = "Interactive tool permission responses are not supported by this adapter session."
		}
		out = append(out, item)
	}
	return out, nil
}

// RespondPermission answers an active, adapter-supported runtime tool permission request.
func (r *Runs) RespondPermission(ctx context.Context, req PermissionResponseRequest) error {
	runID := strings.TrimSpace(req.RunID)
	permID := strings.TrimSpace(req.PermissionID)
	if runID == "" || permID == "" {
		return errInvalid
	}
	r.mu.Lock()
	entry := r.livePermissions[permID]
	if entry == nil || entry.runID != runID {
		r.mu.Unlock()
		return errUnsupportedInteraction
	}
	delete(r.livePermissions, permID)
	r.mu.Unlock()

	if err := entry.session.Answer(entry.req, req.Allow); err != nil {
		return errControlStale
	}
	if entry.deliver != nil {
		return entry.deliver(req.Allow)
	}
	return nil
}
