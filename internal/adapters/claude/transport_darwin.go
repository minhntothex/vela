package claude

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/minhntothex/vela/internal/process"
)

// unwanted names the variables Claude Code is started without. Each one takes
// effect in spite of the flags Vela passes.
var unwanted = []string{
	"CLAUDE_CODE_PLUGIN_DIRS",  // loads plugins, whose hooks run when MCP servers are on
	"CLAUDE_ENV_FILE",          // a script run before every command, which the question does not show
	"CLAUDE_CODE_SHELL_PREFIX", // a program put around every command, which the question does not show
	"CLAUDE_CODE_EXTRA_BODY",   // fields merged into each request, including `system`
	"CLAUDE_CODE_EFFORT_LEVEL", // overrides the effort Vela passes and records
}

// ProcessTransport uses a pinned Claude Code executable for every attempt.
type ProcessTransport struct {
	path string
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
	out, err := process.Probe(ctx, t.path, unwanted, args...)
	return t.path, out, err
}

func (t *ProcessTransport) Run(ctx context.Context, req Request, stdout func([]byte) bool) (code *int, stderr process.StderrSummary, runErr error) {
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pipe, err := process.OpenStdio(startup, t.path, req.Workspace, MaxLineBytes, unwanted, req.Args...)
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
		more := stdout(line)
		if req.Stop != nil && req.Stop() {
			return nil, stderr, nil // Close stops the process.
		}
		if !more && inputOpen {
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
