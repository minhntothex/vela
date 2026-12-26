package process

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// pathReady is nil unless LoadShellPath started a shell. It closes once PATH
// no longer changes.
var pathReady chan struct{}

var shellLimit = 10 * time.Second

var errShellPath = errors.New("no usable PATH from the shell")

// LoadShellPath gives a Vela started with only the system PATH, as Finder and
// the Dock start it, the PATH of the user's login shell, and nothing else from
// that shell. It returns at once; lookups and starts in this package wait for
// it. Call it before any of them. stop ends a shell that is still running.
func LoadShellPath() (stop func()) {
	system := []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/usr/local/bin"}
	current := filepath.SplitList(os.Getenv("PATH"))
	if slices.ContainsFunc(current, func(dir string) bool { return !slices.Contains(system, dir) }) {
		return func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), shellLimit)
	done := make(chan struct{})
	pathReady = done
	go func() {
		defer close(done)
		defer cancel()
		path, err := shellPath(ctx, current)
		if err == nil {
			err = os.Setenv("PATH", path)
		}
		if err != nil {
			log.Print("cannot read PATH from the login shell; keeping the current PATH")
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func waitPath(ctx context.Context) error {
	if pathReady == nil {
		return nil
	}
	select {
	case <-pathReady:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// shellPath runs the shell's startup files, login and interactive, because
// tools such as nvm set PATH in .zshrc. They may print anything, so only the
// text between the markers counts.
func shellPath(ctx context.Context, current []string) (string, error) {
	marker := rand.Text()
	// External commands with full paths read the same in zsh, bash and fish.
	cmd := exec.Command(userShell(os.Getenv("SHELL")), "-l", "-i", "-c",
		"/bin/echo "+marker+"; /usr/bin/printenv PATH; /bin/echo "+marker)
	cmd.Dir, _ = os.UserHomeDir()
	var out probeOutput
	cmd.Stdout = &out // Stdin and stderr stay on /dev/null.
	// Without a controlling terminal, an interactive shell cannot stop itself
	// or take over the terminal Vela was started from.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := run(ctx, cmd, Options{}, func() {}); err != nil {
		return "", err
	}
	if !cmd.ProcessState.Success() {
		return "", errShellPath
	}
	return mergePath(out.buf.String(), marker, current)
}

func userShell(shell string) string {
	info, err := os.Stat(shell)
	if !filepath.IsAbs(shell) || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "/bin/zsh"
	}
	return shell
}

// mergePath keeps the absolute entries the shell printed between the markers,
// then the current entries they lack.
func mergePath(out, marker string, current []string) (string, error) {
	_, rest, began := strings.Cut(out, marker+"\n")
	value, _, ended := strings.Cut(rest, "\n"+marker)
	if !began || !ended || strings.ContainsAny(value, "\x00\n") {
		return "", errShellPath
	}
	var dirs []string
	add := func(entries []string) {
		for _, dir := range entries {
			if filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
				dirs = append(dirs, dir)
			}
		}
	}
	if add(filepath.SplitList(value)); len(dirs) == 0 {
		return "", errShellPath
	}
	add(current)
	return strings.Join(dirs, string(os.PathListSeparator)), nil
}
