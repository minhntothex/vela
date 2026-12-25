package gitrepo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOddFilesAndNames(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{
		"edit me.txt": "old\n", "gone.txt": "gone\n", "from.txt": "one\ntwo\nthree\nfour\n", "folder": "was a file\n",
		"run.sh": "#!/bin/sh\n", "data.bin": "\x00\x01",
	})
	wt := addWorktree(t, root, dir)
	at := func(name string) string { return filepath.Join(wt.Root, name) }
	for name, content := range map[string]string{
		"edit me.txt": "new\n", "line\nbreak": "1\n", "-dash": "2\n", ":colon": "3\n", "tệp tiếng Việt.txt": "4\n", "empty": "",
		"data.bin": "\x00\x01\x02",
	} {
		write(t, at(name), content)
	}
	for _, err := range []error{
		os.Remove(at("gone.txt")),
		os.Rename(at("from.txt"), at("to.txt")),
		os.Remove(at("folder")),
		os.Chmod(at("run.sh"), 0o755),
		os.Symlink("to.txt", at("link")),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	write(t, at("folder/inside"), "now a folder\n")

	change := prepare(t, wt)
	got := map[string]File{}
	for _, f := range change.Files {
		got[f.Path] = f
		if _, err := Diff(ctx, wt, change.Base, change.Tree, f.Path); err != nil {
			t.Errorf("diff %q: %v", f.Path, err)
		}
	}
	for path, kind := range map[string]string{
		"edit me.txt": "modified", "line\nbreak": "added", "-dash": "added", ":colon": "added", "tệp tiếng Việt.txt": "added",
		"empty": "added", "gone.txt": "deleted", "to.txt": "renamed", "folder": "deleted", "folder/inside": "added",
		"run.sh": "modified", "link": "added", "data.bin": "modified",
	} {
		if got[path].Kind != kind {
			t.Errorf("%q is %q, want %q", path, got[path].Kind, kind)
		}
	}
	if len(got) != 13 || change.FilesTotal != 13 {
		t.Errorf("files %d of %d", len(got), change.FilesTotal)
	}
	if f := got["to.txt"]; f.OldPath != "from.txt" || f.Added != 0 || f.Removed != 0 {
		t.Errorf("rename %+v", f)
	}
	if f := got["run.sh"]; f.OldMode != "100644" || f.NewMode != "100755" {
		t.Errorf("mode %+v", f)
	}
	if f := got["link"]; f.NewMode != symlink {
		t.Errorf("link %+v", f)
	}
	if f := got["data.bin"]; !f.Binary || f.OldSize != 2 || f.NewSize != 3 {
		t.Errorf("binary %+v", f)
	}
	binary, err := Diff(ctx, wt, change.Base, change.Tree, "data.bin")
	if err != nil || !binary.Binary || len(binary.Hunks) != 0 {
		t.Errorf("binary diff %+v, %v", binary, err)
	}
	if _, err := Commit(ctx, wt, approval(change), "odd files", tester, nil); err != nil {
		t.Fatal(err)
	}
	if status := git(t, wt.Root, "status", "--porcelain"); status != "" {
		t.Errorf("status %q", status)
	}
}

