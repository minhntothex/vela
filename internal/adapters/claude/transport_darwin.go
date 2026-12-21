package claude

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/minhntothex/vela/internal/process"
)

// ProcessTransport uses a pinned Claude Code executable for every attempt.
type ProcessTransport struct {
	path string
	// NoTools disables built-in tools for read-only text-only use.
	NoTools bool
}

func NewProcessTransport(executable string) (*ProcessTransport, error) {
	if executable == "" {
		executable = "claude"
	}
	path, err := process.Resolve(executable)
	if err != nil {
		return nil, err
	}
	return &ProcessTransport{path: path}, nil
}

func (t *ProcessTransport) Probe(ctx context.Context, args ...string) (string, []byte, error) {
	out, err := process.Probe(ctx, t.path, args...)
	return t.path, out, err
}

func (t *ProcessTransport) Run(ctx context.Context, req Request, stdout func([]byte) bool) (code *int, stderr process.StderrSummary, runErr error) {
	args := req.Args
	tools := ""
	if !t.NoTools && req.Reply != nil {
		tools = "Read,Edit,Write,Glob,Grep"
	}
	args = append(append([]string(nil), args...), "--tools", tools)
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pipe, err := process.OpenStdio(startup, t.path, req.Workspace, MaxLineBytes, args...)
	if err != nil {
		return nil, stderr, err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		runErr = errors.Join(runErr, pipe.Close(closeCtx))
		code = pipe.ExitCode()
		stderr = pipe.StderrSummary()
	}()
	if err := pipe.Send(startup, req.Input); err != nil {
		return nil, stderr, err
	}
	readCtx := ctx
	inputOpen, stopping := true, false
	for {
		line, err := pipe.Receive(readCtx)
		if err == io.EOF {
			return nil, stderr, nil
		}
		if err != nil {
			if stopping && errors.Is(err, context.DeadlineExceeded) {
				return nil, stderr, ctx.Err()
			}
			if stopping || ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
				return nil, stderr, err
			}
			graceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			stopping = true
			readCtx = graceCtx
			if inputOpen {
				if err := pipe.Send(graceCtx, req.Interrupt); err != nil {
					return nil, stderr, ctx.Err()
				}
			}
			continue
		}
		if !stdout(line) && inputOpen {
			inputOpen = false
			pipe.EndInput()
		} else if inputOpen && !stopping && req.Reply != nil {
			if reply := req.Reply(); reply != nil {
				if err := pipe.Send(ctx, reply); err != nil {
					return nil, stderr, err
				}
			}
		}
	}
}
