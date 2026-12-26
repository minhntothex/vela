package agy

import (
	"context"
	"os"
	"strings"
	"time"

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
