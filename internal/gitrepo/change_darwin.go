package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/minhntothex/vela/internal/redact"
)

const (
	symlink = "120000"
	gitlink = "160000"

	fileLimit   = 1000
	commitLimit = 200
)

// Change is what a worktree holds beyond its base, written as a tree.
type Change struct {
	Base   string
	Parent string // HEAD, which a commit of the tree gets as its parent.
	Branch string
	Tree   string
	// Unchanged reports that the tree is the parent's: there is nothing to commit.
	Unchanged    bool
	Files        []File // From the base to the tree.
	FilesTotal   int
	Commits      []CommitInfo // Between the base and HEAD, newest first.
	CommitsTotal int
	HasLFS       bool // True when any changed path or new blob uses Git LFS.
}

// File is one file that differs between the base and the tree.
type File struct {
	Path    string
	OldPath string // Set for a rename.
	Kind    string // "added", "deleted", "modified", "renamed" or "type".
	OldMode string // "000000" when the file is absent.
	NewMode string
	Binary  bool
	OldSize int64 // Sizes are set for a binary file.
	NewSize int64
	Added   int // Lines, of a text file.
	Removed int

	oldBlob, newBlob string
}

// CommitInfo is a commit that was made in the worktree before the review.
type CommitInfo struct{ Hash, Subject, Name, Email string }

// Prepare writes the worktree's content as a tree, without touching its index or
// files, and describes how it differs from the base. secrets are values that
// must not leave the machine.
func Prepare(ctx context.Context, wt Worktree, secrets []string) (Change, error) {
	state, err := Check(ctx, wt)
	if err != nil {
		return Change{}, err
	}
	switch {
	case state.Branch == "":
		return Change{}, &Error{Kind: ErrDetached}
	case !state.OnBranch:
		return Change{}, &Error{Kind: ErrOtherBranch}
	case state.Head == "":
		return Change{}, &Error{Kind: ErrNoCommit}
	}
	c := call{dir: wt.Root, secrets: secrets}
	if err := c.ready(ctx, wt.Base, state.Head); err != nil {
		return Change{}, err
	}
	change := Change{Base: wt.Base, Parent: state.Head, Branch: wt.Branch}
	if change.Tree, err = c.writeTree(ctx, state.Head); err != nil {
		return Change{}, err
	}
	files, err := c.files(ctx, wt.Base, change.Tree)
	if err != nil {
		return Change{}, err
	}
	for _, file := range files {
		if file.OldMode == gitlink || file.NewMode == gitlink {
			return Change{}, &Error{Kind: ErrNested, Path: redact.Text(file.Path, secrets...)}
		}
	}
	if err := c.scan(ctx, change, files); err != nil {
		return Change{}, err
	}
	change.FilesTotal = len(files)
	change.Files = files[:min(len(files), fileLimit)]
	parentTree, err := c.line(ctx, "rev-parse", "--verify", state.Head+"^{tree}")
	if err != nil {
		return Change{}, err
	}
	change.Unchanged = parentTree == change.Tree
	if change.Commits, change.CommitsTotal, err = c.commits(ctx, wt.Base, state.Head); err != nil {
		return Change{}, err
	}
	if change.HasLFS, err = c.hasLFS(ctx, wt.Base, state.Head, change.Tree); err != nil {
		return Change{}, err
	}
	return change, nil
}

