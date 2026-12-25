package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/minhntothex/vela/internal/gitrepo"
	"github.com/minhntothex/vela/internal/workflow"
)

const worktreePreviewPathLimit = 5

// WorktreePreview describes a run's Git worktree in previews and confirmations.
type WorktreePreview struct {
	Branch          string   `json:"branch"`
	Base            string   `json:"base"`
	Folder          string   `json:"folder"`
	New             bool     `json:"new,omitempty"`
	Changes         int      `json:"changes,omitempty"`
	Ignored         []string `json:"ignored,omitempty"`
	IgnoredTotal    int      `json:"ignoredTotal,omitempty"`
	Submodules      []string `json:"submodules,omitempty"`
	SubmodulesTotal int      `json:"submodulesTotal,omitempty"`
}

// worktreeError carries only fixed user-facing sentences (and vetted relative
// filenames), never raw Git stderr or host paths.
type worktreeError struct {
	msg string
}

func (e worktreeError) Error() string { return e.msg }

var (
	errWorktreeUnavailable = worktreeError{"Worktrees are not configured for this Vela instance."}
	errWorktreeGone        = worktreeError{"The run's worktree is gone, so this run cannot continue."}
	errWorktreeCheck       = worktreeError{"Could not verify the run's worktree."}
	errWorktreeOpen        = worktreeError{"Could not read the Git repository for a worktree."}
	errWorktreeAdd         = worktreeError{"Could not create a Git worktree for this run."}
	errWorktreeContextRead = worktreeError{"Could not compare context files with the current commit."}
	errWorktreeMCPRead     = worktreeError{"Could not compare .mcp.json with the current commit."}
)

// AttachWorktreesDir sets the directory where Vela creates run worktrees.
// Deliberately not a bound Wails method.
func AttachWorktreesDir(r *Runs, dir string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.worktreesDir = dir
	r.mu.Unlock()
}

func (r *Runs) worktreesRoot() string {
	r.mu.Lock()
	dir := r.worktreesDir
	r.mu.Unlock()
	return dir
}

func gitWorktree(wt *workflow.Worktree) gitrepo.Worktree {
	return gitrepo.Worktree{
		Repository: wt.Repository,
		Root:       wt.Root,
		Branch:     wt.Branch,
		Base:       wt.Base,
	}
}

func mapOpenWorktreeError(err error) error {
	switch {
	case errors.Is(err, gitrepo.ErrNotRepository):
		return worktreeError{"This project is not in a Git repository, so it cannot run in a worktree."}
	case errors.Is(err, gitrepo.ErrNoCommit):
		return worktreeError{"This Git repository has no commit yet. Make a commit first, or run without a worktree."}
	case errors.Is(err, gitrepo.ErrBusy):
		return worktreeError{"This repository is in the middle of a merge, rebase or similar Git operation. Finish it first, or run without a worktree."}
	case errors.Is(err, gitrepo.ErrBare):
		return worktreeError{"Bare Git repositories cannot run in a worktree."}
	case errors.Is(err, gitrepo.ErrSparse):
		return worktreeError{"Repositories with sparse checkout enabled cannot run in a worktree."}
	default:
		return errWorktreeOpen
	}
}

func checkStoredWorktree(ctx context.Context, wt *workflow.Worktree) error {
	if wt == nil {
		return nil
	}
	if _, err := gitrepo.Check(ctx, gitWorktree(wt)); err != nil {
		if errors.Is(err, gitrepo.ErrGone) {
			return errWorktreeGone
		}
		return errWorktreeCheck
	}
	return nil
}

// canonicalPlannedPath resolves symlinks on the deepest existing ancestor of
// parent so the planned worktree root matches the canonical path Add creates.
func canonicalPlannedPath(parent, child string) (string, error) {
	clean := filepath.Clean(parent)
	if !filepath.IsAbs(clean) || child == "" {
		return "", errWorktreeUnavailable
	}
	var tail []string
	cur := clean
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, tail...)
			parts = append(parts, child)
			return filepath.Join(parts...), nil
		}
		next := filepath.Dir(cur)
		if next == cur {
			return "", errWorktreeUnavailable
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = next
	}
}

func joinPrefix(prefix, rel string) string {
	if prefix == "" {
		return filepath.Clean(rel)
	}
	return filepath.Join(prefix, rel)
}

