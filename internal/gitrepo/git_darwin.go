// Package gitrepo reads Git repositories, manages worktrees and publishes a
// reviewed change. The user's Git configuration stays in force; hooks, prompts
// and replacement objects do not.
package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/redact"
)

// Test for these with errors.Is. An *Error carries the path and Git's message.
var (
	ErrGit      = errors.New("git failed")
	ErrTooLarge = errors.New("git output is too large")
	ErrArgument = errors.New("invalid git argument")

	ErrNotRepository = errors.New("not a Git repository")
	ErrNoCommit      = errors.New("the repository has no commit yet")
	ErrBare          = errors.New("the repository is bare")
	ErrBusy          = errors.New("the repository is in the middle of a merge, rebase, cherry-pick, revert or bisect")

	ErrExists        = errors.New("the worktree folder or branch already exists")
	ErrGone          = errors.New("the worktree is gone or was replaced")
	ErrNotFresh      = errors.New("the worktree is no longer as it was made")
	ErrLossesChanged = errors.New("what removing the worktree would lose has changed")

	ErrDetached    = errors.New("the worktree has a detached HEAD")
	ErrOtherBranch = errors.New("the worktree is on another branch")
	ErrRewritten   = errors.New("the base commit is no longer part of the branch")
	ErrSparse      = errors.New("sparse checkout is on")
	ErrNested      = errors.New("a nested repository or a changed submodule")
	ErrUnreadable  = errors.New("a file cannot be added")
	ErrSecret      = errors.New("the change holds a value that must not leave this machine")
	ErrNoFile      = errors.New("the file is not part of the change")

	ErrMoved       = errors.New("the change moved since it was approved")
	ErrNothing     = errors.New("there is nothing to commit")
	ErrMessage     = errors.New("the commit message is empty or not valid text")
	ErrIdentity    = errors.New("the name or email cannot be used in a commit")
	ErrIndexBehind = errors.New("the commit was made, but the worktree index was not updated")

	ErrRemoteChanged = errors.New("the remote no longer pushes to the approved address")
	ErrRemoteMoved   = errors.New("the branch on the remote has other commits")
	ErrSignIn        = errors.New("the remote needs a sign-in")
	ErrUnreachable   = errors.New("the remote cannot be reached")
	ErrPush          = errors.New("the push failed")
)

// Error is one of the errors above with what is known about it.
type Error struct {
	Kind   error
	Path   string // The file the refusal is about.
	Detail string // Git's own message: redacted, without URL credentials, bounded.
	code   int    // Git's exit status.
}

func (e *Error) Error() string {
	text := e.Kind.Error()
	for _, part := range []string{e.Path, e.Detail} {
		if part != "" {
			text += ": " + part
		}
	}
	return text
}

func (e *Error) Unwrap() error { return e.Kind }

const (
	gitPath     = "/usr/bin/git"
	outputLimit = 16 << 20
	stderrLimit = 64 << 10
	detailLimit = 1000
)

// Every command gets these. gc and maintenance would leave a process behind that
// outlives the command; suppressBlankEmpty would change the diff format.
var options = []string{
	"--no-pager", "--no-replace-objects", "--literal-pathspecs",
	"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
	"-c", "gc.auto=0", "-c", "maintenance.auto=false",
	"-c", "diff.suppressBlankEmpty=false",
}

// The only GIT_ variables that are inherited: they say where the user's
// configuration is and how the user reaches a remote.
var inherited = []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSL_CAINFO"}

// environment drops what could point Git elsewhere, name another author or open
// a prompt. An empty GIT_ASKPASS also overrides core.askPass.
func environment(base, extra []string) []string {
	env := slices.DeleteFunc(slices.Clone(base), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "GIT_") {
			return !slices.Contains(inherited, name)
		}
		return strings.HasPrefix(name, "GCM_") || name == "SSH_ASKPASS" || name == "SSH_ASKPASS_REQUIRE" || name == "EMAIL" || name == "LC_ALL"
	})
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "GCM_INTERACTIVE=never", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	return append(env, extra...)
}

