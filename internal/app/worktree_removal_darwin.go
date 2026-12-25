package app

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/minhntothex/vela/internal/gitrepo"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

// WorktreeRemoval reports the outcome of RemoveWorktree.
type WorktreeRemoval struct {
	Branch     string `json:"branch"`
	BranchKept bool   `json:"branchKept"`
}

// WorktreeConfirm carries what the native worktree removal dialog shows.
type WorktreeConfirm struct {
	Folder          string
	Branch          string
	BranchStays     bool
	Changes         int
	Ignored         []string
	IgnoredTotal    int
	Submodules      []string
	SubmodulesTotal int
	Commits         int
	DetachedCommits int
	Warning         string
}

// WorktreeUsage summarizes disk usage of Vela's worktrees folder.
type WorktreeUsage struct {
	Folder   string `json:"folder"`
	Count    int    `json:"count"`
	Bytes    int64  `json:"bytes"`
	Unlisted int    `json:"unlisted"`
}

var (
	errWorktreeNone          = worktreeError{"This run does not have a Git worktree."}
	errWorktreeNotEnded      = worktreeError{"A run that uses this worktree has not ended."}
	errWorktreeRemoving      = worktreeError{"This worktree is already being removed."}
	errWorktreeAlreadyGone   = worktreeError{"The worktree is already gone."}
	errWorktreeFinderOnly    = worktreeError{"Vela cannot check what would be lost in this folder. Remove it in Finder instead."}
	errWorktreeLossesChanged = worktreeError{"What would be lost has changed. Look again. Nothing was removed."}
	errWorktreeRemoveFailed  = worktreeError{"The worktree could not be removed."}
	errWorktreeNoConfirm     = worktreeError{"Worktree removal confirmation is not available."}
	errWorktreeNoOpener      = worktreeError{"Opening folders in Finder is not available."}
	errWorktreeMissingFolder = worktreeError{"The folder does not exist."}
)

// AttachWorktreeConfirm attaches the native confirmation dialog for
// RemoveWorktree. Deliberately not a bound method.
func AttachWorktreeConfirm(r *Runs, fn func(context.Context, WorktreeConfirm) bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.confirmWorktree = fn
	r.mu.Unlock()
}

// AttachOpenFolder attaches the native file-manager opener for ShowWorktree
// and ShowWorktreesFolder. Deliberately not a bound method.
func AttachOpenFolder(r *Runs, fn func(path string) error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.openFolder = fn
	r.mu.Unlock()
}

func (r *Runs) checkWorktreeRunsEnded(ctx context.Context, runID, root string) error {
	c, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return mapSafeError(err, errStore)
	}
	if c.Status != storage.Completed && c.Status != storage.Failed && c.Status != storage.Cancelled {
		return errWorktreeNotEnded
	}
	activeIDs, err := r.m.db.ActiveWorktreeRuns(ctx, root)
	if err != nil {
		return mapSafeError(err, errStore)
	}
	if len(activeIDs) > 0 {
		return errWorktreeNotEnded
	}
	var liveIDs []string
	r.mu.Lock()
	for _, w := range r.active {
		if w != nil && w.id != "" {
			liveIDs = append(liveIDs, w.id)
		}
	}
	for id := range r.autoResumeSettling {
		liveIDs = append(liveIDs, id)
	}
	r.mu.Unlock()
	for _, id := range liveIDs {
		if id == runID {
			return errWorktreeNotEnded
		}
		if s, loadErr := r.m.db.LoadRunSnapshot(ctx, id); loadErr == nil && s.Frozen.Worktree != nil && s.Frozen.Worktree.Root == root {
			return errWorktreeNotEnded
		}
	}
	return nil
}

func (r *Runs) beginWorktreeOp(ctx context.Context, key string, busyErr error) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closing || ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, errStart
	}
	if r.removing == nil {
		r.removing = make(map[string]context.CancelFunc)
	}
	if r.removing[key] != nil {
		r.mu.Unlock()
		return nil, nil, busyErr
	}
	opCtx, opCancel := context.WithCancel(ctx)
	r.removing[key] = opCancel
	r.wg.Add(1)
	r.mu.Unlock()
	done := func() {
		opCancel()
		r.mu.Lock()
		delete(r.removing, key)
		r.mu.Unlock()
		r.wg.Done()
	}
	return opCtx, done, nil
}

