package gitrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Worktree is a worktree as it was made. Store all of it: every later step
// checks the folder against it.
type Worktree struct {
	Repository string // The repository's common Git directory.
	Root       string
	Branch     string // Without refs/heads/.
	Base       string // The commit it started from.
}

// Vietnamese letters by the ASCII letter they are written with.
var latin = func() map[rune]rune {
	letters := map[rune]rune{}
	for base, marked := range map[rune]string{
		'a': "àáảãạăằắẳẵặâầấẩẫậ", 'd': "đ", 'e': "èéẻẽẹêềếểễệ", 'i': "ìíỉĩị",
		'o': "òóỏõọôồốổỗộơờớởỡợ", 'u': "ùúủũụưừứửữự", 'y': "ỳýỷỹỵ",
	} {
		for _, letter := range marked {
			letters[letter] = base
		}
	}
	return letters
}()

// BranchName is the branch of a run's worktree: lower case ASCII, bounded and
// never empty, whatever the workflow is called.
func BranchName(workflow, runID string) string {
	slug := func(text string, limit int, between string) string {
		var out strings.Builder
		gap := false
		for _, r := range strings.ToLower(text) {
			if to, ok := latin[r]; ok {
				r = to
			}
			switch {
			case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
				if gap && out.Len() > 0 {
					out.WriteString(between)
				}
				gap = false
				out.WriteRune(r)
			case !unicode.Is(unicode.Mn, r): // A combining mark belongs to the letter before it.
				gap = true
			}
			if out.Len() >= limit {
				break
			}
		}
		return out.String()
	}
	name, id := slug(workflow, 40, "-"), slug(runID, 8, "")
	if name == "" {
		name = "run"
	}
	if id == "" {
		id = "0"
	}
	return "vela/" + name + "-" + id
}

func (c call) branchName(ctx context.Context, branch string) error {
	if strings.HasPrefix(branch, "-") {
		return &Error{Kind: ErrArgument}
	}
	if _, err := c.git(ctx, "check-ref-format", "refs/heads/"+branch); err != nil {
		if exited(err, 1) {
			return &Error{Kind: ErrArgument}
		}
		return err
	}
	return nil
}

// tip is the commit of a local branch, or nothing when there is no such branch.
func (c call) tip(ctx context.Context, branch string) (string, error) {
	id, err := c.line(ctx, "rev-parse", "--quiet", "--verify", "refs/heads/"+branch)
	if exited(err, 1) {
		return "", nil
	}
	return id, err
}

// Add makes a worktree at folder on a new branch from commit. It refuses an
// existing folder or branch, and leaves nothing behind when it fails.
func Add(ctx context.Context, repo Repository, folder, branch, commit string) (Worktree, error) {
	c := call{dir: repo.Root}
	if !filepath.IsAbs(folder) || !objectID(commit) {
		return Worktree{}, &Error{Kind: ErrArgument}
	}
	if err := c.branchName(ctx, branch); err != nil {
		return Worktree{}, err
	}
	folder = filepath.Clean(folder)
	parent := filepath.Dir(folder)
	_, statErr := os.Lstat(parent)
	madeParent := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return Worktree{}, err
	}
	// Making the folder and then the branch, each only if absent, is what makes
	// it safe to delete them after a failure.
	if err := os.Mkdir(folder, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Worktree{}, &Error{Kind: ErrExists}
		}
		return Worktree{}, err
	}
	undo := func(ownBranch bool) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		forget(repo.CommonDir, folder)
		os.RemoveAll(folder)
		if ownBranch {
			c.git(ctx, "update-ref", "-d", "refs/heads/"+branch, commit)
		}
		if madeParent {
			os.Remove(parent) // Only while it is empty.
		}
	}
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		undo(false)
		return Worktree{}, err
	}
	// An empty old value means the branch must not exist. A cancel must not hide
	// whether it was made, or it would stay behind.
	if err := ctx.Err(); err != nil {
		undo(false)
		return Worktree{}, err
	}
	if _, err := c.git(context.WithoutCancel(ctx), "update-ref", "refs/heads/"+branch, commit, ""); err != nil {
		undo(false)
		if tip, tipErr := c.tip(ctx, branch); tipErr == nil && tip != "" {
			return Worktree{}, &Error{Kind: ErrExists}
		}
		return Worktree{}, err
	}
	if _, err := c.git(ctx, "worktree", "add", "--quiet", "--", root, branch); err != nil {
		undo(true)
		return Worktree{}, err
	}
	return Worktree{Repository: repo.CommonDir, Root: root, Branch: branch, Base: commit}, nil
}

