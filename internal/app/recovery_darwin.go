package app

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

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

// StartRunRecovery checks before admitting runs. Stop joins any deferred work
// before the execution hub and database close.
func StartRunRecovery(r *Runs) func() {
	ctx, cancel := context.WithCancel(context.Background())
	pending, err := RecoverAbandonedRuns(ctx, r)
	sweepDone := make(chan struct{})
	if r != nil {
		r.mu.Lock()
		r.agySweepDone = sweepDone
		r.mu.Unlock()
	}
	go func() {
		defer close(sweepDone)
		if r == nil {
			return
		}
		_ = SweepAGYDir(ctx, r)
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		delay := 250 * time.Millisecond
		for {
			if err == nil && !pending.SharedStore && len(pending.Skipped) == 0 {
				return
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("startup run recovery incomplete, retrying in %s", delay)
			}
			select {
			case <-ctx.Done():
				log.Printf("run recovery stopped: shared store=%t, skipped runs=%d", pending.SharedStore, len(pending.Skipped))
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, 30*time.Second)
			pending, err = RecoverAbandonedRuns(ctx, r)
		}
	}()
	return func() {
		cancel()
		<-sweepDone
		<-done
	}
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
		var unresolved error
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return errors.Join(unresolved, err)
			}
			if r.activeByRunID(id) != nil {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			c, err := r.m.db.LoadCheckpoint(ctx, id)
			if err != nil {
				unresolved = errors.Join(unresolved, err)
				continue
			}
			if c.Status != storage.Running {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			snap, snapErr := r.m.db.LoadRunSnapshot(ctx, id)
			if snapErr != nil {
				unresolved = errors.Join(unresolved, snapErr)
				continue
			}
			lease, leaseErr := workspace.Acquire(snap.Frozen.Workspace, "recover:"+id, snap.Version.Definition.Steps, nil)
			if errors.Is(leaseErr, workspace.ErrBusy) {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			if leaseErr != nil {
				// A deleted directory has no lease to acquire. Only reconcile the database.
				path := snap.Frozen.Workspace
				if _, err := os.Lstat(path); !filepath.IsAbs(path) || !errors.Is(err, os.ErrNotExist) {
					unresolved = errors.Join(unresolved, leaseErr)
					continue
				}
			}
			recErr := r.m.db.InterruptAbandoned(ctx, id, c.LastSequence)
			if lease != nil {
				if releaseErr := lease.Release(true); releaseErr != nil {
					return errors.Join(unresolved, recErr, releaseErr)
				}
			}
			if errors.Is(recErr, storage.ErrStale) {
				summary.Skipped = append(summary.Skipped, id)
				continue
			}
			if recErr != nil {
				unresolved = errors.Join(unresolved, recErr)
				continue
			}
			after, loadErr := r.m.db.LoadCheckpoint(ctx, id)
			if loadErr != nil {
				unresolved = errors.Join(unresolved, loadErr)
				continue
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
		return unresolved
	})
	if err == storage.ErrStoreShared {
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
	if err := r.m.db.ClearSurvivorRisks(ctx, current); err != nil {
		return err
	}
	// Once an uncertain attempt is resolved, remove its private AGY folder if
	// nothing else still requires it. Failures are left for the next startup sweep.
	if dir := r.agyDirPath(); dir != "" {
		var candidates []string
		for _, risk := range current {
			if risk.AttemptSurvivor && risk.AttemptID != "" {
				candidates = append(candidates, risk.AttemptID)
			}
		}
		if len(candidates) > 0 {
			if kept, err := r.m.db.KeptAGYAttemptIDs(ctx, 0); err == nil {
				var remove []string
				for _, id := range candidates {
					if !kept[id] {
						remove = append(remove, id)
					}
				}
				RemoveAGYAttemptFolders(dir, remove)
			}
		}
	}
	return nil
}
