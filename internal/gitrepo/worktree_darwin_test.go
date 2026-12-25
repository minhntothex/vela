package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/workspace"
)

func TestOpen(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	open := func(folder string, want error) Repository {
		t.Helper()
		repo, err := Open(ctx, folder)
		if want != nil {
			wantError(t, err, want, "")
		} else if err != nil {
			t.Fatal(err)
		}
		return repo
	}
	open(root, ErrNotRepository)
	open(filepath.Join(root, "absent"), ErrNotRepository)

	empty := filepath.Join(root, "empty")
	git(t, root, "init", "-q", empty)
	open(empty, ErrNoCommit)
	bare := filepath.Join(root, "bare.git")
	git(t, root, "init", "-q", "--bare", bare)
	open(bare, ErrBare)

	dir := newRepo(t, root, map[string]string{"sub/deep/a": "a\n"})
	open(filepath.Join(dir, ".git"), ErrNotRepository)
	head := git(t, dir, "rev-parse", "HEAD")
	want := Repository{Root: dir, Prefix: "sub/deep", CommonDir: filepath.Join(dir, ".git"), Head: head, Branch: "main"}
	if got := open(filepath.Join(dir, "sub", "deep"), nil); got != want {
		t.Fatalf("%+v, want %+v", got, want)
	}

	linked := filepath.Join(root, "linked")
	git(t, dir, "worktree", "add", "-q", "--detach", linked)
	want = Repository{Root: linked, CommonDir: filepath.Join(dir, ".git"), Head: head}
	if got := open(linked, nil); got != want {
		t.Fatalf("%+v, want %+v", got, want)
	}

	git(t, dir, "bisect", "start")
	open(dir, ErrBusy)
}

// The workspace fingerprint must work where .git is a file.
func TestWorkspaceFingerprint(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{"sub/a": "a\n"})
	wt := addWorktree(t, root, dir)
	for _, folder := range []string{wt.Root, filepath.Join(wt.Root, "sub")} {
		baseline, err := workspace.Capture(ctx, folder)
		if err != nil {
			t.Fatal(err)
		}
		if err := workspace.Verify(ctx, folder, baseline); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(folder, "new"), "x\n")
		if err := workspace.Verify(ctx, folder, baseline); err == nil {
			t.Fatalf("%s: a new file was not noticed", folder)
		}
		if err := os.Remove(filepath.Join(folder, "new")); err != nil {
			t.Fatal(err)
		}
		if err := workspace.Verify(ctx, folder, baseline); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAddRefuses(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "data", "one")
	git(t, dir, "branch", "vela/taken")
	wantError(t, errorOf(Add(ctx, repo, folder, "vela/taken", repo.Head)), ErrExists, "")
	if _, err := os.Lstat(filepath.Dir(folder)); !os.IsNotExist(err) {
		t.Fatalf("folders stayed: %v", err)
	}
	write(t, filepath.Join(folder, "mine"), "x\n")
	wantError(t, errorOf(Add(ctx, repo, folder, "vela/new", repo.Head)), ErrExists, "")
	if read(t, filepath.Join(folder, "mine")) != "x\n" {
		t.Fatal("the folder was touched")
	}
	for _, bad := range []struct{ folder, branch, commit string }{
		{"relative", "vela/new", repo.Head},
		{filepath.Join(root, "two"), "-d", repo.Head},
		{filepath.Join(root, "two"), "a..b", repo.Head},
		{filepath.Join(root, "two"), "vela/new", "HEAD"},
	} {
		wantError(t, errorOf(Add(ctx, repo, bad.folder, bad.branch, bad.commit)), ErrArgument, "")
	}
	// A failure after the branch was made takes the branch back.
	wantError(t, errorOf(Add(ctx, repo, filepath.Join(root, "two"), "vela/new", strings.Repeat("1", 40))), ErrGit, "")
	if branches := git(t, dir, "branch", "--list", "vela/new"); branches != "" {
		t.Fatalf("branch stayed: %q", branches)
	}

	wt, err := Add(ctx, repo, filepath.Join(root, "fresh", "three"), "vela/three", repo.Head)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "fresh"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("parent %v, %v", info.Mode(), err)
	}
	if upstream := git(t, wt.Root, "for-each-ref", "--format=%(upstream)", "refs/heads/vela/three"); upstream != "" {
		t.Fatalf("tracks %q", upstream)
	}
}