func TestDiffLines(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	long := strings.Repeat("x", diffLimit+10)
	dir := newRepo(t, root, map[string]string{
		"old-open": "a\nb", "new-open": "a\nb\n", "both-open": "a\nb", "whole": "a\nb", "minified": "{}\n", "big": "",
		"far": strings.Repeat("same\n", 20) + "end\n",
	})
	wt := addWorktree(t, root, dir)
	at := func(name string) string { return filepath.Join(wt.Root, name) }
	write(t, at("old-open"), "a\nb\n")
	write(t, at("new-open"), "a\nb")
	write(t, at("both-open"), "a\nc")
	if err := os.Remove(at("whole")); err != nil {
		t.Fatal(err)
	}
	write(t, at("minified"), long+"\n")
	write(t, at("added-long"), long)
	write(t, at("big"), strings.Repeat("0123456789012345678901234567890\n", 10000))
	write(t, at("far"), "first\n"+strings.Repeat("same\n", 20)+"last\n")
	change := prepare(t, wt)
	diff := func(path string) FileDiff {
		t.Helper()
		out, err := Diff(ctx, wt, change.Base, change.Tree, path)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	flat := func(path string) string {
		var out strings.Builder
		for _, h := range diff(path).Hunks {
			fmt.Fprintf(&out, "@%d,%d", h.OldStart, h.NewStart)
			for _, b := range h.Blocks {
				fmt.Fprintf(&out, " %s%q", b.Op, b.Lines)
			}
		}
		return out.String()
	}
	for path, want := range map[string]string{
		"old-open":  `@1,1 same["a\n"] removed["b"] added["b\n"]`,
		"new-open":  `@1,1 same["a\n"] removed["b\n"] added["b"]`,
		"both-open": `@1,1 same["a\n"] removed["b"] added["c"]`,
		"whole":     `@1,0 removed["a\n" "b"]`,
		"far": `@1,1 added["first\n"] same["same\n" "same\n" "same\n"]` +
			`@18,19 same["same\n" "same\n" "same\n"] removed["end\n"] added["last\n"]`,
	} {
		if got := flat(path); got != want {
			t.Errorf("%s:\n got %s\nwant %s", path, got, want)
		}
	}
	if d := diff("added-long"); d.Hidden != 1 || len(d.Hunks) != 0 {
		t.Errorf("added long line: %d hidden, %d hunks", d.Hidden, len(d.Hunks))
	}
	if data, err := json.Marshal(diff("minified")); err != nil || strings.Contains(string(data), "null") || diff("minified").Hidden != 1 {
		t.Errorf("long line: %.200s, %v", data, err)
	}
	big := diff("big")
	shown := 0
	for _, h := range big.Hunks {
		for _, b := range h.Blocks {
			shown += len(b.Lines)
		}
	}
	if shown != diffLimit/32 || shown+big.Hidden != 10000 {
		t.Errorf("shown %d, hidden %d", shown, big.Hidden)
	}
}

func TestUserSettingsDoNotChangeTheDiff(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"a.txt": "one\n\ntwo\n"})
	wt := addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a.txt"), "one\n\nthree\n")
	change := prepare(t, wt)
	want, err := Diff(context.Background(), wt, change.Base, change.Tree, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "ran")
	trap := filepath.Join(root, "trap.sh")
	script(t, trap, "echo diff >> "+marker)
	for key, value := range map[string]string{
		"diff.external": trap, "diff.noprefix": "true", "diff.mnemonicPrefix": "true", "diff.algorithm": "patience",
		"diff.suppressBlankEmpty": "true", "color.ui": "always", "diff.context": "0", "diff.interHunkContext": "9",
	} {
		git(t, dir, "config", "--global", key, value)
	}
	got, err := Diff(context.Background(), wt, change.Base, change.Tree, "a.txt")
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("diff %+v, %v; want %+v", got, err, want)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the external diff ran")
	}
}

func TestPrepareRefuses(t *testing.T) {
	nested := func(t *testing.T, wt Worktree, committed bool) {
		inner := filepath.Join(wt.Root, "vendor", "lib")
		write(t, filepath.Join(inner, "x"), "x\n")
		git(t, inner, "init", "-q")
		if committed {
			git(t, inner, "add", "x")
			git(t, inner, "commit", "-qm", "inner")
		}
	}
	for name, test := range map[string]struct {
		change func(*testing.T, Worktree)
		want   error
		path   string
	}{
		"nested repository":       {func(t *testing.T, wt Worktree) { nested(t, wt, true) }, ErrNested, "vendor/lib"},
		"nested without a commit": {func(t *testing.T, wt Worktree) { nested(t, wt, false) }, ErrNested, "vendor/lib"},
		"detached":                {func(t *testing.T, wt Worktree) { git(t, wt.Root, "checkout", "-q", "--detach") }, ErrDetached, ""},
		"other branch":            {func(t *testing.T, wt Worktree) { git(t, wt.Root, "checkout", "-qb", "other") }, ErrOtherBranch, ""},
		"amended base": {func(t *testing.T, wt Worktree) {
			git(t, wt.Root, "commit", "-q", "--amend", "-m", "rewritten")
		}, ErrRewritten, ""},
		"merge": {func(t *testing.T, wt Worktree) {
			write(t, filepath.Join(git(t, wt.Root, "rev-parse", "--absolute-git-dir"), "MERGE_HEAD"), wt.Base+"\n")
		}, ErrBusy, ""},
		"sparse checkout": {func(t *testing.T, wt Worktree) { git(t, wt.Root, "sparse-checkout", "set", "keep") }, ErrSparse, ""},
		"unreadable file": {func(t *testing.T, wt Worktree) {
			write(t, filepath.Join(wt.Root, "locked"), "x\n")
			if err := os.Chmod(filepath.Join(wt.Root, "locked"), 0); err != nil {
				t.Fatal(err)
			}
		}, ErrUnreadable, "locked"},
		// Git only warns about such a folder and succeeds, after any number of
		// other warnings.
		"unreadable folder": {func(t *testing.T, wt Worktree) {
			git(t, wt.Root, "config", "core.autocrlf", "input")
			for i := range 1500 {
				write(t, filepath.Join(wt.Root, fmt.Sprintf("a-crlf-file-with-a-long-name-%04d", i)), "x\r\n")
			}
			locked := filepath.Join(wt.Root, "z-locked")
			write(t, filepath.Join(locked, "x"), "x\n")
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(locked, 0o755) })
		}, ErrUnreadable, "z-locked"},
		"unreadable file with a quote": {func(t *testing.T, wt Worktree) {
			write(t, filepath.Join(wt.Root, "John's file"), "x\n")
			if err := os.Chmod(filepath.Join(wt.Root, "John's file"), 0); err != nil {
				t.Fatal(err)
			}
		}, ErrUnreadable, "John's file"},
		"unreadable folder with a quote": {func(t *testing.T, wt Worktree) { lock(t, filepath.Join(wt.Root, "John's")) }, ErrUnreadable, "John's"},
		// The name splits Git's message, so there is no path to show.
		"unreadable folder with a line break": {func(t *testing.T, wt Worktree) { lock(t, filepath.Join(wt.Root, "two\nlines")) }, ErrUnreadable, ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := hermetic(t)
			dir := newRepo(t, root, map[string]string{"keep/a": "a\n", "drop/b": "b\n"})
			wt := addWorktree(t, root, dir)
			test.change(t, wt)
			wantError(t, errorOf(Prepare(context.Background(), wt, nil)), test.want, test.path)
		})
	}
}

