package claude

import (
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestSessionFlagsAndOutcomes(t *testing.T) {
	zero := 0
	one := 1
	initFrame := func(id string, tools ...string) string {
		quoted := make([]string, len(tools))
		for i, tool := range tools {
			quoted[i] = `"` + tool + `"`
		}
		return `{"type":"system","subtype":"init","session_id":"` + id + `","tools":[` + strings.Join(quoted, ",") + `],"mcp_servers":[],"skills":[],"slash_commands":[]}`
	}
	okResult := func(id string) string {
		return `{"type":"result","subtype":"success","session_id":"` + id + `","is_error":false,"result":"done","stop_reason":"end_turn"}`
	}

	// 1. Plain (no Keep, no From): args exact, Result.Session empty.
	var plainArgs []string
	a := Adapter{Level: ReadOnly, Transport: fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		plainArgs = slices.Clone(r.Args)
		line([]byte(initFrame("sess-1")))
		line([]byte(okResult("sess-1")))
		return &zero, nil
	}}}
	var term executor.Result
	if err := a.Run(t.Context(), attempt, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	wantPlain := []string{
		"-p", "--safe-mode", "--restricted", "--strict-mcp-config", "--disable-slash-commands",
		"--no-session-persistence", "--verbose", "--input-format", "stream-json",
		"--output-format", "stream-json", "--include-partial-messages",
		"--permission-mode", "manual", "--permission-prompts", "host", "--permission-prompt-tool", "stdio",
		"--tools", "",
	}
	if !slices.Equal(plainArgs, wantPlain) || term.Session != "" {
		t.Fatalf("plain args=%v session=%q", plainArgs, term.Session)
	}

	// 2. Keep only: omits --no-session-persistence, returns Result.Session.
	var keepArgs []string
	attKeep := attempt
	attKeep.Session = executor.Session{Keep: true}
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		keepArgs = slices.Clone(r.Args)
		line([]byte(initFrame("sess-keep-1")))
		line([]byte(okResult("sess-keep-1")))
		return &zero, nil
	}}
	if err := a.Run(t.Context(), attKeep, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(keepArgs, "--no-session-persistence") || slices.Contains(keepArgs, "--resume") || term.Session != "sess-keep-1" {
		t.Fatalf("keep args=%v session=%q", keepArgs, term.Session)
	}

	// 3. Fork only (read-only continuing a writing session): keeps --no-session-persistence, adds --resume + --fork-session, keeps --tools "".
	var forkArgs []string
	attFork := attempt
	attFork.Session = executor.Session{From: "sess-keep-1"}
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		forkArgs = slices.Clone(r.Args)
		line([]byte(initFrame("sess-fork-2")))
		line([]byte(okResult("sess-fork-2")))
		return &zero, nil
	}}
	if err := a.Run(t.Context(), attFork, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(forkArgs, "--no-session-persistence") || !slices.Contains(forkArgs, "--resume") || !slices.Contains(forkArgs, "--fork-session") || term.Session != "" {
		t.Fatalf("fork args=%v session=%q", forkArgs, term.Session)
	}
	toolsIdx := slices.Index(forkArgs, "--tools")
	if toolsIdx < 0 || forkArgs[toolsIdx+1] != "" {
		t.Fatalf("read-only fork tools = %v", forkArgs)
	}

	// 4. Keep + Fork: omits --no-session-persistence, adds --resume + --fork-session, returns new Session.
	attBoth := attempt
	attBoth.Session = executor.Session{Keep: true, From: "sess-keep-1"}
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		forkArgs = slices.Clone(r.Args)
		line([]byte(initFrame("sess-fork-3")))
		line([]byte(okResult("sess-fork-3")))
		return &zero, nil
	}}
	if err := a.Run(t.Context(), attBoth, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(forkArgs, "--no-session-persistence") || term.Session != "sess-fork-3" {
		t.Fatalf("both args=%v session=%q", forkArgs, term.Session)
	}

	// 5. Unknown session: result frame with is_error + num_turns 0 and no init frame -> fixed sentence, never echoes ID.
	a.Transport = fakeTransport{run: func(_ Request, line func([]byte) bool) (*int, error) {
		line([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"errors":["No conversation found with session ID: sess-keep-1"]}`))
		return &one, nil
	}}
	var providerErr string
	attMissing := attFork
	attMissing.ProviderError = func(s string) { providerErr = s }
	if err := a.Run(t.Context(), attMissing, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason != executor.SessionUnavailable || strings.Contains(term.Reason, "sess-keep-1") || providerErr != "" {
		t.Fatalf("unknown session: term=%+v providerErr=%q", term, providerErr)
	}

	// 6. Another failure before init keeps its own message.
	a.Transport = fakeTransport{run: func(_ Request, line func([]byte) bool) (*int, error) {
		line([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,"errors":["Account suspended"]}`))
		return &one, nil
	}}
	if err := a.Run(t.Context(), attMissing, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason == executor.SessionUnavailable || providerErr != "Account suspended" {
		t.Fatalf("other failure: term=%+v providerErr=%q", term, providerErr)
	}

	// 7. Invalid session ID (leading hyphen or space) refused before transport runs.
	for _, bad := range []string{"-bad", "bad id"} {
		ran := false
		a.Transport = fakeTransport{run: func(_ Request, _ func([]byte) bool) (*int, error) {
			ran = true
			return &zero, nil
		}}
		attBad := attempt
		attBad.Session = executor.Session{From: bad}
		if err := a.Run(t.Context(), attBad, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				term = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if ran || term.Status != executor.Failed {
			t.Fatalf("bad session %q: ran=%v term=%+v", bad, ran, term)
		}
	}

	// 8. Same session ID reported again on fork -> fails.
	a.Transport = fakeTransport{run: func(_ Request, line func([]byte) bool) (*int, error) {
		line([]byte(initFrame("sess-keep-1")))
		line([]byte(okResult("sess-keep-1")))
		return &zero, nil
	}}
	if err := a.Run(t.Context(), attFork, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Session != "" {
		t.Fatalf("same session ID: term=%+v", term)
	}
}