func TestCheckGone(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	wt := addWorktree(t, root, dir)
	git(t, wt.Root, "checkout", "-qb", "elsewhere")
	if state, err := Check(context.Background(), wt); err != nil || state.OnBranch || state.Branch != "elsewhere" {
		t.Fatalf("state %+v, %v", state, err)
	}
	if err := os.RemoveAll(wt.Root); err != nil {
		t.Fatal(err)
	}
	wantError(t, errorOf(Check(context.Background(), wt)), ErrGone, "")
	// Another repository in the same place is not the worktree.
	git(t, root, "init", "-q", wt.Root)
	wantError(t, errorOf(Check(context.Background(), wt)), ErrGone, "")
	if err := os.RemoveAll(wt.Root); err != nil {
		t.Fatal(err)
	}
	other := newRepo(t, filepath.Join(root, "other"), map[string]string{"a": "a\n"})
	git(t, other, "worktree", "add", "-q", "--detach", wt.Root)
	wantError(t, errorOf(Check(context.Background(), wt)), ErrGone, "")
}

func TestUndoKeepsWhatWasTouched(t *testing.T) {
	for name, touch := range map[string]func(*testing.T, Worktree){
		"changed":   func(t *testing.T, wt Worktree) { write(t, filepath.Join(wt.Root, "a"), "b\n") },
		"untracked": func(t *testing.T, wt Worktree) { write(t, filepath.Join(wt.Root, "new"), "x\n") },
		"ignored":   func(t *testing.T, wt Worktree) { write(t, filepath.Join(wt.Root, "x.log"), "x\n") },
		"committed": func(t *testing.T, wt Worktree) { git(t, wt.Root, "commit", "-q", "--allow-empty", "-m", "c") },
		"switched":  func(t *testing.T, wt Worktree) { git(t, wt.Root, "checkout", "-qb", "other") },
	} {
		t.Run(name, func(t *testing.T) {
			root := hermetic(t)
			dir := newRepo(t, root, map[string]string{"a": "a\n", ".gitignore": "*.log\n"})
			wt := addWorktree(t, root, dir)
			touch(t, wt)
			before := snapshot(t, wt.Root)
			wantError(t, Undo(context.Background(), wt), ErrNotFresh, "")
			if after := snapshot(t, wt.Root); len(after) != len(before) {
				t.Fatalf("files %v", after)
			}
			git(t, dir, "rev-parse", "--verify", "refs/heads/"+wt.Branch)
		})
	}
}

func TestRemove(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{"a": "a\n", ".gitignore": "*.log\n"})
	wt := addWorktree(t, root, dir)
	losses := func() Losses {
		t.Helper()
		out, err := AtRisk(ctx, wt)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	seen := losses()
	for _, later := range []func(){
		func() { write(t, filepath.Join(wt.Root, "new"), "x\n") },
		func() { write(t, filepath.Join(wt.Root, "x.log"), "x\n") },
		func() { git(t, wt.Root, "commit", "-q", "--allow-empty", "-m", "c") },
	} {
		later()
		_, err := Remove(ctx, wt, seen)
		wantError(t, err, ErrLossesChanged, "")
		seen = losses()
	}
	if seen.Changes != 1 || seen.Ignored.Total != 1 || seen.Commits != 1 {
		t.Fatalf("losses %+v", seen)
	}
	kept, err := Remove(ctx, wt, seen)
	if err != nil || !kept {
		t.Fatalf("kept %v, %v", kept, err)
	}
	if _, err := os.Lstat(wt.Root); !os.IsNotExist(err) {
		t.Fatalf("folder stayed: %v", err)
	}
	git(t, dir, "rev-parse", "--verify", "refs/heads/"+wt.Branch)

	// Without a commit of its own the branch goes too, and uncommitted work
	// that the user saw is deleted.
	git(t, dir, "branch", "-qD", wt.Branch)
	wt = addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a"), "b\n")
	if kept, err := Remove(ctx, wt, losses()); err != nil || kept {
		t.Fatalf("kept %v, %v", kept, err)
	}
	if branches := git(t, dir, "branch", "--list", "vela/*"); branches != "" {
		t.Fatalf("branch stayed: %q", branches)
	}
}