// lock makes a folder with a file that cannot be opened.
func lock(t *testing.T, folder string) {
	t.Helper()
	write(t, filepath.Join(folder, "x"), "x\n")
	if err := os.Chmod(folder, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o755) })
}

func TestSubmodule(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	library := newRepo(t, filepath.Join(root, "library"), map[string]string{"x": "x\n"})
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	git(t, dir, "submodule", "--quiet", "add", library, "lib")
	git(t, dir, "commit", "-qm", "submodule")
	repo, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if missing, err := Lacks(ctx, repo); err != nil || !slices.Equal(missing.Submodules.Paths, []string{"lib"}) {
		t.Fatalf("missing %+v, %v", missing, err)
	}
	// The folder of a submodule is its own repository.
	inner, err := Open(ctx, filepath.Join(dir, "lib"))
	if err != nil || inner.Root != filepath.Join(dir, "lib") {
		t.Fatalf("submodule %+v, %v", inner, err)
	}
	innerWorktree, err := Add(ctx, inner, filepath.Join(root, "data", "inner"), "vela/inner", inner.Head)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Check(ctx, innerWorktree); err != nil {
		t.Fatal(err)
	}

	wt := addWorktree(t, root, dir)
	if change := prepare(t, wt); !change.Unchanged {
		t.Fatalf("an absent submodule is a change: %+v", change)
	}
	git(t, wt.Root, "submodule", "--quiet", "update", "--init")
	git(t, filepath.Join(wt.Root, "lib"), "commit", "-q", "--allow-empty", "-m", "moved")
	wantError(t, errorOf(Prepare(ctx, wt, nil)), ErrNested, "lib")

	// A worktree with a checked out submodule can still be removed.
	git(t, filepath.Join(wt.Root, "lib"), "checkout", "-q", "HEAD~1")
	losses, err := AtRisk(ctx, wt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(ctx, wt, losses); err != nil {
		t.Fatal(err)
	}
}

func TestCommitsOfSteps(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	wt := addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a"), "committed\n")
	git(t, wt.Root, "commit", "-qam", "first")
	git(t, wt.Root, "commit", "-q", "--allow-empty", "--allow-empty-message", "-m", "")
	git(t, wt.Root, "commit", "-q", "--allow-empty", "-m", "see https://user:token@example.com/x")
	write(t, filepath.Join(wt.Root, "b"), "not committed\n")
	change := prepare(t, wt)
	var subjects []string
	for _, c := range change.Commits {
		if c.Name != "Fixture" || c.Email != "fixture@example.com" || !objectID(c.Hash) {
			t.Fatalf("commit %+v", c)
		}
		subjects = append(subjects, c.Subject)
	}
	if want := []string{"see https://example.com/x", "", "first"}; !slices.Equal(subjects, want) || change.CommitsTotal != 3 {
		t.Fatalf("subjects %q of %d", subjects, change.CommitsTotal)
	}
	if change.FilesTotal != 2 || change.Parent != change.Commits[0].Hash || change.Base == change.Parent {
		t.Fatalf("change %+v", change)
	}
	// Committing what a step already committed in full leaves nothing to do.
	commit, err := Commit(context.Background(), wt, approval(change), "rest", tester, nil)
	if err != nil {
		t.Fatal(err)
	}
	after := prepare(t, wt)
	if !after.Unchanged || after.Parent != commit || after.FilesTotal != 2 {
		t.Fatalf("after %+v", after)
	}
	wantError(t, errorOf(Commit(context.Background(), wt, approval(after), "again", tester, nil)), ErrNothing, "")
}

func TestSecrets(t *testing.T) {
	const secret = "s3cret-value-0123456789"
	put := func(name, content string) func(*testing.T, Worktree) {
		return func(t *testing.T, wt Worktree) { write(t, filepath.Join(wt.Root, name), content) }
	}
	for name, test := range map[string]struct {
		change func(*testing.T, Worktree)
		path   string // Empty when the change is accepted.
	}{
		"new file":             {put("config", "token="+secret+"\n"), "config"},
		"far into a file":      {put("large", strings.Repeat("y", 1<<20)+secret), "large"},
		"in a path":            {put("dir/"+secret, "x\n"), "dir/[REDACTED]"},
		"copied within a line": {put("copy", "before "+secret+" after\n"), "copy"},
		"already in the base":  {func(t *testing.T, wt Worktree) {}, ""},
		"base file renamed": {func(t *testing.T, wt Worktree) {
			git(t, wt.Root, "mv", "known", "renamed")
		}, ""},
		"base file removed": {func(t *testing.T, wt Worktree) { git(t, wt.Root, "rm", "-q", "known") }, ""},
		"committed, then undone": {func(t *testing.T, wt Worktree) {
			write(t, filepath.Join(wt.Root, "leak"), secret)
			git(t, wt.Root, "add", "leak")
			git(t, wt.Root, "commit", "-qm", "leak")
			git(t, wt.Root, "rm", "-q", "leak")
			git(t, wt.Root, "commit", "-qm", "undo")
		}, "leak"},
		"in a commit message": {func(t *testing.T, wt Worktree) {
			git(t, wt.Root, "commit", "-q", "--allow-empty", "-m", "key "+secret)
		}, "commit "},
	} {
		t.Run(name, func(t *testing.T) {
			root := hermetic(t)
			dir := newRepo(t, root, map[string]string{"known": secret + "\n"})
			wt := addWorktree(t, root, dir)
			test.change(t, wt)
			_, err := Prepare(context.Background(), wt, []string{"", secret})
			if test.path == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantError(t, err, ErrSecret, "")
			if strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), test.path) {
				t.Fatalf("error %q", err)
			}
		})
	}
}

