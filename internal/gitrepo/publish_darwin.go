package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidIdentity reports whether who can be passed to Git as a commit identity.
func ValidIdentity(who Identity) bool {
	for _, part := range []string{who.Name, who.Email} {
		if strings.TrimSpace(part) == "" || !utf8.ValidString(part) || strings.ContainsAny(part, "<>") || strings.IndexFunc(part, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

// Approval is what the user approved of a Change.
type Approval struct{ Base, Parent, Branch, Tree string }

// Commit makes a commit of exactly the approved tree on the approved parent,
// with who as author and committer, and moves the branch to it. With
// ErrIndexBehind the commit stands and is returned.
func Commit(ctx context.Context, wt Worktree, approved Approval, message string, who Identity, secrets []string) (string, error) {
	if strings.TrimSpace(message) == "" || strings.ContainsRune(message, 0) || !utf8.ValidString(message) {
		return "", &Error{Kind: ErrMessage}
	}
	if !ValidIdentity(who) {
		return "", &Error{Kind: ErrIdentity}
	}
	// What the user types is pushed with the files.
	for _, secret := range secrets {
		if secret != "" && strings.Contains(message+"\x00"+who.Name+"\x00"+who.Email, secret) {
			return "", &Error{Kind: ErrSecret, Path: "the commit message or identity"}
		}
	}
	change, err := Prepare(ctx, wt, secrets)
	if err != nil {
		if errors.Is(err, ErrDetached) || errors.Is(err, ErrOtherBranch) || errors.Is(err, ErrRewritten) {
			return "", fmt.Errorf("%w: %w", ErrMoved, err)
		}
		return "", err
	}
	if (Approval{change.Base, change.Parent, change.Branch, change.Tree}) != approved {
		return "", &Error{Kind: ErrMoved}
	}
	if change.Unchanged {
		return "", &Error{Kind: ErrNothing}
	}

	c := call{dir: wt.Root, secrets: secrets}
	write := c
	write.stdin = strings.NewReader(message)
	write.env = []string{
		"GIT_AUTHOR_NAME=" + who.Name, "GIT_AUTHOR_EMAIL=" + who.Email,
		"GIT_COMMITTER_NAME=" + who.Name, "GIT_COMMITTER_EMAIL=" + who.Email,
	}
	commit, err := write.line(ctx, "-c", "i18n.commitEncoding=utf-8", "commit-tree", "--no-gpg-sign", "-p", approved.Parent, "-F", "-", approved.Tree)
	if err != nil {
		if strings.Contains(detail(err), "ident") || strings.Contains(detail(err), "disallowed characters") {
			return "", &Error{Kind: ErrIdentity, Detail: detail(err)}
		}
		return "", err
	}
	made, err := c.line(ctx, "rev-parse", commit+"^{tree}", commit+"^@")
	if err != nil {
		return "", err
	}
	if made != approved.Tree+"\n"+approved.Parent {
		return "", &Error{Kind: ErrMoved}
	}
	// From here on a cancel is too late: a killed update-ref would leave the
	// caller unsure whether the branch moved.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ctx = context.WithoutCancel(ctx)
	// The old value makes this refuse a branch that another commit moved.
	if _, err := c.git(ctx, "update-ref", "-m", "commit: approved change", "refs/heads/"+approved.Branch, commit, approved.Parent); err != nil {
		if errors.Is(err, ErrGit) {
			return "", &Error{Kind: ErrMoved, Detail: detail(err)}
		}
		return "", err
	}
	if _, err := c.git(ctx, "read-tree", commit); err != nil {
		return commit, &Error{Kind: ErrIndexBehind, Detail: detail(err)}
	}
	return commit, nil
}

// What Git and SSH print, with LC_ALL=C, for the failures a user can act on.
var (
	signInMessages = []string{
		"Authentication failed", "could not read Username", "could not read Password", "terminal prompts disabled",
		"Permission denied (publickey", "Permission denied (password", "returned error: 401", "returned error: 403",
	}
	unreachableMessages = []string{
		"Could not resolve host", "Connection refused", "Connection timed out", "Operation timed out", "Failed to connect",
		"Network is unreachable", "No route to host", "does not appear to be a git repository",
	}
)

// Push sends commit to the branch of the same name on the remote, never with
// force. url is the push address the user approved, as Remotes reports it.
func Push(ctx context.Context, wt Worktree, remote, url, commit, branch string) error {
	if strings.HasPrefix(remote, "-") || !objectID(commit) || branch != wt.Branch {
		return &Error{Kind: ErrArgument}
	}
	if _, err := Check(ctx, wt); err != nil {
		return err
	}
	c := call{dir: wt.Root}
	if err := c.branchName(ctx, branch); err != nil {
		return err
	}
	// Git is given the remote's name, so that credentials in its address are
	// never an argument.
	remotes, err := Remotes(ctx, wt.Root)
	if err != nil {
		return err
	}
	if !slices.Contains(remotes, Remote{Name: remote, URL: url}) {
		return &Error{Kind: ErrRemoteChanged}
	}
	// A server's banner can be long, so every line counts.
	var signIn, unreachable bool
	messages := &splitter{line: func(line []byte, _ bool) {
		has := func(text string) bool { return bytes.Contains(line, []byte(text)) }
		signIn = signIn || slices.ContainsFunc(signInMessages, has)
		unreachable = unreachable || slices.ContainsFunc(unreachableMessages, has)
	}}
	send := c
	send.stderr = messages
	out, err := send.git(ctx, "-c", "push.pushOption=", "push", "--porcelain", "--no-verify", "--no-force", "--no-follow-tags",
		"--no-recurse-submodules", "--no-signed", "--", remote, commit+":refs/heads/"+branch)
	messages.end()
	if !errors.Is(err, ErrGit) {
		return err
	}
	// "! <tab> from:to <tab> [rejected] (reason)"
	rejected := ""
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Split(line, "\t"); len(f) == 3 && f[0] == "!" {
			rejected = f[2]
		}
	}
	failed := &Error{Kind: ErrPush, Detail: clean(rejected+"\n"+detail(err), nil)}
	switch {
	case strings.Contains(rejected, "non-fast-forward") || strings.Contains(rejected, "fetch first"):
		failed.Kind = ErrRemoteMoved
	case signIn:
		failed.Kind = ErrSignIn
	case unreachable:
		failed.Kind = ErrUnreachable
	}
	return failed
}