func TestIdentity(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	identity := func() (Identity, bool) {
		t.Helper()
		who, ok, err := IdentityIn(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		return who, ok
	}
	// Neither a guess nor the environment counts.
	t.Setenv("GIT_AUTHOR_NAME", "Environment")
	t.Setenv("GIT_AUTHOR_EMAIL", "environment@example.com")
	t.Setenv("EMAIL", "environment@example.com")
	if who, ok := identity(); ok {
		t.Fatalf("found %+v", who)
	}
	git(t, dir, "config", "--global", "user.name", "Nguyễn Văn A")
	if who, ok := identity(); ok {
		t.Fatalf("found %+v", who)
	}
	git(t, dir, "config", "user.email", "a@example.com")
	if who, ok := identity(); !ok || who != (Identity{"Nguyễn Văn A", "a@example.com"}) {
		t.Fatalf("found %+v, %v", who, ok)
	}
}

func TestStoredValuesAreNotOptions(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	wt := addWorktree(t, root, dir)
	base, branch := wt, wt
	base.Base, branch.Branch = "--all", "--all"
	for _, bad := range []Worktree{base, branch} {
		wantError(t, errorOf(Check(context.Background(), bad)), ErrArgument, "")
	}
}

func TestScrub(t *testing.T) {
	for text, want := range map[string]string{
		"https://u:p@host/x":                "https://host/x",
		"'https://u:pa'ss\"@w@host/x' done": "'https://host/x' done",
		"ssh://git@host:22/x":               "ssh://host:22/x",
		"https://host/a@b":                  "https://host/a@b",
		"git@host:org/repo":                 "git@host:org/repo",
		"see https://host and mail@host":    "see https://host and mail@host",
	} {
		if got := scrub(text); got != want {
			t.Errorf("%q gives %q, want %q", text, got, want)
		}
	}
}

func TestBranchName(t *testing.T) {
	const run = "01JF-8ab4c2d9e"
	for workflow, want := range map[string]string{
		"Fix bug":                "vela/fix-bug-01jf8ab4",
		"Sửa lỗi Đăng nhập":      "vela/sua-loi-dang-nhap-01jf8ab4",
		"Sửa lỗi":                "vela/sua-loi-01jf8ab4", // Combining marks.
		"--a..b.lock@{~^:?*[\\ ": "vela/a-b-lock-01jf8ab4",
		"🚀 ///":                  "vela/run-01jf8ab4",
		"":                       "vela/run-01jf8ab4",
	} {
		if got := BranchName(workflow, run); got != want {
			t.Errorf("%q gives %q, want %q", workflow, got, want)
		}
	}
	long := BranchName(strings.Repeat("long name ", 30), "")
	if len(long) > 60 || strings.Contains(long, "--") {
		t.Errorf("long: %q", long)
	}
	root := hermetic(t)
	for _, name := range []string{long, BranchName("-.lock", ".."), BranchName("a b", run)} {
		git(t, root, "check-ref-format", "refs/heads/"+name)
	}
}

func TestOpenSparseAndHasDirFile(t *testing.T) {
	ctx := context.Background()
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"sub/keep.txt": "ok\n", "plain.txt": "p\n"})
	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		dir  string
		want bool
	}{
		{"", true},
		{".", true},
		{"sub", true},
		{"plain.txt", false},
		{"missing", false},
	} {
		got, err := HasDir(ctx, repo, repo.Head, tc.dir)
		if err != nil || got != tc.want {
			t.Fatalf("HasDir(%q) = %t, %v; want %t", tc.dir, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		file string
		want bool
	}{
		{"sub/keep.txt", true},
		{"plain.txt", true},
		{"sub", false},
		{"missing.txt", false},
	} {
		got, err := HasFile(ctx, repo, repo.Head, tc.file)
		if err != nil || got != tc.want {
			t.Fatalf("HasFile(%q) = %t, %v; want %t", tc.file, got, err, tc.want)
		}
	}
	git(t, dir, "sparse-checkout", "set", "sub")
	wantError(t, errorOf(Open(ctx, dir)), ErrSparse, "")
}

func TestAtRiskAndRemoveSubmodulesAndDetachedCommits(t *testing.T) {
	ctx := context.Background()
	root := hermetic(t)
	subSrc := newRepo(t, filepath.Join(root, "subsrc"), map[string]string{"s.txt": "v1\n"})
	otherSrc := newRepo(t, filepath.Join(root, "othersrc"), map[string]string{"o.txt": "v1\n"})
	dir := newRepo(t, root, map[string]string{"a.txt": "a\n"})
	git(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", subSrc, "libs/checked")
	git(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", otherSrc, "libs/uninit")
	git(t, dir, "commit", "-qm", "add submodules")

	wt := addWorktree(t, root, dir)
	// Initialize only libs/checked in the worktree; leave libs/uninit not checked out.
	git(t, wt.Root, "-c", "protocol.file.allow=always", "submodule", "update", "--init", "-q", "libs/checked")

	losses, err := AtRisk(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	if losses.Submodules.Total != 1 || len(losses.Submodules.Paths) != 1 || losses.Submodules.Paths[0] != "libs/checked" {
		t.Fatalf("submodules = %+v", losses.Submodules)
	}
	if losses.BranchStays || losses.DetachedCommits != 0 {
		t.Fatalf("losses = %+v", losses)
	}

	// Making a commit inside the checked-out submodule changes the digest and refuses Remove.
	subDir := filepath.Join(wt.Root, "libs", "checked")
	write(t, filepath.Join(subDir, "s.txt"), "v2\n")
	git(t, subDir, "add", "s.txt")
	git(t, subDir, "commit", "-qm", "sub commit")

	if _, err := Remove(ctx, wt, losses); err == nil {
		t.Fatal("Remove after submodule commit succeeded, want ErrLossesChanged")
	} else {
		wantError(t, err, ErrLossesChanged, "")
	}
	if _, err := os.Stat(filepath.Join(subDir, "s.txt")); err != nil {
		t.Fatalf("submodule file disappeared after refused Remove: %v", err)
	}

	// Detached HEAD commit not on the branch is reported in DetachedCommits.
	git(t, wt.Root, "checkout", "-q", "--detach", "HEAD")
	git(t, wt.Root, "commit", "-q", "--allow-empty", "-m", "detached work")
	losses2, err := AtRisk(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	if losses2.DetachedCommits != 1 || losses2.BranchStays {
		t.Fatalf("detached losses = %+v", losses2)
	}
	if losses2.Commits != 0 {
		t.Fatalf("a detached commit counts as kept with the branch: %+v", losses2)
	}
	git(t, wt.Root, "branch", "keep")
	if held, err := AtRisk(ctx, wt); err != nil || held.DetachedCommits != 0 {
		t.Fatalf("a commit on another branch counts as lost: %+v, %v", held, err)
	}
	git(t, wt.Root, "branch", "-q", "-D", "keep")

	// Fresh Remove with updated losses removes the worktree and its unused branch.
	kept, err := Remove(ctx, wt, losses2)
	if err != nil || kept {
		t.Fatalf("Remove = kept=%t err=%v", kept, err)
	}
	if _, err := os.Lstat(wt.Root); !os.IsNotExist(err) {
		t.Fatalf("worktree stayed: %v", err)
	}
}
