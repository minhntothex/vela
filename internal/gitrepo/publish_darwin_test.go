package gitrepo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRaces(t *testing.T) {
	for name, race := range map[string]func(*testing.T, Worktree){
		"a file edited": func(t *testing.T, wt Worktree) { write(t, filepath.Join(wt.Root, "a"), "c\n") },
		"a commit added": func(t *testing.T, wt Worktree) {
			git(t, wt.Root, "commit", "-q", "--allow-empty", "-m", "late")
		},
		"the branch moved": func(t *testing.T, wt Worktree) {
			other := git(t, wt.Root, "commit-tree", "-p", wt.Base, "-m", "elsewhere", wt.Base+"^{tree}")
			git(t, wt.Repository, "update-ref", "refs/heads/"+wt.Branch, other)
		},
		"another branch": func(t *testing.T, wt Worktree) { git(t, wt.Root, "checkout", "-qb", "late") },
		"rewritten": func(t *testing.T, wt Worktree) {
			git(t, wt.Root, "commit", "-q", "--amend", "-m", "rewritten")
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := hermetic(t)
			dir := newRepo(t, root, map[string]string{"a": "a\n"})
			wt := addWorktree(t, root, dir)
			write(t, filepath.Join(wt.Root, "a"), "b\n")
			change := prepare(t, wt)
			race(t, wt)
			before := refsAndIndex(t, wt)
			wantError(t, errorOf(Commit(context.Background(), wt, approval(change), "change", tester, nil)), ErrMoved, "")
			if after := refsAndIndex(t, wt); after != before {
				t.Fatalf("changed:\n%s\n%s", before, after)
			}
		})
	}
}

func refsAndIndex(t *testing.T, wt Worktree) string {
	t.Helper()
	return git(t, wt.Root, "for-each-ref") + git(t, wt.Root, "rev-parse", "HEAD") + git(t, wt.Root, "ls-files", "--stage")
}

func TestCommitInputs(t *testing.T) {
	root := hermetic(t)
	ctx := context.Background()
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	wt := addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a"), "b\n")
	change := prepare(t, wt)
	for _, message := range []string{"", " \n\t", "nul\x00", "\xff"} {
		wantError(t, errorOf(Commit(ctx, wt, approval(change), message, tester, nil)), ErrMessage, "")
	}
	// The last name is one that only Git refuses.
	for _, who := range []Identity{
		{}, {Name: "a"}, {Email: "a@b"}, {Name: "a\nb", Email: "a@b"}, {Name: "a", Email: "<a@b>"}, {Name: "...", Email: "a@b"},
	} {
		wantError(t, errorOf(Commit(ctx, wt, approval(change), "m", who, nil)), ErrIdentity, "")
	}
	if got := git(t, wt.Root, "rev-parse", "HEAD"); got != wt.Base {
		t.Fatalf("HEAD moved to %s", got)
	}
}

func TestIndexBehind(t *testing.T) {
	root := hermetic(t)
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	wt := addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a"), "b\n")
	change := prepare(t, wt)
	write(t, filepath.Join(git(t, wt.Root, "rev-parse", "--absolute-git-dir"), "index.lock"), "")
	commit, err := Commit(context.Background(), wt, approval(change), "change", tester, nil)
	wantError(t, err, ErrIndexBehind, "")
	if got := git(t, wt.Root, "rev-parse", "HEAD"); commit == "" || got != commit {
		t.Fatalf("commit %q, HEAD %q", commit, got)
	}
}

// committed is a worktree with an approved commit and a bare remote.
func committed(t *testing.T) (root string, wt Worktree, commit, remote string) {
	t.Helper()
	root = hermetic(t)
	dir := newRepo(t, root, map[string]string{"a": "a\n"})
	remote = filepath.Join(root, "remote.git")
	git(t, root, "init", "-q", "--bare", remote)
	git(t, dir, "remote", "add", "origin", remote)
	wt = addWorktree(t, root, dir)
	write(t, filepath.Join(wt.Root, "a"), "b\n")
	commit, err := Commit(context.Background(), wt, approval(prepare(t, wt)), "change", tester, nil)
	if err != nil {
		t.Fatal(err)
	}
	return root, wt, commit, remote
}

func TestPushRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("the remote branch moved", func(t *testing.T) {
		_, wt, commit, remote := committed(t)
		other := git(t, wt.Root, "commit-tree", "-p", wt.Base, "-m", "theirs", wt.Base+"^{tree}")
		git(t, wt.Root, "push", "-q", "origin", other+":refs/heads/"+wt.Branch)
		wantError(t, Push(ctx, wt, "origin", remote, commit, wt.Branch), ErrRemoteMoved, "")
		if got := git(t, remote, "rev-parse", "refs/heads/"+wt.Branch); got != other {
			t.Fatalf("remote %q", got)
		}
	})
	t.Run("the address changed", func(t *testing.T) {
		root, wt, commit, remote := committed(t)
		git(t, wt.Root, "remote", "set-url", "origin", filepath.Join(root, "other.git"))
		wantError(t, Push(ctx, wt, "origin", remote, commit, wt.Branch), ErrRemoteChanged, "")
		git(t, wt.Root, "remote", "set-url", "origin", remote)
		git(t, wt.Root, "remote", "set-url", "--add", "--push", "origin", remote)
		git(t, wt.Root, "remote", "set-url", "--add", "--push", "origin", filepath.Join(root, "other.git"))
		if remotes, err := Remotes(ctx, wt.Root); err != nil || !remotes[0].Many {
			t.Fatalf("remotes %+v, %v", remotes, err)
		}
		wantError(t, Push(ctx, wt, "origin", remote, commit, wt.Branch), ErrRemoteChanged, "")
		wantError(t, Push(ctx, wt, "absent", remote, commit, wt.Branch), ErrRemoteChanged, "")
	})
	t.Run("arguments", func(t *testing.T) {
		_, wt, commit, remote := committed(t)
		wantError(t, Push(ctx, wt, "--mirror", remote, commit, wt.Branch), ErrArgument, "")
		wantError(t, Push(ctx, wt, "origin", remote, "HEAD", wt.Branch), ErrArgument, "")
		wantError(t, Push(ctx, wt, "origin", remote, commit, "main"), ErrArgument, "")
	})
	t.Run("not a repository", func(t *testing.T) {
		_, wt, commit, remote := committed(t)
		if err := os.RemoveAll(remote); err != nil {
			t.Fatal(err)
		}
		wantError(t, Push(ctx, wt, "origin", remote, commit, wt.Branch), ErrUnreachable, "")
	})
	t.Run("the server refuses", func(t *testing.T) {
		_, wt, commit, remote := committed(t)
		script(t, filepath.Join(remote, "hooks", "pre-receive"), "echo not-allowed-here >&2; exit 1")
		err := Push(ctx, wt, "origin", remote, commit, wt.Branch)
		wantError(t, err, ErrPush, "")
		if !strings.Contains(err.Error(), "not-allowed-here") {
			t.Fatalf("error %q", err)
		}
	})
}

func TestPushNeverPromptsOrShowsCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	for _, variable := range []string{"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"} {
		t.Setenv(variable, "")
	}
	host := strings.TrimPrefix(server.URL, "http://")
	for name, test := range map[string]struct {
		url, shown string
		want       error
	}{
		"sign-in":     {server.URL + "/x.git", server.URL + "/x.git", ErrSignIn},
		"rejected":    {"http://someone:hunter2@" + host + "/x.git", server.URL + "/x.git", ErrSignIn},
		"unreachable": {"http://someone:hunter2@127.0.0.1:1/x.git", "http://127.0.0.1:1/x.git", ErrUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			root, wt, commit, _ := committed(t)
			marker := filepath.Join(root, "asked")
			trap := filepath.Join(root, "askpass")
			script(t, trap, "echo asked >> "+marker+"; echo wrong")
			t.Setenv("GIT_ASKPASS", trap)
			t.Setenv("SSH_ASKPASS", trap)
			git(t, wt.Root, "config", "--global", "core.askPass", trap)
			git(t, wt.Root, "config", "remote.origin.url", test.url)
			if name == "sign-in" { // The trap works when Git runs as usual.
				plain(wt.Root, "ls-remote", "origin")
				if _, err := os.Stat(marker); err != nil {
					t.Fatal("control: askpass did not run")
				}
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
			}
			remotes, err := Remotes(context.Background(), wt.Root)
			if err != nil || remotes[0].URL != test.shown {
				t.Fatalf("remotes %+v, %v", remotes, err)
			}
			err = Push(context.Background(), wt, "origin", test.shown, commit, wt.Branch)
			wantError(t, err, test.want, "")
			if text := fmt.Sprintf("%v %+v", err, err); strings.Contains(text, "hunter2") || strings.Contains(text, "someone") {
				t.Fatalf("credentials shown: %q", text)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Fatal("askpass ran")
			}
		})
	}
}