// call is where and how a command runs. The zero value of each field but dir is usual.
type call struct {
	dir     string
	stdin   io.Reader
	stdout  io.Writer // Set to read output as it arrives; it is then not returned.
	stderr  io.Writer // Set to read all of Git's messages, also of a command that succeeds.
	env     []string
	secrets []string // Removed from Git's messages.
}

// git runs one command in its own session, so that cancelling ends every process
// it started. A nonzero exit is an *Error that still comes with the output.
func (c call) git(ctx context.Context, args ...string) ([]byte, error) {
	// Resolve waits for the PATH of the login shell, which filters need.
	path, err := process.Resolve(gitPath)
	if err != nil {
		return nil, &Error{Kind: ErrGit, Detail: err.Error()}
	}
	cmd := exec.Command(path, append(slices.Clone(options), args...)...)
	cmd.Dir, cmd.Stdin = c.dir, c.stdin
	cmd.Env = environment(os.Environ(), c.env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // No terminal to prompt on.
	out := &bounded{limit: outputLimit}
	cmd.Stdout = out
	if c.stdout != nil {
		cmd.Stdout = c.stdout
	}
	message := &head{limit: stderrLimit}
	cmd.Stderr = message
	if c.stderr != nil {
		cmd.Stderr = io.MultiWriter(message, c.stderr)
	}
	if err := process.Run(ctx, cmd); err != nil {
		if errors.Is(err, ErrTooLarge) && !errors.Is(err, process.ErrCleanup) {
			return nil, &Error{Kind: ErrTooLarge}
		}
		return nil, fmt.Errorf("run git: %w", err)
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		return out.buf.Bytes(), &Error{Kind: ErrGit, Detail: clean(message.buf.String(), c.secrets), code: code}
	}
	return out.buf.Bytes(), nil
}

// line is the output of a command that prints one value.
func (c call) line(ctx context.Context, args ...string) (string, error) {
	out, err := c.git(ctx, args...)
	return strings.TrimSuffix(string(out), "\n"), err
}

// each calls do for every NUL terminated record, however long the output is.
func (c call) each(ctx context.Context, do func(string), args ...string) error {
	split := &records{do: do}
	c.stdout = split
	_, err := c.git(ctx, args...)
	return err
}

// exited tells whether err is Git ending with this status, as some questions
// are answered.
func exited(err error, code int) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.Kind == ErrGit && failed.code == code
}

// detail is Git's message of err, or nothing.
func detail(err error) string {
	var failed *Error
	if errors.As(err, &failed) {
		return failed.Detail
	}
	return ""
}

var userInfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s]*@`)

// scrub removes the user name and password of every URL in text.
func scrub(text string) string { return userInfo.ReplaceAllString(text, "$1") }

func clean(message string, secrets []string) string {
	message = strings.TrimSpace(scrub(redact.Text(message, secrets...)))
	if len(message) > detailLimit {
		end := detailLimit
		for end > 0 && !utf8.RuneStart(message[end]) {
			end--
		}
		message = message[:end] + "..."
	}
	return message
}

// bounded fails on output over the limit instead of cutting it short.
type bounded struct {
	buf   bytes.Buffer
	limit int
}

func (b *bounded) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, ErrTooLarge
	}
	return b.buf.Write(p)
}

// head keeps the start of a message and drops the rest.
type head struct {
	buf   bytes.Buffer
	limit int
}

func (h *head) Write(p []byte) (int, error) {
	h.buf.Write(p[:min(len(p), h.limit-h.buf.Len())])
	return len(p), nil
}

type records struct {
	do      func(string)
	partial []byte
}

func (r *records) Write(p []byte) (int, error) {
	n := len(p)
	for {
		i := bytes.IndexByte(p, 0)
		if i < 0 {
			break
		}
		r.do(string(append(r.partial, p[:i]...)))
		r.partial, p = r.partial[:0], p[i+1:]
	}
	if len(r.partial)+len(p) > 1<<20 {
		return 0, ErrTooLarge
	}
	r.partial = append(r.partial, p...)
	return n, nil
}

func objectID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && strings.Trim(id, "0123456789abcdef") == ""
}