func TestSecretInTheCommitMessage(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	wt := addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a"), "b\n")
	change := prepare(t, wt)
	err := errorOf(Commit(context.Background(), wt, approval(change), "key hunter2", tester, []string{"hunter2"}))
	wantError(t, err, ErrSecret, "")
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error %q", err)
	}
}

// The value is found wherever the chunks of the stream are cut, and never made
// of the ends of two objects.
func TestObjectStream(t *testing.T) {
	const secret = "abcdef"
	stream := func(contents ...string) string {
		var out strings.Builder
		for i, content := range contents {
			fmt.Fprintf(&out, "%040d blob %d\n%s\n", i+1, len(content), content)
		}
		return out.String()
	}
	search := func(t *testing.T, chunks ...string) string {
		o := &objects{secrets: [][]byte{[]byte(secret)}, keep: len(secret) - 1}
		for _, chunk := range chunks {
			if n, err := o.Write([]byte(chunk)); err != nil || n != len(chunk) {
				t.Fatalf("write %d, %v", n, err)
			}
		}
		return o.hit
	}
	for name, test := range map[string]struct {
		stream string
		hit    int
	}{
		"inside":         {stream("", "xx"+secret+"yy", "z"), 2},
		"whole":          {stream(secret), 1},
		"split in two":   {stream("xxabc", "defyy"), 0},
		"absent":         {stream("abcde", "", "bcdef"), 0},
		"after a header": {stream("abc\ndef\n", "\n"+secret), 2},
	} {
		want := ""
		if test.hit > 0 {
			want = fmt.Sprintf("%040d", test.hit)
		}
		if got := search(t, strings.Split(test.stream, "")...); got != want {
			t.Errorf("%s, byte by byte: %q", name, got)
		}
		for i := range test.stream {
			if got := search(t, test.stream[:i], test.stream[i:]); got != want {
				t.Fatalf("%s, cut at %d: %q", name, i, got)
			}
		}
	}
}
