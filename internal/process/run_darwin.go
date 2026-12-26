// Package process owns child lifetimes and their process groups.
package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	grace  = 250 * time.Millisecond
	settle = 2 * time.Second
)

// Options configures grace periods, environment changes, and descendant
// tracking for one process. Zero values keep the defaults used by Run and
// OpenStdio (250 ms input grace, 250 ms SIGTERM grace, no descendant tracking).
type Options struct {
	// InputGrace is how long Stdio.Close waits after closing stdin before
	// signalling the child. Zero uses 250 ms.
	InputGrace time.Duration
	// TermGrace is how long the runner waits between SIGTERM and SIGKILL
	// when stopping the child's process group (including on cancellation).
	// Zero uses 250 ms.
	TermGrace time.Duration
	// TrackDescendants records descendants of the child across process groups
	// and reports ErrCleanup if any outlives the child.
	TrackDescendants bool
	// DropEnv names environment variables the child does not inherit.
	DropEnv []string
	// ExtraEnv adds or overrides KEY=VALUE entries in the child's environment
	// after DropEnv is applied.
	ExtraEnv []string
}

func (o Options) inputGrace() time.Duration {
	if o.InputGrace > 0 {
		return o.InputGrace
	}
	return grace
}

func (o Options) termGrace() time.Duration {
	if o.TermGrace > 0 {
		return o.TermGrace
	}
	return grace
}

// Run owns an unstarted exec.Command with nonblocking output writers.
// Normal exit codes, including nonzero codes, are left to the caller.
// Cancellation and deadline errors take precedence over an exit code.
// After ErrCleanup, the reaper may still own cmd and its output writers.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	if err := waitPath(ctx); err != nil {
		return err
	}
	return run(ctx, cmd, Options{}, func() {})
}

// RunWithOptions is like Run with per-process grace and tracking options.
func RunWithOptions(ctx context.Context, cmd *exec.Cmd, opts Options) error {
	if err := waitPath(ctx); err != nil {
		return err
	}
	return run(ctx, cmd, opts, func() {})
}

func run(ctx context.Context, cmd *exec.Cmd, opts Options, started func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	queue, err := syscall.Kqueue()
	if err != nil {
		return fmt.Errorf("create exit monitor: %w", err)
	}
	defer syscall.Close(queue)
	syscall.CloseOnExec(queue)

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Setsid also leads a group.
	}
	cmd.WaitDelay = settle
	stdout, stderr := cmd.Stdout, cmd.Stderr
	out := trackWrites(stdout)
	errOut := trackWrites(stderr)
	if out != nil && reflect.ValueOf(stdout).Comparable() && stdout == stderr {
		// Preserve os/exec's single copier for a shared output writer.
		errOut = out
	}
	if out != nil {
		cmd.Stdout = out
	}
	if errOut != nil {
		cmd.Stderr = errOut
	}
	streamErrors := func() error {
		if out != nil && out == errOut {
			return out.failure("stdout/stderr")
		}
		return errors.Join(out.failure("stdout"), errOut.failure("stderr"))
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	started()
	pid := cmd.Process.Pid
	var tracker *descendantTracker
	if opts.TrackDescendants {
		tracker = newDescendantTracker(pid)
	}
	outcome := observe(ctx, queue, pid, tracker)

	// Keep the leader unreaped until the last group signal so its numeric
	// ID cannot be reused. Also clean up descendants of a normal exit.
	stopErr := terminate(pid, opts.termGrace(), tracker)
	// Look once more before reaping while the child still holds its PID and group.
	if tracker != nil {
		tracker.scan()
	}
	reaped := make(chan error, 1)
	go func() { reaped <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-reaped:
	case <-time.After(settle + time.Second):
		return errors.Join(ErrCleanup, outcome, stopErr, errors.New("timed out reaping command"), streamErrors())
	}
	var cleanup error
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) && exit.Exited() {
		waitErr = nil
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) || cmd.ProcessState == nil {
		cleanup = waitErr
	}
	// Darwin can report EPERM for a group containing only zombies.
	// Confirm disappearance after reaping, even when signaling failed.
	if err := groupGone(pid, settle, true, nil); err != nil {
		cleanup = errors.Join(cleanup, stopErr, err)
	}
	if tracker != nil {
		if err := tracker.waitGone(settle); err != nil {
			cleanup = errors.Join(cleanup, err)
		}
	}
	if outcome == nil {
		outcome = ctx.Err()
	}
	if cleanup != nil {
		return errors.Join(ErrCleanup, cleanup, outcome, streamErrors())
	}
	return errors.Join(outcome, waitErr, streamErrors())
}

