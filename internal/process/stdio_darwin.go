package process

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var errFrame = errors.New("invalid process stdout frame")

// Resolve pins discovery to an absolute executable before entering a workspace.
func Resolve(name string) (string, error) {
	waitPath(context.Background())
	path, err := exec.LookPath(name)
	if err != nil {
		return "", errors.New("executable unavailable")
	}
	return filepath.Abs(path)
}

// Probe drains stderr and captures bounded stdout for a local version or auth
// check. drop names the variables the program does not inherit.
func Probe(ctx context.Context, path string, drop []string, args ...string) ([]byte, error) {
	// Before without copies the environment, and outside the probe's own limit.
	// Run reports a ctx that ended meanwhile.
	waitPath(ctx)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.Command(path, args...)
	without(cmd, drop)
	var out probeOutput
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	if err := Run(ctx, cmd); err != nil {
		if errors.Is(err, ErrCleanup) {
			return nil, ErrCleanup
		}
		return nil, errors.New("executable probe failed")
	}
	if !cmd.ProcessState.Success() {
		return nil, errors.New("executable probe exited unsuccessfully")
	}
	return out.buf.Bytes(), nil
}

// without removes variables from what cmd would inherit. Call it after setting
// cmd.Dir, so that PWD still names that folder.
func without(cmd *exec.Cmd, drop []string) {
	if len(drop) == 0 {
		return
	}
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(drop, name)
	})
}

func applyEnv(cmd *exec.Cmd, drop, extra []string) {
	without(cmd, drop)
	if len(extra) == 0 {
		return
	}
	env := cmd.Env
	if env == nil {
		env = cmd.Environ()
	}
	for _, entry := range extra {
		name, _, _ := strings.Cut(entry, "=")
		env = slices.DeleteFunc(env, func(existing string) bool {
			k, _, _ := strings.Cut(existing, "=")
			return k == name
		})
		env = append(env, entry)
	}
	cmd.Env = env
}

type probeOutput struct{ buf bytes.Buffer }

func (o *probeOutput) Write(p []byte) (int, error) {
	if len(p) > (64<<10)-o.buf.Len() {
		return 0, errFrame
	}
	return o.buf.Write(p)
}

// Stdio owns one process. Send calls are serial, as are Receive calls.
// EndInput and Close run after the last Send. Cancellation of an individual
// Receive leaves the stream open so the caller can perform a protocol interrupt.
type Stdio struct {
	input      *os.File
	lines      *lineWriter
	stderr     stderrCounter
	done       chan struct{}
	cancel     context.CancelFunc
	discard    chan struct{}
	inputGrace time.Duration
	stopped    bool
	result     error // Set before closing done.
	code       *int
}

// Stopped reports, after Close, that the process did not exit by itself within
// the input grace. Its exit code can still be 0.
func (s *Stdio) Stopped() bool { return s.stopped }

// OpenStdio starts path in workspace. drop names the variables the program does
// not inherit.
func OpenStdio(ctx context.Context, path, workspace string, maxLine int, drop []string, args ...string) (*Stdio, error) {
	return OpenStdioWithOptions(ctx, path, workspace, maxLine, Options{DropEnv: drop}, args...)
}

