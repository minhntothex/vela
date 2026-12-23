package codex

import (
	"context"

	"github.com/minhntothex/vela/internal/process"
)

// ProcessTransport opens a fresh owned App Server for each attempt.
type ProcessTransport struct{ path string }

func NewProcessTransport(executable string) (*ProcessTransport, error) {
	if executable == "" {
		executable = "codex"
	}
	path, err := process.Resolve(executable)
	if err != nil {
		return nil, err
	}
	return &ProcessTransport{path: path}, nil
}

func (t *ProcessTransport) Probe(ctx context.Context) (string, []byte, error) {
	out, err := process.Probe(ctx, t.path, nil, "--version")
	return t.path, out, err
}

func (t *ProcessTransport) Open(ctx context.Context, workspace string) (Session, error) {
	pipe, err := process.OpenStdio(ctx, t.path, workspace, maxConfigBytes, nil, "app-server", "--stdio")
	if err != nil {
		return nil, err
	}
	return pipe, nil
}