func planNewWorktree(
	ctx context.Context,
	worktreesDir, runID, workflowName, projectWorkspace string,
	contextFiles map[string]workflow.ContextReference,
) (*gitrepo.Repository, *workflow.Worktree, string, *WorktreePreview, error) {
	if worktreesDir == "" || runID == "" {
		return nil, nil, "", nil, errWorktreeUnavailable
	}
	repo, err := gitrepo.Open(ctx, projectWorkspace)
	if err != nil {
		return nil, nil, "", nil, mapOpenWorktreeError(err)
	}
	if repo.Prefix != "" {
		hasDir, err := gitrepo.HasDir(ctx, repo, repo.Head, repo.Prefix)
		if err != nil {
			return nil, nil, "", nil, errWorktreeOpen
		}
		if !hasDir {
			return nil, nil, "", nil, worktreeError{"The project's working directory does not exist in the current commit. Commit it first, or run without a worktree."}
		}
	}
	keys := make([]string, 0, len(contextFiles))
	for k := range contextFiles {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		ref := contextFiles[k]
		differs, err := gitrepo.Differs(ctx, repo, repo.Head, joinPrefix(repo.Prefix, ref.Path))
		if err != nil {
			return nil, nil, "", nil, errWorktreeContextRead
		}
		if differs {
			return nil, nil, "", nil, worktreeError{fmt.Sprintf("Commit %s first, or run without a worktree. It differs from the commit the worktree starts from.", ref.Path)}
		}
	}
	wtRoot, err := canonicalPlannedPath(worktreesDir, runID)
	if err != nil {
		return nil, nil, "", nil, err
	}
	branch := gitrepo.BranchName(workflowName, runID)
	wtWorkspace := wtRoot
	if repo.Prefix != "" {
		wtWorkspace = filepath.Join(wtRoot, repo.Prefix)
	}
	frozenWT := &workflow.Worktree{
		Project:    projectWorkspace,
		Repository: repo.CommonDir,
		Root:       wtRoot,
		Branch:     branch,
		Base:       repo.Head,
	}
	previewWT := &WorktreePreview{
		Branch: branch,
		Base:   repo.Head,
		Folder: wtRoot,
		New:    true,
	}
	return &repo, frozenWT, wtWorkspace, previewWT, nil
}

func checkWorktreeMCP(ctx context.Context, repo gitrepo.Repository, projectWorkspace string) error {
	_, statErr := os.Lstat(filepath.Join(projectWorkspace, ".mcp.json"))
	inFolder := statErr == nil
	mcpRepoRel := joinPrefix(repo.Prefix, ".mcp.json")
	inCommit := false
	if !inFolder {
		var err error
		inCommit, err = gitrepo.HasFile(ctx, repo, repo.Head, mcpRepoRel)
		if err != nil {
			return errWorktreeMCPRead
		}
	}
	if !inFolder && !inCommit {
		return nil
	}
	differs, err := gitrepo.Differs(ctx, repo, repo.Head, mcpRepoRel)
	if err != nil {
		return errWorktreeMCPRead
	}
	if differs {
		return worktreeError{"Commit .mcp.json first, or run without a worktree. It differs from the commit the worktree starts from."}
	}
	return nil
}

func fillWorktreeLacks(ctx context.Context, repo *gitrepo.Repository, wt *WorktreePreview) (*WorktreePreview, error) {
	if wt == nil {
		return nil, nil
	}
	copied := *wt
	if repo == nil || !wt.New {
		return &copied, nil
	}
	missing, err := gitrepo.Lacks(ctx, *repo)
	if err != nil {
		return nil, errWorktreeOpen
	}
	copied.Changes = missing.Changes
	copied.IgnoredTotal = missing.Ignored.Total
	if n := min(len(missing.Ignored.Paths), worktreePreviewPathLimit); n > 0 {
		copied.Ignored = slices.Clone(missing.Ignored.Paths[:n])
	}
	copied.SubmodulesTotal = missing.Submodules.Total
	if n := min(len(missing.Submodules.Paths), worktreePreviewPathLimit); n > 0 {
		copied.Submodules = slices.Clone(missing.Submodules.Paths[:n])
	}
	return &copied, nil
}

func (r *Runs) createWorktree(ctx context.Context, l *launchPlan) (gitrepo.Worktree, error) {
	if l == nil || l.repo == nil || l.frozen.Worktree == nil {
		return gitrepo.Worktree{}, errWorktreeAdd
	}
	wt, err := gitrepo.Add(ctx, *l.repo, l.frozen.Worktree.Root, l.frozen.Worktree.Branch, l.frozen.Worktree.Base)
	if err != nil {
		if ctx.Err() != nil {
			return gitrepo.Worktree{}, errStart
		}
		return gitrepo.Worktree{}, errWorktreeAdd
	}
	info, err := os.Stat(l.frozen.Workspace)
	if err != nil || !info.IsDir() {
		r.undoWorktree(wt)
		return gitrepo.Worktree{}, worktreeError{"The project's working directory was not created in the worktree."}
	}
	keys := make([]string, 0, len(l.frozen.Context))
	for k := range l.frozen.Context {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		ref := l.frozen.Context[k]
		data, err := os.ReadFile(filepath.Join(l.frozen.Workspace, ref.Path))
		if err != nil || sha256.Sum256(data) != ref.SHA256 {
			r.undoWorktree(wt)
			return gitrepo.Worktree{}, worktreeError{fmt.Sprintf("Commit %s first, or run without a worktree. It differs from the commit the worktree starts from.", ref.Path)}
		}
	}
	return wt, nil
}

func (r *Runs) undoWorktree(wt gitrepo.Worktree) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := gitrepo.Undo(ctx, wt); err != nil {
		if errors.Is(err, gitrepo.ErrNotFresh) {
			log.Printf("worktree undo skipped: folder is no longer fresh")
		} else if !errors.Is(err, gitrepo.ErrGone) {
			log.Printf("worktree undo failed")
		}
	}
}

// undoWorktreeIfUnstarted removes a newly created worktree only when the run
// row was never written to the database. Call after the workspace lease is
// released.
func (r *Runs) undoWorktreeIfUnstarted(runID string, wt *gitrepo.Worktree) {
	if wt == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Any other answer leaves open whether the run exists, so the worktree stays.
	if _, err := r.m.db.LoadCheckpoint(ctx, runID); !errors.Is(err, sql.ErrNoRows) {
		return
	}
	r.undoWorktree(*wt)
}
