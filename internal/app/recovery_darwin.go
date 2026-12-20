package app

import (
	"context"
	"errors"
	"slices"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workspace"
)

const survivorWarning = "WARNING: an earlier run in this folder may still have a process running (crash or failed cleanup). Check the folder and your processes. Continuing confirms that you checked."

// RecoverySummary reports what startup crash recovery observed without launching
// any step or repeating side effects.
type RecoverySummary struct {
	SharedStore bool
	Interrupted []string
	Paused      []string
	Cancelled   []string
	Skipped     []string
}

// RecoverAbandonedRuns reconciles runs left in status 'running' by a crashed
// desktop session. It first acquires an exclusive instance lock on the store so
// a second live app sharing the same database never touches active runs owned by
// another instance. Deliberately not a bound Wails method.
func RecoverAbandonedRuns(ctx context.Context, r *Runs) (RecoverySummary, error) {
	var summary RecoverySummary
	if r == nil || r.m == nil || r.m.db == nil {
		return summary, nil
	}
	err := r.m.db.WithExclusiveStore(func() error {
		ids, err := r.m.db.ListAbandonedRunningRuns(ctx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if r.activeByRunID(id) != nil {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			c, err := r.m.db.LoadCheckpoint(ctx, id)
			if err != nil || c.Status != storage.Running {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			snap, snapErr := r.m.db.LoadRunSnapshot(ctx, id)
			var lease *workspace.Lease
			if snapErr == nil && snap.Frozen.Workspace != "" {
				var leaseErr error
				lease, leaseErr = workspace.Acquire(snap.Frozen.Workspace, "recover:"+id, snap.Version.Definition.Steps, nil)
				if errors.Is(leaseErr, workspace.ErrBusy) {
					// Another cooperating process still holds the workspace directory lock.
					summary.Skipped = append(summary.Skipped, id)
					continue
				}
			}
			recErr := r.m.db.InterruptAbandoned(ctx, id, c.LastSequence)
			if lease != nil {
				_ = lease.Release(true)
			}
			if errors.Is(recErr, storage.ErrStale) {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			if recErr != nil {
				return recErr
			}
			after, loadErr := r.m.db.LoadCheckpoint(ctx, id)
			if loadErr != nil {
				return loadErr
			}
			switch after.Status {
			case storage.Interrupted:
				summary.Interrupted = append(summary.Interrupted, id)
			case storage.Paused:
				summary.Paused = append(summary.Paused, id)
			case storage.Cancelled:
				summary.Cancelled = append(summary.Cancelled, id)
			default:
				summary.Skipped = append(summary.Skipped, id)
			}
		}
		return nil
	})
	if errors.Is(err, storage.ErrStoreShared) {
		summary.SharedStore = true
		return summary, nil
	}
	return summary, err
}

// survivorRuns lists other persisted runs in workspaceDir whose processes were
// never confirmed gone. No process id is stored, so exit cannot be proven: the
// caller shows survivorWarning and records the user's confirmation. Runs active
// in this instance are left to the workspace lease.
func (r *Runs) survivorRuns(ctx context.Context, workspaceDir, excludeRunID string) ([]storage.WorkspaceRisk, error) {
	risks, err := r.m.db.WorkspaceSurvivorRuns(ctx, workspaceDir)
	if err != nil {
		return nil, workspace.ErrUnverified
	}
	var pending []storage.WorkspaceRisk
	for _, risk := range risks {
		if risk.RunID == excludeRunID || r.activeByRunID(risk.RunID) != nil {
			continue
		}
		pending = append(pending, risk)
	}
	return pending, nil
}

// acknowledgeSurvivors records the confirmed warning. It refuses a risk that
// appeared after the dialog was shown.
func (r *Runs) acknowledgeSurvivors(ctx context.Context, workspaceDir, excludeRunID string, shown []storage.WorkspaceRisk) error {
	current, err := r.survivorRuns(ctx, workspaceDir, excludeRunID)
	if err != nil {
		return err
	}
	if !slices.Equal(shown, current) {
		return errStart
	}
	return r.m.db.ClearSurvivorRisks(ctx, current)
}
