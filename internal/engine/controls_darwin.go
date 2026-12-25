package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// Pause and Cancel address live work through the owning scheduler. A request
// commits before signalling the worker. Run or Resume waits for cleanup.
func (s *Scheduler) Pause(ctx context.Context, id string) error {
	return s.control(ctx, id, storage.PauseRequested)
}

func (s *Scheduler) Cancel(ctx context.Context, id string) error {
	return s.control(ctx, id, storage.CancelRequested)
}

func (s *Scheduler) control(ctx context.Context, id string, request Status) error {
	if s.Snapshots == nil {
		return storage.ErrStale
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cancel := s.active[id]
	if err := s.Snapshots.RequestControl(ctx, id, request, cancel != nil); err != nil {
		return err
	}
	if request == storage.CancelRequested && cancel != nil {
		cancel()
	}
	return nil
}

// Skip requires a configured policy plus the exact checkpoint seen by
// the caller. It never starts a subsequent step.
func (s *Scheduler) Skip(ctx context.Context, id, stepID string, sequence int64) error {
	if s.Snapshots == nil {
		return storage.ErrStale
	}
	return s.Snapshots.SkipStep(ctx, id, stepID, sequence, s.AllowSkip)
}

// LimitReachedError asks the caller to explicitly continue or cancel.
type LimitReachedError struct{}

func (LimitReachedError) Error() string { return "loop limit requires a decision" }

// ContinuePastLimit checks the stopped workspace and records a decision without dispatching.
func (s *Scheduler) ContinuePastLimit(ctx context.Context, id, stepID string, sequence int64) error {
	if s.Snapshots == nil || s.Artifacts == nil || s.AllowSkip == nil || !s.AllowSkip(id, stepID) {
		return storage.ErrStale
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, id)
	if err != nil {
		return err
	}
	if c.Status != Paused || c.LastSequence != sequence || c.NextStep >= len(c.Steps) || c.Steps[c.NextStep].StepID != stepID {
		return storage.ErrStale
	}
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, id)
	if err != nil {
		return err
	}
	if !snap.Version.Definition.Steps[c.NextStep].Type.LoopLimit() {
		return storage.ErrStale
	}
	if err := s.verifyStopped(ctx, snap, c); err != nil {
		return err
	}
	if _, err := s.restore(ctx, snap, c); err != nil {
		return err
	}
	return s.Snapshots.ContinuePastLimit(ctx, id, stepID, sequence)
}

// Resume claims only a validated paused checkpoint. A concurrent change
// invalidates the claim. No running or failed attempt is replayed.
func (s *Scheduler) Resume(ctx context.Context, id string) (Execution, error) {
	return s.continueRun(ctx, id, Paused)
}

// ContinueAfterGate is only for the running cursor immediately after the
// decision service commits a completed gate. It never accepts a decision.
func (s *Scheduler) ContinueAfterGate(ctx context.Context, id string) (Execution, error) {
	return s.continueRun(ctx, id, Running)
}

func (s *Scheduler) continueRun(ctx context.Context, id string, expected Status) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, id)
	if err != nil {
		return Execution{}, err
	}
	if c.Status != expected {
		return Execution{}, storage.ErrStale
	}
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, id)
	if err != nil {
		return Execution{}, err
	}
	if snap.Frozen.Test != nil {
		return Execution{}, storage.ErrStale
	}
	if expected == Running && (c.NextStep < 1 || c.NextStep >= len(snap.Version.Definition.Steps) || snap.Version.Definition.Steps[c.NextStep-1].Type != workflow.Approval) {
		return Execution{}, storage.ErrStale
	}
	if err := s.verifyStopped(ctx, snap, c); err != nil {
		return Execution{Run: c.Run}, err
	}
	out, err := s.restore(ctx, snap, c)
	if err != nil {
		return Execution{Run: c.Run}, err
	}
	d := snap.Version.Definition
	step := d.Steps[c.NextStep]
	// Refuse the claim when a step that will run cannot be prepared. A step its
	// condition skips is never prepared, and an unreadable condition is left to
	// dispatch, which fails the run, or pauses it at a loop limit record. A
	// record that its conditions do not skip waits for ContinuePastLimit.
	var prepared *workflow.ResolvedStep
	if !step.Disabled {
		resolver := s.resolver(out)
		if s.reviewedContextOnly(ctx, snap) {
			resolver.ContextFiles = nil
		}
		decision, err := decide(resolver, d, snap.Frozen, c.Conditions, c.NextStep)
		if err == nil && (decision == nil || decision.Outcome == storage.ConditionRun) {
			if step.Type.LoopLimit() {
				return out, LimitReachedError{}
			}
			if step.Type == workflow.Approval {
				_, err = verifyEvidence(resolver, d, step)
			} else {
				var resolved workflow.ResolvedStep
				resolved, err = resolver.Resolve(d, snap.Frozen, step.ID)
				prepared = &resolved
			}
			if err != nil {
				return out, err
			}
		}
	}
	s.mu.Lock()
	if s.active[id] != nil {
		s.mu.Unlock()
		return out, storage.ErrStale
	}
	if expected == Paused {
		err = s.Snapshots.ResumeRun(ctx, id, c.LastSequence)
	} else {
		err = s.Snapshots.CheckApprovedCursor(ctx, id, c.LastSequence)
	}
	if err != nil {
		s.mu.Unlock()
		return Execution{}, err
	}
	ctx, done := s.register(ctx, id)
	s.mu.Unlock()
	defer done()
	out.Status = Running
	if s.OnStarted != nil {
		s.OnStarted(id)
	}
	return s.dispatch(ctx, snap, out, c.NextStep, prepared)
}

