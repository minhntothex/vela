package engine

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

var (
	ErrUnknownOutcome  = errors.New("attempt effects require review")
	errDefiniteFailure = errors.New("failed")
)

func protected(d workflow.Definition, id string) bool {
	for _, step := range d.Steps {
		if step.Type == workflow.Approval && !step.Disabled && step.Target == id {
			return true
		}
	}
	return false
}

func (s *Scheduler) verifyOwner(ctx context.Context, snap storage.RunSnapshot, c storage.Checkpoint) error {
	if s.Snapshots.Reopened(c) {
		if s.CheckSurvivors == nil {
			return workspace.ErrUnverified
		}
		if err := s.CheckSurvivors(ctx, c.ID, snap.Frozen.Workspace); err != nil {
			return err
		}
	}
	if s.RevalidateWorkspace != nil {
		return s.RevalidateWorkspace(ctx, c.ID, snap.Frozen.Workspace)
	}
	return nil
}

func (s *Scheduler) verifyStopped(ctx context.Context, snap storage.RunSnapshot, c storage.Checkpoint) error {
	if c.Uncertain {
		return ErrUnknownOutcome
	}
	if err := s.verifyOwner(ctx, snap, c); err != nil {
		return err
	}
	return workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace)
}

// Verify only the prefix that will be retained. Later outputs must never be
// substituted into a new run, even when their old files still exist.
func (s *Scheduler) verifyPrefix(ctx context.Context, snap storage.RunSnapshot, c storage.Checkpoint, start int) error {
	if start < 0 || start > c.NextStep || start >= len(c.Steps) {
		return storage.ErrStale
	}
	c.Steps = slices.Clone(c.Steps)
	c.NextStep = start
	retained := make(map[string]bool)
	for i, r := range c.Steps {
		if i < start {
			retained[r.StepID] = true
			continue
		}
		c.Steps[i] = StepRun{StepID: r.StepID, Status: Pending}
	}
	all := c.Artifacts
	c.Artifacts = nil
	for _, m := range all {
		if retained[m.Key.StepID] {
			c.Artifacts = append(c.Artifacts, m)
		}
	}
	_, err := s.restore(ctx, snap, c)
	return err
}

// Retry is an explicit, sequence-bound request. Protected work needs a
// linked rerun through its gate. A failed automatic retry never grants one.
func (s *Scheduler) Retry(ctx context.Context, id, step string, sequence int64) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, id)
	if err != nil {
		return Execution{}, err
	}
	if c.Status != Failed || c.LastSequence != sequence || c.NextStep >= len(c.Steps) || c.Steps[c.NextStep].StepID != step {
		return Execution{}, storage.ErrStale
	}
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, id)
	if err != nil {
		return Execution{}, err
	}
	if snap.Frozen.Test != nil {
		return Execution{}, storage.ErrStale
	}
	if protected(snap.Version.Definition, step) {
		return Execution{}, ErrReviewRequired
	}
	if err = s.verifyStopped(ctx, snap, c); err != nil {
		return Execution{}, err
	}
	if err = s.verifyPrefix(ctx, snap, c, c.NextStep); err != nil {
		return Execution{}, err
	}
	if err = s.Snapshots.PrepareRetry(ctx, id, step, sequence); err != nil {
		return Execution{}, err
	}
	return s.Resume(ctx, id)
}

// Rerun reuses the source snapshot and verified upstream attempts. New
// feedback is literal data for the selected agent, never a template.
func (s *Scheduler) Rerun(ctx context.Context, req storage.RerunRequest) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, req.ParentID)
	if err != nil {
		return Execution{}, err
	}
	if c.LastSequence != req.Sequence {
		return Execution{}, storage.ErrStale
	}
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, req.ParentID)
	if err != nil {
		return Execution{}, err
	}
	if snap.Frozen.Test != nil {
		return Execution{}, storage.ErrStale
	}
	start, err := storage.RerunStart(snap, req)
	if err != nil {
		return Execution{}, err
	}
	if err = s.verifyStopped(ctx, snap, c); err != nil {
		return Execution{}, err
	}
	if err = s.verifyPrefix(ctx, snap, c, start); err != nil {
		return Execution{}, err
	}
	if err = s.Snapshots.LinkRun(ctx, req); err != nil {
		return Execution{}, err
	}
	return s.Resume(ctx, req.RunID)
}

// RunAgain starts at zero using a new snapshot explicitly reviewed by the
// caller. No attempt, approval, or artifact from the older run is inherited.
func (s *Scheduler) RunAgain(ctx context.Context, reviewed storage.RunSnapshot) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	if reviewed.Frozen.Test != nil {
		return Execution{}, storage.ErrStale
	}
	stored, err := s.Snapshots.LoadRunSnapshot(ctx, reviewed.RunID)
	if err != nil {
		return Execution{}, err
	}
	if stored.Frozen.Test != nil || stored.FromStep != "" || !reflect.DeepEqual(stored, reviewed) {
		return Execution{}, storage.ErrStale
	}
	return s.Run(ctx, reviewed.RunID)
}

// Recover never dispatches. Use a reopened store and hold the workspace
// lease while checking survivors. Even a matching fingerprint cannot prove
// whether an interrupted command completed an external action.
func (s *Scheduler) Recover(ctx context.Context, id string) (storage.Checkpoint, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return storage.Checkpoint{}, errors.New("snapshot and artifact stores required")
	}
	c, err := s.Snapshots.LoadCheckpoint(ctx, id)
	if err != nil {
		return c, err
	}
	if !s.Snapshots.Reopened(c) {
		return c, storage.ErrStale
	}
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, id)
	if err != nil {
		return c, err
	}
	if err = s.verifyOwner(ctx, snap, c); err != nil {
		return c, err
	}
	if c.Status == Running {
		if err = s.Snapshots.InterruptAbandoned(ctx, id, c.LastSequence); err != nil {
			return c, err
		}
		c, err = s.Snapshots.LoadCheckpoint(ctx, id)
		if err != nil {
			return c, err
		}
	}
	if c.Uncertain {
		return c, ErrUnknownOutcome
	}
	if err = workspace.Verify(ctx, snap.Frozen.Workspace, c.Workspace); err != nil {
		return c, err
	}
	for _, m := range c.Artifacts {
		if _, err = s.Artifacts.Read(m); err != nil {
			return c, err
		}
	}
	if c.Status == AwaitingApproval {
		if c.NextStep >= len(c.Steps) {
			return c, storage.ErrStale
		}
		d := Decisions{Store: s.Snapshots, Artifacts: s.Artifacts}
		gate := c.Steps[c.NextStep].StepID
		scope, _, err := d.pending(ctx, id, gate)
		if err != nil {
			return c, err
		}
		saved, err := s.Snapshots.LatestGate(ctx, id, gate)
		if errors.Is(err, sql.ErrNoRows) {
			return c, nil
		}
		if err != nil {
			return c, err
		}
		if saved.Decision != "pending" || !sameScope(saved.Scope, scope) {
			return c, storage.ErrStale
		}
	}
	return c, nil
}