// forget removes the repository's record of the worktree at folder. Pruning
// would also drop records of the user's worktrees that are only absent now.
func forget(commonDir, folder string) {
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(filepath.Join(commonDir, "worktrees"))
	for _, entry := range entries {
		record := filepath.Join(commonDir, "worktrees", entry.Name())
		link, err := os.ReadFile(filepath.Join(record, "gitdir"))
		halfMade := errors.Is(err, os.ErrNotExist) && entry.Name() == filepath.Base(folder)
		if halfMade || strings.TrimSpace(string(link)) == filepath.Join(real, ".git") {
			os.RemoveAll(record)
		}
	}
}

// State is where a worktree stands.
type State struct {
	Head     string // Empty when there is no commit.
	Branch   string // Empty when detached.
	OnBranch bool   // Still on the branch it was made with.
}

// Check reports ErrGone unless the folder is still a worktree of the recorded
// repository.
func Check(ctx context.Context, wt Worktree) (State, error) {
	// Every later step goes through here, so stored values never reach Git as options.
	if !objectID(wt.Base) || strings.HasPrefix(wt.Branch, "-") {
		return State{}, &Error{Kind: ErrArgument}
	}
	gone := &Error{Kind: ErrGone}
	if info, err := os.Lstat(wt.Root); err != nil || !info.IsDir() {
		return State{}, gone
	}
	if info, err := os.Lstat(filepath.Join(wt.Root, ".git")); err != nil || !info.Mode().IsRegular() {
		return State{}, gone
	}
	c := call{dir: wt.Root}
	for _, same := range []struct {
		want string
		args []string
	}{
		{wt.Repository, []string{"rev-parse", "--path-format=absolute", "--git-common-dir"}},
		{wt.Root, []string{"rev-parse", "--show-toplevel"}},
	} {
		got, err := c.line(ctx, same.args...)
		// A Git that cannot run at all says nothing about this worktree.
		if strings.Contains(detail(err), "not a git repository") || strings.Contains(detail(err), "invalid gitfile format") {
			return State{}, gone
		}
		if err != nil {
			return State{}, err
		}
		a, errA := os.Stat(got)
		b, errB := os.Stat(same.want)
		if errA != nil || errB != nil || !os.SameFile(a, b) {
			return State{}, gone
		}
	}
	head, branch, err := c.head(ctx)
	if err != nil {
		return State{}, err
	}
	return State{Head: head, Branch: branch, OnBranch: branch == wt.Branch}, nil
}

// Undo removes a worktree that is still as Add made it, with its branch. It is
// for a start that failed; anything else in the folder keeps all of it.
func Undo(ctx context.Context, wt Worktree) error {
	state, err := Check(ctx, wt)
	if err != nil {
		return err
	}
	c := call{dir: wt.Root}
	tip, err := c.tip(ctx, wt.Branch)
	if err != nil {
		return err
	}
	touched := !state.OnBranch || state.Head != wt.Base || tip != wt.Base
	if err := c.each(ctx, func(string) { touched = true }, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none"); err != nil {
		return err
	}
	if touched {
		return &Error{Kind: ErrNotFresh}
	}
	// A removal that is killed halfway cannot be tried again.
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	// Run from the repository: the folder goes away.
	repo := call{dir: wt.Repository}
	if _, err := repo.git(ctx, "worktree", "remove", "--", wt.Root); err != nil {
		return err
	}
	_, err = repo.git(ctx, "update-ref", "-d", "refs/heads/"+wt.Branch, wt.Base)
	return err
}

// Losses is what removing a worktree would delete. Show it, and give it back to
// Remove unchanged.
type Losses struct {
	Changes         int // Uncommitted changes, untracked files included.
	Ignored         List
	Submodules      List // Checked-out submodules whose Git data goes with the worktree.
	Commits         int  // Commits of the branch after the base that no remote-tracking branch has.
	DetachedCommits int  // Commits on a detached HEAD that no branch or tag has.
	BranchStays     bool // Whether Remove will keep the worktree's branch.
	Digest          string
}

// branchStays reports whether wt.Branch will be kept after wt.Root is removed:
// true when the branch has commits beyond Base or is checked out in another
// worktree.
func (c call) branchStays(ctx context.Context, wt Worktree) (bool, error) {
	tip, err := c.tip(ctx, wt.Branch)
	if err != nil || tip == "" {
		return tip != "", err
	}
	beyond, err := c.line(ctx, "rev-list", "--count", wt.Base+".."+tip, "--")
	if err != nil || beyond != "0" {
		return true, err
	}
	rootInfo, rootErr := os.Stat(wt.Root)
	var currentPath string
	usedElsewhere := false
	err = c.each(ctx, func(field string) {
		switch {
		case strings.HasPrefix(field, "worktree "):
			currentPath = strings.TrimPrefix(field, "worktree ")
		case field == "":
			currentPath = ""
		case field == "branch refs/heads/"+wt.Branch:
			same := false
			if rootErr == nil && currentPath != "" {
				if info, statErr := os.Stat(currentPath); statErr == nil && os.SameFile(rootInfo, info) {
					same = true
				}
			}
			if !same {
				usedElsewhere = true
			}
		}
	}, "worktree", "list", "--porcelain", "-z")
	return usedElsewhere, err
}