// register is called under mu immediately after claiming the run.
func (s *Scheduler) register(ctx context.Context, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	if s.active == nil {
		s.active = make(map[string]context.CancelFunc)
	}
	s.active[id] = cancel
	return ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.active, id)
		cancel()
	}
}

func (s *Scheduler) restore(ctx context.Context, snap storage.RunSnapshot, c storage.Checkpoint) (Execution, error) {
	d := snap.Version.Definition
	if c.WorkflowVersionID != snap.Version.ID || len(c.Steps) != len(d.Steps) || c.NextStep < 0 || c.NextStep >= len(d.Steps) {
		return Execution{}, storage.ErrStale
	}
	root := snap.Frozen.Workspace
	path, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsAbs(root) || path != root {
		return Execution{}, errors.New("workspace no longer canonical")
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return Execution{}, errors.New("workspace unavailable")
	}
	for name, in := range d.Inputs {
		if in.Required && strings.TrimSpace(snap.Frozen.Inputs[name]) == "" {
			return Execution{}, errors.New("missing required input")
		}
	}
	out := Execution{Run: c.Run, reused: c.Reused, conditions: c.Conditions, Accepted: make(map[string]AcceptedOutputs)}
	for i, record := range c.Steps {
		step := d.Steps[i]
		if record.StepID != step.ID {
			return Execution{}, storage.ErrStale
		}
		if i >= c.NextStep {
			if record.Status != Pending {
				return Execution{}, storage.ErrStale
			}
			for _, a := range record.Attempts {
				if i != c.NextStep || a.Status != Failed || a.Reason == "cleanup failed" {
					return Execution{}, storage.ErrStale
				}
			}
			continue
		}
		if step.Type == workflow.Approval {
			if step.Disabled || len(record.Attempts) != 0 {
				return Execution{}, storage.ErrStale
			}
			if record.Status == Skipped && c.Conditions[step.ID].Outcome == storage.ConditionTargetFalse {
				continue
			}
			if _, err := gateExemption(c, i); err != nil {
				return Execution{}, storage.ErrStale
			}
			continue
		}
		if record.Status == Skipped {
			continue
		}
		if step.Type.LoopLimit() {
			if record.Status != Completed || len(record.Attempts) != 0 {
				return Execution{}, storage.ErrStale
			}
			continue
		}
		if source, ok := c.Reused[step.ID]; ok {
			if c.ParentRunID == "" || record.Status != Completed || len(record.Attempts) != 0 || source.StepID != step.ID || source.AttemptID == "" || source.RunID == "" {
				return Execution{}, storage.ErrStale
			}
			out.Accepted[step.ID] = AcceptedOutputs{AttemptID: source.AttemptID, Outputs: make(map[string]artifacts.Metadata)}
			continue
		}
		if record.Status != Completed || len(record.Attempts) == 0 {
			return Execution{}, storage.ErrStale
		}
		a := record.Attempts[len(record.Attempts)-1]
		if a.Status != Completed || a.ID == "" {
			return Execution{}, storage.ErrStale
		}
		out.Accepted[step.ID] = AcceptedOutputs{AttemptID: a.ID, Outputs: make(map[string]artifacts.Metadata)}
	}
	for _, m := range c.Artifacts {
		a, ok := out.Accepted[m.Key.StepID]
		source := c.ID
		if k, reused := c.Reused[m.Key.StepID]; reused {
			source = k.RunID
		}
		if !ok || m.Key.RunID != source || m.Key.AttemptID != a.AttemptID {
			return Execution{}, storage.ErrStale
		}
		a.Outputs[m.Name] = m
	}
	resolver := s.resolver(out)
	for _, step := range d.Steps[:c.NextStep] {
		if err := ctx.Err(); err != nil {
			return Execution{}, err
		}
		a, ok := out.Accepted[step.ID]
		if !ok {
			continue
		}
		for name, decl := range step.Outputs {
			_, exists := a.Outputs[name]
			if !exists && !decl.Required {
				continue
			}
			if _, err := resolver.readOutput(workflow.OutputReference{StepID: step.ID, Name: name, Output: decl}); err != nil {
				return Execution{}, errors.New("cannot verify checkpoint artifact")
			}
		}
	}
	return out, nil
}
