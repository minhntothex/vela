// Package codex adapts the App Server JSONL protocol to executor events.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

// MaxFrameBytes limits a JSONL frame in either direction, excluding its
// newline. It holds a resolved prompt of 1 MiB with every byte escaped to six,
// as sent and as Codex echoes it, plus the envelope. Receive must enforce it
// before allocating an unbounded buffer. Send and Receive honor context
// independently, and canceling a read must leave the stream usable for interrupt.
const MaxFrameBytes = 8 << 20

const shutdownLimit = 3 * time.Second

// startupLimit covers everything up to the turn. Tests shorten it.
var startupLimit = 10 * time.Second

type Transport interface {
	// Probe returns the resolved executable and bounded output of --version.
	Probe(context.Context) (path string, stdout []byte, err error)
	// Open starts a fresh app-server --stdio in workspace, using the same
	// installation as Probe. Its context bounds startup. On error it must
	// clean up any partially started server.
	Open(ctx context.Context, workspace string) (Session, error)
}

type Session interface {
	Send(context.Context, []byte) error
	Receive(context.Context) ([]byte, error)
	// Close ends stdio, drains stderr separately and reaps the owned server
	// and descendants. Force shutdown on expiry and report uncertain cleanup.
	Close(context.Context) error
	StderrSummary() process.StderrSummary
}

type Adapter struct {
	WorkspaceWrite bool
	// What the thread may load besides the prompt. The zero value is all off.
	ProjectInstructions bool
	MCPServers          bool
	// Servers limits MCPServers to these servers. Nil leaves every one.
	Servers   []string
	Skills    bool
	Transport Transport
	Model     string
	Effort    string
}

// everyServer reports that the user's configuration alone decides what loads.
func (a Adapter) everyServer() bool { return a.MCPServers && a.Servers == nil }

var _ executor.Adapter = Adapter{}
var versionLine = regexp.MustCompile(`^codex-cli ([0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.+-]+)?)$`)

func (a Adapter) Detect(ctx context.Context) (executor.Capabilities, error) {
	var caps executor.Capabilities
	if a.Transport == nil {
		return caps, errors.New("Codex transport required")
	}
	ctx, cancel := context.WithTimeout(ctx, startupLimit)
	defer cancel()
	path, output, err := a.Transport.Probe(ctx)
	if errors.Is(err, executor.ErrCleanup) {
		return caps, executor.ErrCleanup
	}
	if err != nil || !filepath.IsAbs(path) {
		return caps, errors.New("Codex executable unavailable")
	}
	if len(output) > MaxFrameBytes {
		return caps, errors.New("oversized Codex version output")
	}
	match := versionLine.FindStringSubmatch(strings.TrimSpace(string(output)))
	if match == nil {
		return caps, errors.New("unrecognized Codex version")
	}
	caps.Executable, caps.Version = path, match[1]
	if caps.Version == "0.177.3" || caps.Version == "0.179.0" || caps.Version == "0.180.0" {
		caps.Interrupt = executor.Available
	}
	// The adapter can decline permissions. It does not offer host approval.
	caps.Permissions = executor.Unavailable
	return caps, nil
}

