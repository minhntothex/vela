// Package claude translates one Claude Code stream-json session per attempt.
package claude

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

// Transport owns discovery, process lifetime and concurrent pipe draining.
// Probe uses the configured executable (or PATH) and returns its resolved path
// and bounded stdout. Run uses the same installation in a fresh process.
// It writes Input once and keeps stdin open for cancellation. On cancellation
// write Interrupt once before bounded shutdown. Serialize stdout callbacks,
// one JSON line (at most MaxLineBytes) per call. A false return closes
// stdin without answering outstanding permissions, but keep delivering
// stdout through EOF to detect duplicate results. Once Stop reports true after
// a line, stop the process without waiting. Return only after cleanup.
// Report ordinary nonzero exits as codes, reserving errors for transport failures.
type Transport interface {
	Probe(ctx context.Context, args ...string) (path string, stdout []byte, err error)
	Run(ctx context.Context, request Request, stdout func([]byte) bool) (exitCode *int, stderr process.StderrSummary, err error)
}

type Request struct {
	Reply     func() []byte
	Stop      func() bool
	Workspace string
	Args      []string
	Input     []byte
	Interrupt []byte
}

type AskPermission func(context.Context, executor.AttemptKey, string, string) bool

type Adapter struct {
	Ask AskPermission
	// Secrets are values the app removes from a question. Such a question no
	// longer shows what would run, so its call is denied.
	Secrets []string
	// AutoEdit lets edits run without Ask. Nil asks for every edit.
	AutoEdit *AutoEdit
	Level    Level
	// Instructions adds the workspace's CLAUDE.md, or else its AGENTS.md.
	Instructions bool
	// MCP starts the servers of the workspace's .mcp.json.
	MCP bool
	// Servers limits MCP to these servers. Nil starts every one.
	Servers   []string
	Transport Transport
	Model     string
	Effort    string
}

var _ executor.Adapter = Adapter{}

var versionLine = regexp.MustCompile(`^([0-9]+\.[0-9]+\.[0-9]+) \(Claude Code\)$`)

func (a Adapter) Detect(ctx context.Context) (executor.Capabilities, error) {
	var caps executor.Capabilities
	path, out, err := a.Transport.Probe(ctx, "--version")
	if errors.Is(err, executor.ErrCleanup) {
		return caps, executor.ErrCleanup
	}
	if err != nil || path == "" {
		return caps, errors.New("Claude Code executable unavailable")
	}
	match := versionLine.FindStringSubmatch(strings.TrimSpace(string(out)))
	if match == nil {
		return caps, errors.New("unrecognized Claude Code version")
	}
	caps.Executable, caps.Version = path, match[1]
	// Only these builds have observed interrupt exchanges. Receiving a
	// permission request alone does not establish host approval support.
	if caps.Version == "2.1.346" || caps.Version == "2.1.353" {
		caps.Interrupt = executor.Available
	}
	var auth struct{ LoggedIn *bool }
	path, out, err = a.Transport.Probe(ctx, "auth", "status", "--json")
	if errors.Is(err, executor.ErrCleanup) {
		return caps, executor.ErrCleanup
	}
	if err == nil && path == caps.Executable && json.Unmarshal(out, &auth) == nil && auth.LoggedIn != nil {
		caps.Authentication = executor.Unavailable
		if *auth.LoggedIn {
			caps.Authentication = executor.Available
		}
	}
	return caps, nil
}

