package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

type Fingerprint [sha256.Size]byte

var ErrChanged = errors.New("workspace evidence changed")

// Verify returns nil only for a nonempty baseline and a fresh matching scan.
// Both changes and verification errors require review before dispatch.
func Verify(ctx context.Context, path string, baseline Fingerprint) error {
	if baseline == (Fingerprint{}) {
		return ErrUnverified
	}
	current, err := Capture(ctx, path)
	if err != nil {
		return err
	}
	if current != baseline {
		return ErrChanged
	}
	return nil
}

// Capture covers local files (including ignored and untracked files), modes,
// symlink text, root identity and, for a Git root, HEAD and staged entries.
// Two matching passes reduce races but do not provide an atomic snapshot.
func Capture(ctx context.Context, path string) (Fingerprint, error) {
	name, info, err := canonical(path)
	if err != nil {
		return Fingerprint{}, err
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return Fingerprint{}, ErrUnverified
	}
	defer root.Close()
	first, err := scan(ctx, root, info)
	if err != nil {
		return Fingerprint{}, ErrUnverified
	}
	second, err := scan(ctx, root, info)
	if err != nil || first != second || ctx.Err() != nil || !matches(path, info) || !matches(name, info) {
		return Fingerprint{}, ErrUnverified
	}
	return first, nil
}

func scan(ctx context.Context, root *os.Root, info os.FileInfo) (Fingerprint, error) {
	gitDir, err := root.Lstat(".git")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Fingerprint{}, ErrUnverified
	}
	h := sha256.New()
	stat := info.Sys().(*syscall.Stat_t)
	fmt.Fprintf(h, "vela-workspace-v1:%d:%d:", stat.Dev, stat.Ino)
	buf := make([]byte, 64*1024)
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return ErrUnverified
		}
		before, err := entry.Info()
		if err != nil || (path == "." && !os.SameFile(info, before)) {
			return ErrUnverified
		}
		// Length framing keeps paths, modes and arbitrary bytes unambiguous.
		fmt.Fprintf(h, "%d:%s:%d:", len(path), path, before.Mode())
		switch {
		case strings.EqualFold(entry.Name(), ".git"):
			if path != ".git" || !(before.IsDir() || before.Mode().IsRegular()) {
				return ErrUnverified
			}
			if err := gitState(ctx, root.Name(), h); err != nil {
				return err
			}
			if before.IsDir() {
				return fs.SkipDir
			}
			// A linked worktree also binds its gitdir pointer below.
		case before.IsDir():
			return nil
		case before.Mode()&os.ModeSymlink != 0:
			target, err := root.Readlink(path)
			if err != nil {
				return err
			}
			if !scannedLink(root, path, target, gitDir) {
				return ErrUnverified
			}
			fmt.Fprintf(h, "%d:%s", len(target), target)
			return nil
		case !before.Mode().IsRegular():
			return ErrUnverified
		}
		return hashFile(ctx, root, path, before, h, buf)
	})
	if err != nil {
		return Fingerprint{}, err
	}
	return Fingerprint(h.Sum(nil)), nil
}

// Every link in the scanned tree is checked, including intermediate links
// in a chain. Check each target component by identity so case aliases of
// the skipped Git directory cannot expose unhashed files. Keep ".." intact
// because its meaning depends on the preceding symlinks.
func scannedLink(root *os.Root, path, target string, gitDir fs.FileInfo) bool {
	if _, err := root.Stat(path); err != nil {
		return false // Dangling, cyclic, absolute or outside the workspace.
	}
	if gitDir == nil || !gitDir.IsDir() {
		return true
	}
	prefix := path[:strings.LastIndexByte(path, '/')+1]
	for component := range strings.SplitSeq(target, "/") {
		if component == "" || component == "." {
			continue
		}
		prefix += component
		info, err := root.Stat(prefix)
		if err != nil || os.SameFile(info, gitDir) {
			return false
		}
		prefix += "/"
	}
	return true
}

func hashFile(ctx context.Context, root *os.Root, path string, before fs.FileInfo, h io.Writer, buf []byte) error {
	file, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() {
		return ErrUnverified
	}
	fmt.Fprintf(h, "%d:", before.Size())
	for left := before.Size(); left > 0; {
		if ctx.Err() != nil {
			return ErrUnverified
		}
		n, err := io.ReadFull(file, buf[:min(int64(len(buf)), left)])
		if err != nil {
			return err
		}
		h.Write(buf[:n])
		left -= int64(n)
	}
	after, err := root.Lstat(path)
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() ||
		before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return ErrUnverified
	}
	return nil
}

// Read only local Git plumbing. Never invoke worktree filters or refresh the
// index. Hash staged entries instead of volatile index stat-cache bytes.
// Supports an unborn HEAD (a valid repository with no commits yet) while
// staying fail-closed for corrupt or incomplete .git directories.
func gitState(ctx context.Context, dir string, h io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	runGit := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "/usr/bin/git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{"GIT_DIR=.git", "GIT_WORK_TREE=.", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0"}
		cmd.WaitDelay = time.Second
		return cmd.Output()
	}

	headDigest := sha256.New()
	if headOut, err := runGit("rev-parse", "HEAD^{commit}", "--symbolic-full-name", "HEAD"); err == nil {
		headDigest.Write(headOut)
	} else {
		inside, insideErr := runGit("rev-parse", "--is-inside-work-tree")
		if insideErr != nil || strings.TrimSpace(string(inside)) != "true" {
			return ErrUnverified
		}
		symRef, symErr := runGit("symbolic-ref", "HEAD")
		ref := strings.TrimSpace(string(symRef))
		if symErr != nil || !strings.HasPrefix(ref, "refs/heads/") {
			return ErrUnverified
		}
		// Confirm the symbolic ref is genuinely unborn (show-ref exits 1) rather
		// than pointing to a corrupt or non-commit object.
		if _, refErr := runGit("show-ref", "--verify", "--quiet", ref); refErr == nil {
			return ErrUnverified
		} else {
			var exitErr *exec.ExitError
			if !errors.As(refErr, &exitErr) || exitErr.ExitCode() != 1 {
				return ErrUnverified
			}
		}
		headDigest.Write([]byte("unborn:"))
		headDigest.Write([]byte(ref))
	}
	h.Write(headDigest.Sum(nil))

	stageDigest := sha256.New()
	cmd := exec.CommandContext(ctx, "/usr/bin/git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "ls-files", "--stage", "-z")
	cmd.Dir = dir
	cmd.Env = []string{"GIT_DIR=.git", "GIT_WORK_TREE=.", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0"}
	cmd.Stdout = stageDigest
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return ErrUnverified
	}
	h.Write(stageDigest.Sum(nil))
	return nil
}