func acquireWorktreeLease(snap storage.RunSnapshot, leaseID string) (*workspace.Lease, error) {
	wt := snap.Frozen.Worktree
	leasePath := snap.Frozen.Workspace
	if wt != nil && leasePath != wt.Root {
		if info, statErr := os.Stat(leasePath); statErr != nil || !info.IsDir() {
			leasePath = wt.Root
		}
	}
	return workspace.Acquire(leasePath, leaseID, []workflow.Step{{ID: leaseID, Type: workflow.Command}}, nil)
}

// RemoveWorktree inspects what would be lost, asks natively, and removes the
// run's Git worktree (and its branch if nothing beyond base remains).
func (r *Runs) RemoveWorktree(ctx context.Context, runID string) (WorktreeRemoval, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return WorktreeRemoval{}, errInvalid
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return WorktreeRemoval{}, mapSafeError(err, errStore)
	}
	wt := snap.Frozen.Worktree
	if wt == nil {
		return WorktreeRemoval{}, errWorktreeNone
	}

	r.mu.Lock()
	confirmFn := r.confirmWorktree
	r.mu.Unlock()
	if confirmFn == nil {
		return WorktreeRemoval{}, errWorktreeNoConfirm
	}
	remCtx, endOp, err := r.beginWorktreeOp(ctx, wt.Root, errWorktreeRemoving)
	if err != nil {
		return WorktreeRemoval{}, err
	}

	var lease *workspace.Lease
	defer func() {
		if lease != nil {
			_ = lease.Release(true)
		}
		endOp()
	}()

	if err := r.checkWorktreeRunsEnded(remCtx, runID, wt.Root); err != nil {
		return WorktreeRemoval{}, err
	}
	if _, statErr := os.Lstat(wt.Root); errors.Is(statErr, os.ErrNotExist) {
		return WorktreeRemoval{}, errWorktreeAlreadyGone
	}

	var leaseErr error
	lease, leaseErr = acquireWorktreeLease(snap, "remove:"+runID)
	if leaseErr != nil {
		return WorktreeRemoval{}, mapSafeError(leaseErr, errStart)
	}

	gitWT := gitWorktree(wt)
	losses, err := gitrepo.AtRisk(remCtx, gitWT)
	if err != nil {
		if errors.Is(err, gitrepo.ErrGone) {
			if _, statErr := os.Lstat(wt.Root); errors.Is(statErr, os.ErrNotExist) {
				return WorktreeRemoval{}, errWorktreeAlreadyGone
			}
			return WorktreeRemoval{}, errWorktreeFinderOnly
		}
		return WorktreeRemoval{}, errWorktreeCheck
	}

	survivors, err := r.survivorRuns(remCtx, lease.Path(), "")
	if err != nil {
		return WorktreeRemoval{}, mapSafeError(err, errStart)
	}
	req := WorktreeConfirm{
		Folder:          wt.Root,
		Branch:          wt.Branch,
		BranchStays:     losses.BranchStays,
		Changes:         losses.Changes,
		IgnoredTotal:    losses.Ignored.Total,
		SubmodulesTotal: losses.Submodules.Total,
		Commits:         losses.Commits,
		DetachedCommits: losses.DetachedCommits,
	}
	if n := min(len(losses.Ignored.Paths), worktreePreviewPathLimit); n > 0 {
		req.Ignored = slices.Clone(losses.Ignored.Paths[:n])
	}
	if n := min(len(losses.Submodules.Paths), worktreePreviewPathLimit); n > 0 {
		req.Submodules = slices.Clone(losses.Submodules.Paths[:n])
	}
	if len(survivors) > 0 {
		req.Warning = survivorWarning
	}

	confirmCtx, tooLong := confirmationContext(remCtx)
	if !confirmFn(confirmCtx, req) {
		if *tooLong {
			return WorktreeRemoval{}, errConfirmationTooLong
		}
		if remCtx.Err() != nil {
			return WorktreeRemoval{}, errStart
		}
		return WorktreeRemoval{}, mapSafeError(errDeclined, errStart)
	}
	if remCtx.Err() != nil {
		return WorktreeRemoval{}, errStart
	}

	if err := r.checkWorktreeRunsEnded(remCtx, runID, wt.Root); err != nil {
		return WorktreeRemoval{}, err
	}

	kept, err := gitrepo.Remove(remCtx, gitWT, losses)
	if err != nil {
		if errors.Is(err, gitrepo.ErrLossesChanged) {
			return WorktreeRemoval{}, errWorktreeLossesChanged
		}
		if errors.Is(err, gitrepo.ErrGone) {
			if _, statErr := os.Lstat(wt.Root); errors.Is(statErr, os.ErrNotExist) {
				return WorktreeRemoval{}, errWorktreeAlreadyGone
			}
			return WorktreeRemoval{}, errWorktreeFinderOnly
		}
		if _, statErr := os.Lstat(wt.Root); errors.Is(statErr, os.ErrNotExist) {
			_ = r.m.db.ClearSurvivorRisks(context.Background(), survivors)
			log.Printf("worktree removed, but its branch could not be deleted")
			return WorktreeRemoval{Branch: wt.Branch, BranchKept: true}, nil
		}
		return WorktreeRemoval{}, errWorktreeRemoveFailed
	}

	_ = r.m.db.ClearSurvivorRisks(context.Background(), survivors)
	return WorktreeRemoval{Branch: wt.Branch, BranchKept: kept}, nil
}