func (a Adapter) Run(ctx context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := attempt.Key
	if strings.TrimSpace(key.RunID) == "" || strings.TrimSpace(key.StepID) == "" ||
		strings.TrimSpace(key.AttemptID) == "" {
		return errors.New("Claude Code requires a complete attempt identity")
	}
	if attempt.Workspace == "" {
		return errors.New("Claude Code requires an explicit workspace")
	}
	if !utf8.ValidString(attempt.Prompt) {
		return errors.New("invalid UTF-8 prompt")
	}
	if err := adapters.ValidateOptions("claude", a.Model, a.Effort); err != nil {
		return err
	}
	send := func(e executor.Event) {
		e.Key = key
		emit(e)
	}
	note := func(text string) { send(executor.Event{Kind: executor.Activity, Text: text}) }
	// A refusal is a definite failure, so the step can be retried.
	refuse := func(reason string) error {
		send(executor.Event{Kind: executor.Terminal, Result: executor.Result{Status: executor.Failed, Reason: reason}})
		return nil
	}

	baseTools, known := levelTools[a.Level]
	if !known {
		return refuse("Unknown Claude Code level")
	}
	tools := slices.Clone(baseTools)
	if attempt.Ask != nil {
		tools = append(tools, "AskUserQuestion")
	}
	if attempt.Session.From != "" && !executor.ValidSessionID(attempt.Session.From) {
		return refuse("Invalid Claude Code session ID")
	}
	// extra holds the arguments that depend on the workspace and the level.
	var extra, servers []string
	if a.Instructions {
		used := ""
		for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
			data, found, err := projectFile(attempt.Workspace, name)
			if err != nil {
				return refuse(name + " must be a regular UTF-8 file of at most 64 KiB in the workspace")
			}
			if !found {
				continue
			}
			path, remove, err := privateCopy(data)
			if err != nil {
				return refuse(err.Error())
			}
			defer remove()
			used, extra = name, append(extra, "--append-system-prompt-file", path)
			break
		}
		if used == "" {
			note("Project instructions: the workspace has no CLAUDE.md or AGENTS.md")
		} else {
			note("Project instructions: " + used)
		}
	}
	if a.MCP {
		data, defined, err := projectServers(attempt.Workspace)
		servers = slices.Sorted(maps.Keys(defined))
		var missing []string
		if err == nil && a.Servers != nil {
			data, servers, missing, err = onlyServers(defined, a.Servers)
		}
		if err != nil {
			return refuse(".mcp.json must be a readable server list of at most 64 KiB in the workspace")
		}
		if len(missing) > 0 {
			note("MCP servers left out, not in .mcp.json: " + adapters.QuoteList(missing))
		}
		// Everything below goes by the servers that are really passed.
		if len(servers) > 0 {
			path, remove, err := privateCopy(data)
			if err != nil {
				return refuse(err.Error())
			}
			defer remove()
			extra = append(extra, "--mcp-config", path)
		}
	}
	// Such a message runs an MCP prompt without a question, in spite of
	// --disable-slash-commands.
	if len(servers) > 0 && strings.HasPrefix(strings.TrimSpace(attempt.Prompt), "/") {
		return refuse(`A prompt that starts with "/" would run an MCP server command without a question`)
	}
	asks := a.Level == WorkspaceWrite || a.Level == RunCommands || len(servers) > 0
	if asks && a.Ask == nil {
		return refuse("Claude Code approvals are unavailable")
	}

	args := []string{"-p"}
	// Safe mode ignores an MCP file. Restricted mode still keeps the user's and
	// the project's instructions, settings, skills, plugins and servers out.
	if len(servers) == 0 {
		args = append(args, "--safe-mode")
	}
	args = append(args,
		"--restricted", "--strict-mcp-config", "--disable-slash-commands",
	)
	if !attempt.Session.Keep {
		args = append(args, "--no-session-persistence")
	}
	args = append(args,
		"--verbose", "--input-format", "stream-json",
		"--output-format", "stream-json", "--include-partial-messages",
		"--permission-mode", "manual", "--permission-prompts", "host", "--permission-prompt-tool", "stdio",
	)
	if attempt.Session.From != "" {
		args = append(args, "--resume", attempt.Session.From, "--fork-session")
	}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	if a.Effort != "" {
		args = append(args, "--effort", a.Effort)
	}
	args = append(args, extra...)
	if slices.Contains(tools, "Bash") {
		args = append(args, "--settings", askBash)
	}
	args = append(args, "--tools", strings.Join(tools, ","))

	prompt, _ := json.Marshal(attempt.Prompt)
	req := Request{
		Workspace: attempt.Workspace,
		Args:      args,
		Input:     []byte(`{"type":"user","message":{"role":"user","content":` + string(prompt) + "}}\n"),
		Interrupt: []byte(`{"type":"control_request","request_id":"stop-1","request":{"subtype":"interrupt"}}` + "\n"),
	}
	stream := turn{ctx: ctx, send: send, tools: tools, servers: servers, keep: attempt.Session.Keep, from: attempt.Session.From}
	req.Stop = func() bool { return stream.refused != "" }
	if a.Ask != nil || attempt.Ask != nil || len(tools) > 0 {
		stream.permission = func(f frame) []byte {
			tool := f.Request.Tool
			if tool == "AskUserQuestion" && attempt.Ask != nil {
				return stream.answerQuestion(ctx, attempt, f)
			}
			switch builtIn := slices.Contains(tools, tool); {
			case tool == "Bash" && builtIn, strings.HasPrefix(tool, "mcp__") && len(servers) > 0:
				return question(ctx, attempt, f, a.Ask, a.Secrets, servers, func(why string) { note("Denied without asking: " + why) })
			case builtIn:
				return permissionReply(ctx, attempt, f, a.Ask,
					func(rel string) bool { return a.AutoEdit.mustAsk(attempt.Workspace, rel) },
					func(edit string) { note("Allowed without asking: " + edit) })
			}
			return response(f.RequestID, denial())
		}
		req.Reply = func() []byte {
			reply := stream.reply
			stream.reply = nil
			return reply
		}
	}
	code, stderr, err := a.Transport.Run(ctx, req, stream.consume)
	if text := stderr.Text(); text != "" {
		send(executor.Event{Kind: executor.Diagnostic, Text: text})
	}
	if code != nil {
		exit := *code
		send(executor.Event{Kind: executor.ProcessExited, ExitCode: &exit})
	}
	if errors.Is(err, executor.ErrCleanup) {
		return executor.ErrCleanup
	}
	if stream.refused != "" {
		return refuse(stream.refused)
	}
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return ctx.Err()
		}
		return errors.New("Claude Code transport failed")
	}
	if stream.invalid {
		return errors.New("invalid Claude Code event stream")
	}
	if ctx.Err() != nil && (code == nil || stream.result == nil) {
		return ctx.Err()
	}
	if code == nil {
		return errors.New("Claude Code exit unconfirmed")
	}
	// No first frame means no model request was made.
	if stream.session == "" {
		if stream.failure != "" && attempt.ProviderError != nil {
			attempt.ProviderError(stream.failure)
		} else {
			stderr.ReportError(attempt.ProviderError)
		}
		return refuse(missingStart)
	}
	if stream.result == nil {
		stderr.ReportError(attempt.ProviderError)
		return errors.New("Claude Code terminal result missing")
	}
	if stream.failure != "" && attempt.ProviderError != nil {
		attempt.ProviderError(stream.failure)
	} else if *code != 0 && !stream.denied && !stream.blocked {
		stderr.ReportError(attempt.ProviderError)
	}
	send(executor.Event{Kind: executor.Terminal, Result: stream.outcome(*code)})
	return nil
}
