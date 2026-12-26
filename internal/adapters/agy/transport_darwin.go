package agy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

// StartRequest carries the process arguments and grace periods for one AGY ACP session.
type StartRequest struct {
	Cwd        string
	Args       []string
	ExtraEnv   []string
	InputGrace time.Duration
	TermGrace  time.Duration
}

// SessionConn is one running ACP stdio process.
type SessionConn interface {
	Send(ctx context.Context, line []byte) error
	Receive(ctx context.Context) ([]byte, error)
	EndInput()
	Close(ctx context.Context) error
	ExitCode() *int
	Stopped() bool
	StderrSummary() process.StderrSummary
}

// Transport owns executable discovery, probing, and ACP process lifecycle.
type Transport interface {
	Probe(ctx context.Context, args ...string) (path string, stdout []byte, err error)
	Start(ctx context.Context, req StartRequest) (SessionConn, error)
	Usage(ctx context.Context, cwd string) ([]byte, error)
}

// ProcessTransport uses a pinned AGY executable for every attempt.
type ProcessTransport struct {
	path string
}

// NewProcessTransport resolves executable (default "agy") to an absolute path.
func NewProcessTransport(executable string) (*ProcessTransport, error) {
	if executable == "" {
		executable = "agy"
	}
	path, err := process.Resolve(executable)
	if err != nil {
		return nil, err
	}
	return &ProcessTransport{path: path}, nil
}

func (t *ProcessTransport) Probe(ctx context.Context, args ...string) (string, []byte, error) {
	out, err := process.Probe(ctx, t.path, internalVariables(), args...)
	return t.path, out, err
}

func (t *ProcessTransport) Start(ctx context.Context, req StartRequest) (SessionConn, error) {
	return process.OpenStdioWithOptions(ctx, t.path, req.Cwd, MaxLineBytes, process.Options{
		InputGrace:       req.InputGrace,
		TermGrace:        req.TermGrace,
		TrackDescendants: true,
		DropEnv:          internalVariables(),
		ExtraEnv:         req.ExtraEnv,
	}, req.Args...)
}

// Usage runs "agy usage --json" in a neutral folder without --gemini-dir.
func (t *ProcessTransport) Usage(ctx context.Context, cwd string) ([]byte, error) {
	cmd := exec.Command(t.path, "usage", "--json")
	cmd.Dir = cwd
	stdout := &usageOutput{}
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	if err := process.RunWithOptions(ctx, cmd, process.Options{
		DropEnv:  internalVariables(),
		ExtraEnv: []string{"AGY_CLI_DISABLE_AUTO_UPDATE=1"},
	}); err != nil {
		if errors.Is(err, executor.ErrCleanup) {
			return nil, executor.ErrCleanup
		}
		return nil, err
	}
	if !cmd.ProcessState.Success() {
		return nil, errors.New("AGY usage exited unsuccessfully")
	}
	return stdout.Bytes(), nil
}

// internalVariables names what AGY sets for programs it starts, among them
// ANTIGRAVITY_PERM_GRANTS. Vela started from an AGY terminal must not pass them on.
func internalVariables() []string {
	var names []string
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "ANTIGRAVITY_") {
			names = append(names, name)
		}
	}
	return names
}

// usageOutput fails on an answer over the limit instead of cutting it short.
type usageOutput struct{ bytes.Buffer }

func (o *usageOutput) Write(p []byte) (int, error) {
	if o.Len()+len(p) > maxUsageOutputBytes {
		return 0, errors.New("AGY usage output is too large")
	}
	return o.Buffer.Write(p)
}
