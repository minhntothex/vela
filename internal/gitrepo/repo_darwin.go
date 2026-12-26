package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Repository is what Open found for a folder.
type Repository struct {
	Root      string // Top of the working tree the folder is in.
	Prefix    string // The folder's path inside Root; empty for Root itself.
	CommonDir string // The Git directory that all worktrees of the repository share.
	Head      string // The current commit.
	Branch    string // Empty when HEAD is detached.
}

// Open reads the repository a folder is in. A folder of a linked worktree or of a
// submodule is read as its own working tree.
func Open(ctx context.Context, folder string) (Repository, error) {
	if info, err := os.Stat(folder); err != nil || !info.IsDir() || !filepath.IsAbs(folder) {
		return Repository{}, &Error{Kind: ErrNotRepository}
	}
	c := call{dir: folder}
	kind, err := c.line(ctx, "rev-parse", "--is-bare-repository", "--is-inside-work-tree")
	if err != nil {
		if strings.Contains(detail(err), "not a git repository") {
			return Repository{}, &Error{Kind: ErrNotRepository}
		}
		return Repository{}, err
	}
	switch kind {
	case "false\ntrue":
	case "true\nfalse":
		return Repository{}, &Error{Kind: ErrBare}
	default: // Inside the Git directory.
		return Repository{}, &Error{Kind: ErrNotRepository}
	}
	var repo Repository
	var gitDir string
	for _, value := range []struct {
		into *string
		args []string
	}{
		{&repo.Root, []string{"--show-toplevel"}},
		{&repo.Prefix, []string{"--show-prefix"}},
		{&repo.CommonDir, []string{"--path-format=absolute", "--git-common-dir"}},
		{&gitDir, []string{"--absolute-git-dir"}},
	} {
		if *value.into, err = c.line(ctx, append([]string{"rev-parse"}, value.args...)...); err != nil {
			return Repository{}, err
		}
	}
	repo.Prefix = strings.TrimSuffix(repo.Prefix, "/")
	if repo.Head, repo.Branch, err = c.head(ctx); err != nil {
		return Repository{}, err
	}
	if repo.Head == "" {
		return Repository{}, &Error{Kind: ErrNoCommit}
	}
	if busy(gitDir) {
		return Repository{}, &Error{Kind: ErrBusy}
	}
	sparse, err := c.isSparse(ctx)
	if err != nil {
		return Repository{}, err
	}
	if sparse {
		return Repository{}, &Error{Kind: ErrSparse}
	}
	return repo, nil
}

func (c call) isSparse(ctx context.Context) (bool, error) {
	sparse, err := c.line(ctx, "config", "--type=bool", "core.sparseCheckout")
	if err != nil && !exited(err, 1) {
		return false, err
	}
	return sparse == "true", nil
}

// head is the current commit and branch. Either is empty when there is none.
func (c call) head(ctx context.Context) (commit, branch string, err error) {
	commit, err = c.line(ctx, "rev-parse", "--quiet", "--verify", "HEAD^{commit}")
	if err != nil && !exited(err, 1) {
		return "", "", err
	}
	ref, err := c.line(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil && !exited(err, 1) {
		return "", "", err
	}
	branch, _ = strings.CutPrefix(ref, "refs/heads/")
	return commit, branch, nil
}

func busy(gitDir string) bool {
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG", "rebase-merge", "rebase-apply", "sequencer"} {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); err == nil {
			return true
		}
	}
	return false
}

// Lists of paths are cut at this length; their totals are not.
const listLimit = 100

// List is the start of a list and its full length.
type List struct {
	Paths []string
	Total int
}

func (l *List) add(path string) {
	if l.Total < listLimit {
		l.Paths = append(l.Paths, path)
	}
	l.Total++
}

// Missing is what a new worktree would not have.
type Missing struct {
	Changes    int  // Uncommitted changes, untracked files included.
	Ignored    List // Folders that are ignored as a whole are one entry.
	Submodules List
}

// Lacks reads what a new worktree of repo would not have.
func Lacks(ctx context.Context, repo Repository) (Missing, error) {
	c := call{dir: repo.Root}
	var missing Missing
	if err := c.changes(ctx, func(string) { missing.Changes++ }); err != nil {
		return Missing{}, err
	}
	if err := c.ignored(ctx, missing.Ignored.add); err != nil {
		return Missing{}, err
	}
	err := c.each(ctx, func(entry string) {
		if info, path, ok := strings.Cut(entry, "\t"); ok && strings.HasPrefix(info, gitlink) {
			missing.Submodules.add(path)
		}
	}, "ls-tree", "-r", "-z", "--full-tree", repo.Head)
	if err != nil {
		return Missing{}, err
	}
	return missing, nil
}