// writeTracker retains the first destination error and drains the rest to
// discard. Wait can otherwise hide copier errors behind a nonzero exit.
type writeTracker struct {
	dst io.Writer
	err atomic.Pointer[error]
}

func trackWrites(w io.Writer) *writeTracker {
	if _, file := w.(*os.File); file || w == nil {
		return nil
	}
	return &writeTracker{dst: w}
}

func (w *writeTracker) Write(p []byte) (int, error) {
	if w.err.Load() == nil {
		n, err := w.dst.Write(p)
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.err.Store(&err)
		}
	}
	return len(p), nil
}

func (w *writeTracker) failure(stream string) error {
	if w != nil {
		if err := w.err.Load(); err != nil {
			return fmt.Errorf("write %s: %w", stream, *err)
		}
	}
	return nil
}

// Wait for the leader independently of pipe EOF. A descendant may still
// hold both streams open. Use a short kevent timeout to observe cancellation.
func observe(ctx context.Context, queue, pid int, tracker *descendantTracker) error {
	flags := uint16(syscall.EV_ADD | syscall.EV_ONESHOT)
	fflags := uint32(syscall.NOTE_EXIT)
	if tracker != nil {
		flags = syscall.EV_ADD | syscall.EV_CLEAR
		fflags = syscall.NOTE_EXIT | syscall.NOTE_FORK
	}
	changes := []syscall.Kevent_t{{
		Ident: uint64(pid), Filter: syscall.EVFILT_PROC,
		Flags: flags, Fflags: fflags,
	}}
	var events [1]syscall.Kevent_t
	for ctx.Err() == nil {
		timeout := syscall.NsecToTimespec(int64(20 * time.Millisecond))
		n, err := syscall.Kevent(queue, changes, events[:], &timeout)
		if err == syscall.EINTR {
			continue
		}
		if err == nil && n > 0 && events[0].Flags&syscall.EV_ERROR != 0 {
			err = syscall.Errno(events[0].Data)
		}
		if err == syscall.ESRCH {
			if tracker != nil {
				tracker.scan()
			}
			return nil // The child exited before registration.
		}
		if err != nil {
			return fmt.Errorf("observe exit: %w", err)
		}
		changes = nil
		if n > 0 {
			if tracker != nil && events[0].Fflags&syscall.NOTE_FORK != 0 {
				tracker.scan()
			}
			if events[0].Fflags&syscall.NOTE_EXIT != 0 {
				if tracker != nil {
					tracker.scan()
				}
				return nil
			}
		}
		tracker.look()
	}
	if tracker != nil {
		tracker.scan()
	}
	return ctx.Err()
}

func terminate(pid int, termGrace time.Duration, tracker *descendantTracker) error {
	err := syscall.Kill(-pid, syscall.SIGTERM)
	if err == syscall.ESRCH {
		return nil
	}
	if err == nil && groupGone(pid, termGrace, false, tracker) == nil {
		return nil
	}
	if killErr := syscall.Kill(-pid, syscall.SIGKILL); killErr != nil && killErr != syscall.ESRCH {
		return errors.Join(err, fmt.Errorf("kill group: %w", killErr))
	}
	return err
}

func groupGone(pid int, limit time.Duration, reaped bool, tracker *descendantTracker) error {
	deadline := time.Now().Add(limit)
	for {
		switch err := syscall.Kill(-pid, 0); err {
		case syscall.ESRCH:
			return nil
		case nil, syscall.EPERM:
			if err == syscall.EPERM && !reaped {
				return err
			}
			if time.Now().After(deadline) {
				return errors.Join(errors.New("process group still exists"), err)
			}
			tracker.look()
			time.Sleep(10 * time.Millisecond)
		default:
			return fmt.Errorf("check process group: %w", err)
		}
	}
}