func (a Adapter) Run(ctx context.Context, attempt executor.Attempt, emit func(executor.Event)) (runErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if runErr != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(runErr, context.DeadlineExceeded) {
			runErr = errors.Join(runErr, context.DeadlineExceeded)
		}
	}()
	key := attempt.Key
	if strings.TrimSpace(key.RunID) == "" || strings.TrimSpace(key.StepID) == "" ||
		strings.TrimSpace(key.AttemptID) == "" {
		return errors.New("Codex requires a complete attempt identity")
	}
	if !filepath.IsAbs(attempt.Workspace) {
		return errors.New("Codex requires an absolute workspace")
	}
	info, err := os.Stat(attempt.Workspace)
	if err != nil || !info.IsDir() {
		return errors.New("Codex workspace must be an existing directory")
	}
	if !utf8.ValidString(attempt.Prompt) {
		return errors.New("invalid Codex prompt")
	}
	if err := adapters.ValidateOptions("codex", a.Model, a.Effort); err != nil {
		return err
	}
	if a.Transport == nil || emit == nil {
		return errors.New("Codex transport and event sink required")
	}
	if attempt.Session.From != "" && !executor.ValidSessionID(attempt.Session.From) {
		emit(executor.Event{Key: key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed, Reason: "Invalid Codex session ID"}})
		return nil
	}

	startup, cancel := context.WithTimeout(ctx, startupLimit)
	defer cancel()
	session, err := a.Transport.Open(startup, attempt.Workspace)
	if errors.Is(err, executor.ErrCleanup) {
		return executor.ErrCleanup
	}
	if err != nil || session == nil {
		return errors.New("Codex App Server startup failed")
	}
	var terminal *executor.Result
	refused := false
	s := state{
		questionState: questionState{ask: attempt.Ask, nextID: 1000},
		session:       session,
		emit: func(event executor.Event) {
			event.Key = key
			emit(event)
		},
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownLimit)
		defer cancel()
		closeErr := session.Close(closeCtx)
		stderr := session.StderrSummary()
		if text := stderr.Text(); text != "" {
			emit(executor.Event{Key: key, Kind: executor.Diagnostic, Text: text})
		}
		if closeErr != nil {
			runErr = errors.Join(runErr, ErrCleanup)
			return
		}
		// A provider text would replace the fixed reason of a refusal.
		if !refused && ctx.Err() == nil && attempt.ProviderError != nil && (runErr != nil || terminal != nil && terminal.Status == executor.Failed) {
			if s.failure != "" {
				attempt.ProviderError(s.failure)
			} else {
				stderr.ReportError(attempt.ProviderError)
			}
		}
		if terminal != nil {
			emit(executor.Event{Key: key, Kind: executor.Terminal, Result: *terminal})
		}
	}()
	if err := s.initialize(startup, attempt.Workspace, info, a, attempt.Session); err != nil {
		var reason refusal
		if !errors.As(err, &reason) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		refused = true
		terminal = &executor.Result{Status: executor.Failed, Reason: string(reason)}
		return nil
	}
	s.turnParams = func(text string) map[string]any {
		prompt := map[string]any{"type": "text", "text": text, "text_elements": []any{}}
		params := map[string]any{"threadId": s.thread, "input": []any{prompt}}
		if a.WorkspaceWrite {
			params["sandboxPolicy"] = map[string]any{
				"type": "workspaceWrite", "networkAccess": false, "writableRoots": []string{},
				"excludeTmpdirEnvVar": true, "excludeSlashTmp": true,
			}
		}
		if a.Effort != "" {
			params["effort"] = a.Effort
		}
		return params
	}
	if err := s.send(startup, request(2, "turn/start", s.turnParams(attempt.Prompt))); err != nil {
		if !errors.Is(err, requestTooLarge) {
			return err // Part of it may have arrived.
		}
		refused = true
		terminal = &executor.Result{Status: executor.Failed, Reason: string(requestTooLarge)}
		return nil
	}
	s.pendingTurnID = "n:2"
	result, err := s.awaitTurn(ctx, startup)
	// No turn started. refused stays false, so the message of Codex is shown.
	if errors.Is(err, turnRefused) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		result, err = executor.Result{Status: executor.Failed, Reason: string(turnRefused)}, nil
	}
	if err == nil {
		if result.UsageLimit.Kind == executor.LimitUsage && ctx.Err() == nil {
			s.readReset(ctx, &result.UsageLimit)
		}
		if result.Status == executor.Completed && attempt.Session.Keep {
			result.Session = s.thread
		}
		terminal = &result
	}
	return err
}

var ErrCleanup = executor.ErrCleanup

func request(id int, method string, params any) map[string]any {
	return map[string]any{"id": id, "method": method, "params": params}
}

func (s *state) send(ctx context.Context, value any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return errors.New("invalid Codex request")
	}
	if len(data) > MaxFrameBytes {
		return requestTooLarge
	}
	if err := s.session.Send(ctx, append(data, '\n')); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Codex App Server write failed")
	}
	return nil
}