// changes calls do with the status and path of every uncommitted change.
func (c call) changes(ctx context.Context, do func(string)) error {
	return c.each(ctx, do, "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
}

func (c call) ignored(ctx context.Context, do func(string)) error {
	return c.each(ctx, do, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory")
}

// Differs reports whether the file at path, relative to the root, is not what
// commit holds after the filters that Git applies when adding it. A file that
// the commit does not have differs.
func Differs(ctx context.Context, repo Repository, commit, path string) (bool, error) {
	if !objectID(commit) || !filepath.IsLocal(path) {
		return false, &Error{Kind: ErrArgument}
	}
	c := call{dir: repo.Root}
	entry, err := c.line(ctx, "ls-tree", "-z", "--full-tree", commit, "--", filepath.Clean(path))
	if err != nil {
		return false, err
	}
	info, _, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(info) // Mode, type and object.
	if !ok || len(fields) != 3 || fields[1] != "blob" {
		return true, nil
	}
	full := filepath.Join(repo.Root, path)
	stat, err := os.Lstat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	args := []string{"hash-object", "--path=" + filepath.Clean(path), "--", full}
	switch {
	case fields[0] == symlink && stat.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return false, err
		}
		c.stdin, args = strings.NewReader(target), []string{"hash-object", "--no-filters", "--stdin"}
	case fields[0] == symlink || !stat.Mode().IsRegular():
		return true, nil
	}
	id, err := c.line(ctx, args...)
	return id != fields[2], err
}

// HasDir reports whether commit contains a tree (directory) at dir, relative
// to repo.Root. Empty or "." always returns true.
func HasDir(ctx context.Context, repo Repository, commit, dir string) (bool, error) {
	clean := filepath.Clean(dir)
	if dir == "" || clean == "." {
		return true, nil
	}
	if !objectID(commit) || !filepath.IsLocal(clean) {
		return false, &Error{Kind: ErrArgument}
	}
	entry, err := call{dir: repo.Root}.line(ctx, "ls-tree", "-z", "--full-tree", commit, "--", clean)
	if err != nil {
		return false, err
	}
	info, _, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(info)
	return ok && len(fields) == 3 && fields[1] == "tree", nil
}

// HasFile reports whether commit contains a blob at path, relative to repo.Root.
func HasFile(ctx context.Context, repo Repository, commit, path string) (bool, error) {
	clean := filepath.Clean(path)
	if !objectID(commit) || !filepath.IsLocal(clean) {
		return false, &Error{Kind: ErrArgument}
	}
	entry, err := call{dir: repo.Root}.line(ctx, "ls-tree", "-z", "--full-tree", commit, "--", clean)
	if err != nil {
		return false, err
	}
	info, _, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(info)
	return ok && len(fields) == 3 && fields[1] == "blob", nil
}

// Identity is a name and an email for a commit.
type Identity struct{ Name, Email string }

// IdentityIn is the author Git would use in folder. It is absent when the
// configuration has no name or email; a guess from the machine's name is none.
func IdentityIn(ctx context.Context, folder string) (Identity, bool, error) {
	line, err := call{dir: folder}.line(ctx, "-c", "user.useConfigOnly=true", "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		message := detail(err)
		for _, missing := range []string{"tell me who you are", "identity unknown", "empty ident", "auto-detect", "was given"} {
			if strings.Contains(strings.ToLower(message), missing) {
				return Identity{}, false, nil
			}
		}
		return Identity{}, false, err
	}
	// "Name <email> seconds zone"
	name, rest, ok := strings.Cut(line, " <")
	end := strings.LastIndex(rest, "> ")
	if !ok || name == "" || end <= 0 {
		return Identity{}, false, nil
	}
	return Identity{Name: name, Email: rest[:end]}, true, nil
}

// Remote is a remote and where a push to it goes.
type Remote struct {
	Name string
	URL  string // Without user name and password.
	Many bool   // More than one push URL; a push is then refused.
}

// Remotes lists the remotes of a repository by the folder of one of its worktrees.
func Remotes(ctx context.Context, folder string) ([]Remote, error) {
	c := call{dir: folder}
	names, err := c.line(ctx, "remote")
	if err != nil || names == "" {
		return nil, err
	}
	var remotes []Remote
	for _, name := range strings.Split(names, "\n") {
		if strings.HasPrefix(name, "-") {
			continue
		}
		urls, err := c.line(ctx, "remote", "get-url", "--push", "--all", "--", name)
		if err != nil {
			return nil, err
		}
		first, _, many := strings.Cut(urls, "\n")
		remotes = append(remotes, Remote{Name: name, URL: scrub(first), Many: many})
	}
	return remotes, nil
}

// Files calls do with the path, relative to folder, of every file in it that is
// tracked or new. Ignored files are left out; deleted ones may still be named.
func Files(ctx context.Context, folder string, do func(string)) error {
	c := call{dir: folder}
	inside, err := c.line(ctx, "rev-parse", "--is-inside-work-tree")
	if err != nil && strings.Contains(detail(err), "not a git repository") || err == nil && inside != "true" {
		return &Error{Kind: ErrNotRepository}
	}
	if err != nil {
		return err
	}
	return c.each(ctx, do, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
}