// WorktreeUsage reports the number of worktree folders, their allocated disk
// bytes, and how many are not referenced by any stored run.
func (r *Runs) WorktreeUsage(ctx context.Context) (WorktreeUsage, error) {
	dir := r.worktreesRoot()
	if dir == "" {
		return WorktreeUsage{}, nil
	}
	out := WorktreeUsage{Folder: dir}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, nil
	}
	canonDir := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		canonDir = resolved
	}
	known, err := r.m.db.KnownWorktreeRoots(ctx)
	if err != nil {
		return WorktreeUsage{}, mapSafeError(err, errStore)
	}
	type devIno struct {
		dev uint64
		ino uint64
	}
	seen := make(map[devIno]bool)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return WorktreeUsage{}, err
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		out.Count++
		full := filepath.Join(dir, entry.Name())
		canon := filepath.Join(canonDir, entry.Name())
		if !known[canon] && !known[full] {
			out.Unlisted++
		}
		err := filepath.WalkDir(full, func(path string, d fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return nil
			}
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				if st.Nlink > 1 {
					key := devIno{dev: uint64(st.Dev), ino: st.Ino}
					if seen[key] {
						return nil
					}
					seen[key] = true
				}
				if st.Blocks > 0 {
					out.Bytes += st.Blocks * 512
				}
			}
			return nil
		})
		if err != nil && errors.Is(err, context.Canceled) {
			return WorktreeUsage{}, err
		}
		if err != nil && errors.Is(err, context.DeadlineExceeded) {
			return WorktreeUsage{}, err
		}
	}
	return out, nil
}

// ShowWorktree opens a run's worktree folder in Finder.
func (r *Runs) ShowWorktree(ctx context.Context, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return errInvalid
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return mapSafeError(err, errStore)
	}
	if snap.Frozen.Worktree == nil {
		return errWorktreeNone
	}
	return r.openExistingDir(snap.Frozen.Worktree.Root)
}

// ShowWorktreesFolder opens Vela's worktrees folder in Finder.
func (r *Runs) ShowWorktreesFolder(ctx context.Context) error {
	dir := r.worktreesRoot()
	if dir == "" {
		return errWorktreeUnavailable
	}
	return r.openExistingDir(dir)
}

func (r *Runs) openExistingDir(path string) error {
	r.mu.Lock()
	opener := r.openFolder
	r.mu.Unlock()
	if opener == nil {
		return errWorktreeNoOpener
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return errWorktreeMissingFolder
	}
	if err := opener(path); err != nil {
		return errWorktreeNoOpener
	}
	return nil
}