// ready refuses the states in which a tree of the files would mislead.
func (c call) ready(ctx context.Context, base, head string) error {
	gitDir, err := c.line(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	unmerged := busy(gitDir)
	if err := c.each(ctx, func(string) { unmerged = true }, "ls-files", "--unmerged", "-z"); err != nil {
		return err
	}
	if unmerged {
		return &Error{Kind: ErrBusy}
	}
	if _, err := c.git(ctx, "merge-base", "--is-ancestor", base, head); err != nil {
		if exited(err, 1) {
			return &Error{Kind: ErrRewritten}
		}
		return err
	}
	// Files that sparse checkout left out would read as deleted.
	sparse, err := c.isSparse(ctx)
	if err != nil {
		return err
	}
	if sparse {
		return &Error{Kind: ErrSparse}
	}
	return nil
}

// What `git add` prints for the files it cannot take.
var refusals = []struct {
	match *regexp.Regexp
	kind  error
}{
	{regexp.MustCompile(`'(.+?)/?' does not have a commit checked out`), ErrNested},
	{regexp.MustCompile(`unable to index file '?(.*?)'?\n?$`), ErrUnreadable},
	// Without a path too: a line break in the name splits the message.
	{regexp.MustCompile(`could not open directory(?: '(.*?)/?': )?`), ErrUnreadable},
}

// writeTree adds every file that is not ignored to an index of its own, on top of
// parent, and returns the tree.
// shortcut: the index starts without file times, so every file is read again;
// start from a copy of the worktree's index if large repositories are too slow.
func (c call) writeTree(ctx context.Context, parent string) (string, error) {
	dir, err := os.MkdirTemp("", "vela-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	c.env = []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	if _, err := c.git(ctx, "read-tree", parent); err != nil {
		return "", err
	}
	// Git skips a folder it cannot open and still succeeds, so every line of its
	// messages counts, however many warnings come first.
	var refused *Error
	warnings := &splitter{line: func(line []byte, _ bool) {
		for _, refusal := range refusals {
			if found := refusal.match.FindSubmatch(line); refused == nil && found != nil {
				refused = &Error{Kind: refusal.kind, Path: redact.Text(string(found[1]), c.secrets...), Detail: clean(string(line), c.secrets)}
			}
		}
	}}
	add := c
	add.stderr = warnings
	_, err = add.git(ctx, "add", "--all")
	warnings.end()
	if err != nil && !errors.Is(err, ErrGit) {
		return "", err
	}
	if refused != nil {
		return "", refused
	}
	if err != nil {
		return "", &Error{Kind: ErrUnreadable, Detail: detail(err)}
	}
	return c.line(ctx, "write-tree")
}

// files lists how tree differs from base, with renames.
func (c call) files(ctx context.Context, base, tree string) ([]File, error) {
	diff := []string{"diff-tree", "-r", "-z", "-M", "--no-commit-id", "--no-abbrev", "--no-ext-diff", "--no-textconv"}
	var files []File
	var next *File
	paths := 0
	err := c.each(ctx, func(record string) {
		if paths == 0 {
			// ":oldmode newmode oldblob newblob status"
			f := strings.Fields(strings.TrimPrefix(record, ":"))
			if len(f) != 5 {
				return
			}
			next = &File{OldMode: f[0], NewMode: f[1], oldBlob: f[2], newBlob: f[3], Kind: "modified"}
			paths = 1
			switch f[4][0] {
			case 'A':
				next.Kind = "added"
			case 'D':
				next.Kind = "deleted"
			case 'T':
				next.Kind = "type"
			case 'R':
				next.Kind, paths = "renamed", 2
			}
			return
		}
		if paths--; paths == 1 {
			next.OldPath = record
			return
		}
		next.Path = record
		files = append(files, *next)
	}, append(diff, "--raw", base, tree)...)
	if err != nil {
		return nil, err
	}

	byPath := make(map[string]int, len(files))
	for i, file := range files {
		byPath[file.Path] = i
	}
	var added, removed string
	names := 0
	count := func(path string) {
		i, ok := byPath[path]
		if !ok {
			return
		}
		files[i].Binary = added == "-"
		files[i].Added, _ = strconv.Atoi(added)
		files[i].Removed, _ = strconv.Atoi(removed)
	}
	err = c.each(ctx, func(record string) {
		if names > 0 { // The old and then the new path of a rename.
			if names--; names == 0 {
				count(record)
			}
			return
		}
		f := strings.SplitN(record, "\t", 3)
		if len(f) != 3 {
			return
		}
		added, removed = f[0], f[1]
		if f[2] == "" {
			names = 2
			return
		}
		count(f[2])
	}, append(diff, "--numstat", base, tree)...)
	if err != nil {
		return nil, err
	}
	return files, c.sizes(ctx, files)
}

// sizes fills in the sizes of the binary files.
func (c call) sizes(ctx context.Context, files []File) error {
	var ask strings.Builder
	for _, file := range files {
		if file.Binary {
			for _, blob := range []string{file.oldBlob, file.newBlob} {
				if strings.Trim(blob, "0") != "" {
					ask.WriteString(blob + "\n")
				}
			}
		}
	}
	if ask.Len() == 0 {
		return nil
	}
	c.stdin = strings.NewReader(ask.String())
	out, err := c.line(ctx, "cat-file", "--batch-check")
	if err != nil {
		return err
	}
	sizes := map[string]int64{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 3 {
			sizes[f[0]], _ = strconv.ParseInt(f[2], 10, 64)
		}
	}
	for i := range files {
		if files[i].Binary {
			files[i].OldSize, files[i].NewSize = sizes[files[i].oldBlob], sizes[files[i].newBlob]
		}
	}
	return nil
}

// scan looks for secrets in everything a push of the change would carry: each
// object that the base does not have, of the tree and of the commits since the
// base, and their paths.
func (c call) scan(ctx context.Context, change Change, files []File) error {
	var secrets [][]byte
	longest := 0
	for _, secret := range c.secrets {
		if secret != "" {
			secrets = append(secrets, []byte(secret))
			longest = max(longest, len(secret))
		}
	}
	if len(secrets) == 0 {
		return nil
	}
	found := func(path string) error {
		return &Error{Kind: ErrSecret, Path: redact.Text(path, c.secrets...)}
	}
	holds := func(text string) bool {
		return slices.ContainsFunc(secrets, func(s []byte) bool { return bytes.Contains([]byte(text), s) })
	}
	for _, file := range files {
		for _, path := range []string{file.Path, file.OldPath} {
			if holds(path) && file.Kind != "deleted" && !(path == file.OldPath && file.Kind == "renamed") {
				return found(path)
			}
		}
	}
	out, err := c.line(ctx, "rev-list", "--objects", change.Parent, change.Tree, "--not", change.Base, change.Base+"^{tree}", "--")
	if err != nil {
		return err
	}
	if out == "" {
		return nil
	}
	paths := map[string]string{}
	var ask strings.Builder
	for _, line := range strings.Split(out, "\n") {
		id, path, _ := strings.Cut(line, " ")
		if holds(path) {
			return found(path)
		}
		paths[id] = path
		ask.WriteString(id + "\n")
	}
	search := &objects{secrets: secrets, keep: longest - 1}
	c.stdin, c.stdout = strings.NewReader(ask.String()), search
	if _, err := c.git(ctx, "cat-file", "--batch"); err != nil {
		return err
	}
	switch {
	case search.hit == "":
		return nil
	case search.kind == "commit":
		return found("commit " + search.hit[:12])
	case paths[search.hit] == "":
		return found("a file name")
	}
	return found(paths[search.hit])
}

// objects searches the output of `cat-file --batch` as it arrives, so that no
// object is held whole.
type objects struct {
	secrets [][]byte
	keep    int    // Bytes of a chunk that a value can start in and end in the next.
	header  []byte // "id type size"
	left    int64  // Content bytes still to come.
	id      string
	tail    []byte
	hit     string // The first object with a secret,
	kind    string // and its type.
	current string
}

func (o *objects) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		if o.left == 0 {
			i := bytes.IndexByte(p, '\n')
			if i < 0 {
				o.header = append(o.header, p...)
				break
			}
			line := string(append(o.header, p[:i]...))
			o.header, p = o.header[:0], p[i+1:]
			if f := strings.Fields(line); len(f) == 3 {
				o.id, o.current, o.tail = f[0], f[1], o.tail[:0]
				o.left, _ = strconv.ParseInt(f[2], 10, 64)
			} else if line != "" { // A newline follows each content.
				return 0, ErrGit
			}
			continue
		}
		size := min(int64(len(p)), o.left)
		window := append(o.tail, p[:size]...)
		p, o.left = p[size:], o.left-size
		if o.hit == "" && slices.ContainsFunc(o.secrets, func(s []byte) bool { return bytes.Contains(window, s) }) {
			o.hit, o.kind = o.id, o.current
		}
		o.tail = append(window[:0], window[max(0, len(window)-o.keep):]...)
	}
	return n, nil
}

func (c call) commits(ctx context.Context, base, head string) ([]CommitInfo, int, error) {
	count, err := c.line(ctx, "rev-list", "--count", base+".."+head, "--")
	if err != nil {
		return nil, 0, err
	}
	total, err := strconv.Atoi(count)
	if err != nil {
		return nil, 0, &Error{Kind: ErrGit}
	}
	var fields []string
	err = c.each(ctx, func(field string) { fields = append(fields, field) },
		"-c", "i18n.logOutputEncoding=utf-8", "log", "-z", "--no-show-signature", "--no-decorate", "--no-color",
		"--max-count="+strconv.Itoa(commitLimit), "--format=%H%x00%an%x00%ae%x00%s", base+".."+head, "--")
	if err != nil {
		return nil, 0, err
	}
	var commits []CommitInfo
	for f := range slices.Chunk(fields, 4) {
		if len(f) == 4 {
			commits = append(commits, CommitInfo{Hash: f[0], Name: scrub(f[1]), Email: scrub(f[2]), Subject: scrub(f[3])})
		}
	}
	return commits, total, nil
}