// AtRisk reads what removing the worktree would lose.
func AtRisk(ctx context.Context, wt Worktree) (Losses, error) {
	state, err := Check(ctx, wt)
	if err != nil {
		return Losses{}, err
	}
	c := call{dir: wt.Root}
	var losses Losses
	digest := sha256.New()
	note := func(kind, value string) { io.WriteString(digest, kind+value+"\x00") }
	if err := c.changes(ctx, func(entry string) { losses.Changes++; note("c", entry) }); err != nil {
		return Losses{}, err
	}
	if err := c.ignored(ctx, func(path string) { losses.Ignored.add(path); note("i", path) }); err != nil {
		return Losses{}, err
	}
	seenSub := map[string]bool{}
	var subPaths []string
	if err := c.each(ctx, func(entry string) {
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasPrefix(meta, gitlink+" ") || seenSub[path] {
			return
		}
		seenSub[path] = true
		if _, err := os.Lstat(filepath.Join(wt.Root, path, ".git")); err == nil {
			subPaths = append(subPaths, path)
		}
	}, "ls-files", "--stage", "-z"); err != nil {
		return Losses{}, err
	}
	for _, path := range subPaths {
		losses.Submodules.add(path)
		subHead, err := call{dir: filepath.Join(wt.Root, path)}.line(ctx, "rev-parse", "--quiet", "--verify", "HEAD^{commit}")
		if err != nil && !exited(err, 1) {
			return Losses{}, err
		}
		note("s", path+"\x00"+subHead)
	}
	commits, err := c.line(ctx, "rev-list", "--ignore-missing", "refs/heads/"+wt.Branch, "--not", wt.Base, "--remotes", "--")
	if err != nil {
		return Losses{}, err
	}
	for _, id := range strings.Fields(commits) {
		losses.Commits++
		note("k", id)
	}
	if state.Branch == "" && state.Head != "" {
		detached, err := c.line(ctx, "rev-list", "HEAD", "--not", wt.Base, "--branches", "--tags", "--remotes", "--")
		if err != nil {
			return Losses{}, err
		}
		for _, id := range strings.Fields(detached) {
			losses.DetachedCommits++
			note("d", id)
		}
	}
	stays, err := call{dir: wt.Repository}.branchStays(ctx, wt)
	if err != nil {
		return Losses{}, err
	}
	losses.BranchStays = stays
	if stays {
		note("b", "stays")
	} else {
		note("b", "delete")
	}
	losses.Digest = hex.EncodeToString(digest.Sum(nil))
	return losses, nil
}

// Remove deletes the worktree if it would still lose what the user saw. The
// branch stays while it has a commit beyond the base or is checked out elsewhere.
func Remove(ctx context.Context, wt Worktree, seen Losses) (branchKept bool, err error) {
	now, err := AtRisk(ctx, wt)
	if err != nil {
		return true, err
	}
	if now.Digest != seen.Digest {
		return true, &Error{Kind: ErrLossesChanged}
	}
	// A removal that is killed halfway cannot be tried again.
	if err := ctx.Err(); err != nil {
		return true, err
	}
	ctx = context.WithoutCancel(ctx)
	repo := call{dir: wt.Repository}
	args := []string{"worktree", "remove"}
	if now.Changes > 0 || now.Submodules.Total > 0 {
		args = append(args, "--force")
	}
	_, err = repo.git(ctx, append(args, "--", wt.Root)...)
	// Git also wants force for a clean worktree with a checked out submodule.
	if strings.Contains(detail(err), "containing submodules") {
		_, err = repo.git(ctx, "worktree", "remove", "--force", "--", wt.Root)
	}
	if err != nil {
		return true, err
	}
	stays, err := repo.branchStays(ctx, wt)
	if err != nil || stays {
		return true, err
	}
	tip, err := repo.tip(ctx, wt.Branch)
	if err != nil || tip == "" {
		return tip != "", err
	}
	if _, err := repo.git(ctx, "update-ref", "-d", "refs/heads/"+wt.Branch, tip); err != nil {
		return true, err
	}
	return false, nil
}