// OpenStdioWithOptions starts path in workspace with custom grace periods,
// environment adjustments, and optional descendant tracking.
func OpenStdioWithOptions(ctx context.Context, path, workspace string, maxLine int, opts Options, args ...string) (*Stdio, error) {
	waitPath(ctx) // Before applyEnv copies the environment.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	childInput, input, err := os.Pipe()
	if err != nil {
		return nil, errors.New("create process input failed")
	}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &Stdio{
		input: input, done: make(chan struct{}), cancel: cancel, discard: make(chan struct{}),
		inputGrace: opts.inputGrace(),
	}
	s.lines = &lineWriter{lines: make(chan []byte, 1), discard: s.discard, limit: maxLine}
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = workspace, childInput, s.lines, &s.stderr
	applyEnv(cmd, opts.DropEnv, opts.ExtraEnv)
	started := make(chan struct{})
	go func() {
		defer close(s.done)
		defer childInput.Close()
		err := run(lifetime, cmd, opts, func() {
			childInput.Close()
			close(started)
		})
		if errors.Is(err, ErrCleanup) {
			s.result = ErrCleanup
			return
		}
		if state := cmd.ProcessState; state != nil && state.Exited() {
			code := state.ExitCode()
			s.code = &code
		}
		if err != nil {
			s.result = errors.New("process or stdout failed")
		}
	}()
	select {
	case <-started:
		if ctx.Err() == nil {
			return s, nil
		}
	case <-s.done:
		// A short-lived process can exit before the caller observes Start.
		select {
		case <-started:
			if ctx.Err() == nil {
				return s, nil
			}
		default:
		}
	case <-ctx.Done():
	}
	closeBudget := opts.inputGrace() + opts.termGrace() + settle + time.Second
	if opts.TrackDescendants {
		closeBudget += settle
	}
	closeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), closeBudget)
	defer stop()
	if err := s.Close(closeCtx); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("start process failed")
}

func (s *Stdio) Send(ctx context.Context, input []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := s.input.SetWriteDeadline(deadline); err != nil {
		return errors.New("set process input deadline failed")
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		s.input.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	_, err := s.input.Write(input)
	if !stop() {
		<-interrupted
	}
	if err != nil {
		s.EndInput()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("write process input failed")
	}
	return nil
}

func (s *Stdio) EndInput() { s.input.Close() }

func (s *Stdio) Receive(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case line := <-s.lines.lines:
		if line == nil {
			return nil, errFrame
		}
		return line, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		select {
		case line := <-s.lines.lines:
			if line == nil {
				return nil, errFrame
			}
			return line, nil
		default:
		}
		if s.result != nil {
			return nil, s.result
		}
		if len(s.lines.pending) != 0 {
			return nil, errFrame
		}
		return nil, io.EOF
	}
}

func (s *Stdio) StderrSummary() StderrSummary { return s.stderr.summary() }

// ExitCode is available after EOF or confirmed Close. A signal has no exit code.
func (s *Stdio) ExitCode() *int {
	select {
	case <-s.done:
		return s.code
	default:
		return nil
	}
}

// Close first grants stdin EOF InputGrace (default 250 ms), then cancels the
// child lifetime so Run stops the owned process group (waiting up to TermGrace
// between SIGTERM and SIGKILL, plus the 2 s group settle and reaping window,
// and up to 2 s more to settle tracked descendants when TrackDescendants is
// set). Callers should provide a ctx budget of at least InputGrace + TermGrace
// + 5 s (or + 7 s with TrackDescendants). If ctx ends before the child is gone,
// Close returns ErrCleanup. Call once. Receive reports stdout
// failures separately from cleanup.
func (s *Stdio) Close(ctx context.Context) error {
	s.EndInput()
	close(s.discard)
	defer s.cancel()
	timer := time.NewTimer(s.inputGrace)
	defer timer.Stop()
	select {
	case <-s.done:
		if errors.Is(s.result, ErrCleanup) {
			return ErrCleanup
		}
		return nil
	case <-ctx.Done():
		return ErrCleanup
	case <-timer.C:
		s.stopped = true
		s.cancel()
	}
	select {
	case <-s.done:
		if errors.Is(s.result, ErrCleanup) {
			return ErrCleanup
		}
		return nil
	case <-ctx.Done():
		return ErrCleanup
	}
}

type lineWriter struct {
	lines   chan []byte
	discard <-chan struct{}
	limit   int
	pending []byte
}

func (w *lineWriter) emit(line []byte) {
	select {
	case w.lines <- line:
	case <-w.discard:
	}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	length := len(p)
	for len(p) > 0 {
		select {
		case <-w.discard:
			return length, nil
		default:
		}
		part, rest, end := bytes.Cut(p, []byte{'\n'})
		if len(part) > w.limit-len(w.pending) {
			w.emit(nil)
			return length, errFrame
		}
		w.pending = append(w.pending, part...)
		if end {
			line := w.pending
			if line == nil {
				line = []byte{}
			}
			w.pending = nil
			w.emit(line)
		}
		p = rest
	}
	return length, nil
}
