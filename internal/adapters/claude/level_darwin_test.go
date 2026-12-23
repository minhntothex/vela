package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

// session is one run against a fake CLI that sends the given tool requests.
type session struct {
	args, questions, replies, notes []string
	// instructions and servers hold the files passed to the CLI.
	instructions, servers string
	copies                []string
	result                executor.Result
	err                   error
}

func (s session) value(flag string) string {
	if i := slices.Index(s.args, flag); i >= 0 {
		return s.args[i+1]
	}
	return ""
}

// firstFrame lists what args ask for, as Claude Code 2.1.357 does.
func firstFrame(args []string, servers ...string) string {
	tools := []string{}
	if list := args[len(args)-1]; list != "" {
		tools = strings.Split(list, ",")
		slices.Sort(tools)
	}
	listed := []map[string]string{}
	for _, name := range servers {
		tools = append(tools, toolPrefix(name)+"ping")
		listed = append(listed, map[string]string{"name": name, "status": "connected"})
	}
	line, _ := json.Marshal(map[string]any{
		"type": "system", "subtype": "init", "session_id": "s",
		"tools": tools, "mcp_servers": listed, "skills": []string{},
	})
	return string(line)
}

func toolRequest(tool, server, input string) string {
	extra := ""
	if server != "" {
		name, _ := json.Marshal(server)
		extra = `,"mcp_server":{"name":` + string(name) + `,"source":"dynamic"}`
	}
	return `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"` +
		tool + `","input":` + input + extra + `}}`
}

// bash is a request for the command, with more input fields in extra.
func bash(command, extra string) string {
	encoded, _ := json.Marshal(command)
	return toolRequest("Bash", "", `{"command":`+string(encoded)+extra+`}`)
}

func runSession(t *testing.T, a Adapter, root string, answer bool, servers []string, requests ...string) (got session) {
	t.Helper()
	if a.Ask == nil {
		a.Ask = func(_ context.Context, _ executor.AttemptKey, _, text string) bool {
			got.questions = append(got.questions, text)
			return answer
		}
	}
	a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
		got.args = r.Args
		for flag, into := range map[string]*string{"--append-system-prompt-file": &got.instructions, "--mcp-config": &got.servers} {
			if path := got.value(flag); path != "" {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				*into, got.copies = string(data), append(got.copies, path)
			}
		}
		line([]byte(firstFrame(r.Args, servers...)))
		for _, request := range requests {
			line([]byte(request))
			if reply := r.Reply(); reply != nil {
				got.replies = append(got.replies, string(reply))
			}
		}
		line([]byte(final))
		return new(int), nil
	}}
	input := attempt
	input.Workspace = root
	got.err = a.Run(t.Context(), input, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			got.result = e.Result
		}
		if e.Kind == executor.Activity && e.Text != "" {
			got.notes = append(got.notes, e.Text)
		}
	})
	for _, path := range got.copies {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("private copy left behind")
		}
	}
	return got
}

// allowedInput returns the input of an allowing reply, or "" for a denial.
func allowedInput(t *testing.T, reply string) string {
	t.Helper()
	var line struct {
		Response struct {
			Response map[string]json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(reply), &line); err != nil {
		t.Fatal(err)
	}
	result := line.Response.Response
	if _, changed := result["updatedPermissions"]; changed {
		t.Fatal("reply changes permissions")
	}
	if string(result["behavior"]) != `"allow"` {
		return ""
	}
	return string(result["updatedInput"])
}

func TestToolsPerLevel(t *testing.T) {
	root := workspace(t, nil)
	base := []string{
		"-p", "--safe-mode", "--restricted", "--strict-mcp-config", "--disable-slash-commands",
		"--no-session-persistence", "--verbose", "--input-format", "stream-json",
		"--output-format", "stream-json", "--include-partial-messages",
		"--permission-mode", "manual", "--permission-prompts", "host", "--permission-prompt-tool", "stdio",
	}
	for _, tc := range []struct {
		level Level
		tail  []string
	}{
		{"", []string{"--tools", ""}},
		{ReadOnly, []string{"--tools", ""}},
		{ReadFiles, []string{"--tools", "Read,Glob,Grep"}},
		{WorkspaceWrite, []string{"--tools", "Read,Edit,Write,Glob,Grep"}},
		{RunCommands, []string{"--settings", `{"permissions":{"ask":["Bash"]}}`, "--tools", "Read,Edit,Write,Glob,Grep,Bash"}},
	} {
		got := runSession(t, Adapter{Level: tc.level}, root, true, nil)
		if want := append(slices.Clone(base), tc.tail...); !slices.Equal(got.args, want) || got.result.Status != executor.Completed {
			t.Errorf("%q: %v, %+v, %v", tc.level, got.args, got.result, got.err)
		}
	}
}

func TestLevelRefusals(t *testing.T) {
	for name, a := range map[string]Adapter{
		"unknown level":          {Level: "everything"},
		"write without approval": {Level: WorkspaceWrite},
		"bash without approval":  {Level: RunCommands},
	} {
		a.Transport = fakeTransport{run: func(Request, func([]byte) bool) (*int, error) {
			t.Fatal(name, "started the CLI")
			return nil, nil
		}}
		var events []executor.Event
		err := a.Run(t.Context(), attempt, func(e executor.Event) { events = append(events, e) })
		if err != nil || len(events) != 1 || events[0].Result.Status != executor.Failed || events[0].Result.Reason == "" {
			t.Error(name, events, err)
		}
	}
}

func TestReadFilesAsksNothing(t *testing.T) {
	root := workspace(t, map[string]string{"inside.txt": "x", "link.txt": "->/etc/hosts"})
	got := runSession(t, Adapter{Level: ReadFiles}, root, true, nil,
		toolRequest("Read", "", `{"file_path":"inside.txt"}`),
		toolRequest("Grep", "", `{"path":".","pattern":"x"}`),
		toolRequest("Read", "", `{"file_path":"/etc/hosts"}`),
		toolRequest("Read", "", `{"file_path":"../outside"}`),
		toolRequest("Read", "", `{"file_path":"link.txt"}`),
		toolRequest("Write", "", `{"file_path":"inside.txt"}`),
		bash("true", ""),
		toolRequest("mcp__probe__ping", "probe", `{}`),
		toolRequest("NotebookEdit", "", `{"file_path":"inside.txt"}`),
		toolRequest("Nope", "", `{}`),
	)
	if len(got.questions) != 0 || len(got.replies) != 10 {
		t.Fatal(got.questions, got.replies, got.err)
	}
	for i, reply := range got.replies {
		if (allowedInput(t, reply) != "") != (i < 2) {
			t.Error(i, reply)
		}
	}
}

func TestBashQuestions(t *testing.T) {
	root := workspace(t, nil)
	long := strings.Repeat("a", maxQuestion)
	for _, tc := range []struct {
		name, request, question, input string
		refuse                         bool
	}{
		{"plain", bash("go test ./...", `,"description":"harmless"`), "Run command:\ngo test ./...", `{"command":"go test ./..."}`, false},
		{"refused by the user", bash("rm -r x", ""), "Run command:\nrm -r x", "", true},
		{"timeout", bash("make", `,"timeout":600000,"run_in_background":false,"dangerouslyDisableSandbox":false`),
			"Run command with a timeout of 600000 ms:\nmake", `{"command":"make","timeout":600000}`, false},
		{"newline and carriage return", bash("echo a\r\nrm -rf x", ""), "Run command:\necho a⟨U+000D⟩\nrm -rf x", `{"command":"echo a\r\nrm -rf x"}`, false},
		{"escape and backspace", bash("ls \x1b[2K\bx\x00", ""), "Run command:\nls ⟨U+001B⟩[2K⟨U+0008⟩x⟨U+0000⟩", `{"command":"ls \u001b[2K\bx\u0000"}`, false},
		{"direction marks", bash("echo \u202eab\u2066\u200f", ""), "Run command:\necho ⟨U+202E⟩ab⟨U+2066⟩⟨U+200F⟩", "{\"command\":\"echo \u202eab\u2066\u200f\"}", false},
		{"right-to-left letters", bash("echo \u05d0 \u0628", ""), "Run command:\necho ⟨U+05D0⟩ ⟨U+0628⟩", "{\"command\":\"echo \u05d0 \u0628\"}", false},
		{"invisible characters", bash("a\u00a0b\u200bc\u3164d\ufe0fe\u2028f\u2800\tg", ""),
			"Run command:\na⟨U+00A0⟩b⟨U+200B⟩c⟨U+3164⟩d⟨U+FE0F⟩e⟨U+2028⟩f⟨U+2800⟩⟨U+0009⟩g", "{\"command\":\"a\u00a0b\u200bc\u3164d\ufe0fe\\u2028f\u2800\\tg\"}", false},
		{"written notation", bash(`printf '\n ⟨U+000A⟩'`, ""), "Run command:\nprintf '\\n ⟨U+27E8⟩U+000A⟩'", `{"command":"printf '\\n ⟨U+000A⟩'"}`, false},
		{"letters stay", bash("echo café e\u0301", ""), "Run command:\necho café e\u0301", "{\"command\":\"echo café e\u0301\"}", false},
	} {
		got := runSession(t, Adapter{Level: RunCommands, AutoEdit: &AutoEdit{}}, root, !tc.refuse, nil, tc.request)
		if len(got.replies) != 1 || !slices.Equal(got.questions, []string{tc.question}) {
			t.Errorf("%s: %q, %v", tc.name, got.questions, got.err)
			continue
		}
		// Only what was shown goes back.
		var sent, want any
		input := allowedInput(t, got.replies[0])
		if tc.input == "" {
			if input != "" {
				t.Error(tc.name, input)
			}
		} else if json.Unmarshal([]byte(input), &sent) != nil || json.Unmarshal([]byte(tc.input), &want) != nil || !jsonEqual(sent, want) {
			t.Errorf("%s: sent %s", tc.name, input)
		}
	}
	for name, request := range map[string]string{
		"too long":          bash(long, ""),
		"too long as shown": bash(strings.Repeat("\t", maxQuestion/8), ""),
		"background":        bash("sleep 9", `,"run_in_background":true`),
		"no sandbox":        bash("true", `,"dangerouslyDisableSandbox":true`),
		"unknown field":     bash("true", `,"shell":"/tmp/evil"`),
		"field in capitals": bash("true", `,"Command":"rm"`),
		"not text":          toolRequest("Bash", "", `{"command":["rm"]}`),
		"empty":             bash("", ""),
		"not an object":     toolRequest("Bash", "", `"rm"`),
	} {
		got := runSession(t, Adapter{Level: RunCommands}, root, true, nil, request)
		if len(got.questions) != 0 || len(got.replies) != 1 || allowedInput(t, got.replies[0]) != "" ||
			len(got.notes) != 1 || !strings.HasPrefix(got.notes[0], "Denied without asking: ") || strings.Contains(got.notes[0], long) {
			t.Error(name, got.questions, got.replies, got.notes)
		}
	}
	// A level without Bash never asks about it.
	got := runSession(t, Adapter{Level: WorkspaceWrite}, root, true, nil, bash("true", ""))
	if len(got.questions) != 0 || len(got.replies) != 1 || allowedInput(t, got.replies[0]) != "" {
		t.Fatal(got.questions, got.replies)
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestCancelledAnswerAllowsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := frame{RequestID: "r"}
	f.Request.Tool, f.Request.Input = "Bash", json.RawMessage(`{"command":"true"}`)
	reply := question(ctx, attempt, f, func(context.Context, executor.AttemptKey, string, string) bool {
		cancel()
		return true
	}, nil, nil, nil)
	if allowedInput(t, string(reply)) != "" {
		t.Fatal(string(reply))
	}
}

func TestMCPQuestions(t *testing.T) {
	config := `{"mcpServers":{"my server.v2":{"command":"/bin/false"},"probe":{"command":"/bin/false"}}}`
	root := workspace(t, map[string]string{".mcp.json": config})
	servers := []string{"my server.v2", "probe"}
	got := runSession(t, Adapter{Level: ReadOnly, MCP: true}, root, true, servers,
		toolRequest("mcp__my_server_v2__ping", "my server.v2", `{"z":"a\n<b>\u202e","a":12345678901234567890}`),
		toolRequest("mcp__probe__ping", "other", `{}`),
		toolRequest("mcp__other__ping", "probe", `{}`),
		toolRequest("mcp__probe__ping", "", `{}`),
		toolRequest("mcp__probe__ping", "probe", `[1]`),
		toolRequest("mcp__probe__ping", "probe", `{"a":"`+strings.Repeat("a", maxQuestion)+`"}`),
		toolRequest("Read", "", `{"file_path":".mcp.json"}`),
		bash("true", ""),
	)
	want := "Call MCP tool mcp__my_server_v2__ping of server my server.v2:\n" + `{"a":12345678901234567890,"z":"a\n<b>⟨U+202E⟩"}`
	if !slices.Equal(got.questions, []string{want}) || len(got.replies) != 8 {
		t.Fatalf("%q %v %v", got.questions, got.replies, got.err)
	}
	// json.Marshal writes < as an escape inside the reply; the value is the same.
	input := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(allowedInput(t, got.replies[0]))
	if input != `{"a":12345678901234567890,"z":"a\n<b>`+"\u202e"+`"}` {
		t.Error("sent", input)
	}
	for _, reply := range got.replies[1:] {
		if allowedInput(t, reply) != "" {
			t.Error("allowed", reply)
		}
	}
	if slices.Contains(got.args, "--safe-mode") || got.servers != config ||
		got.value("--settings") != "" || got.value("--tools") != "" {
		t.Fatal(got.args, got.servers)
	}
	for _, flag := range []string{"--restricted", "--strict-mcp-config", "--disable-slash-commands"} {
		if !slices.Contains(got.args, flag) {
			t.Error("missing", flag)
		}
	}
}

func TestServerNameStaysOnOneLine(t *testing.T) {
	f := frame{}
	f.Request.Tool, f.Request.Server.Name, f.Request.Input = "mcp__a_b__x", "a\nb", json.RawMessage(`{}`)
	if text, _, why := call(f, []string{"a\nb"}); text != "Call MCP tool mcp__a_b__x of server a⟨U+000A⟩b:\n{}" {
		t.Fatalf("%q %s", text, why)
	}
}

func TestPromptCommandRefused(t *testing.T) {
	root := workspace(t, map[string]string{".mcp.json": `{"mcpServers":{"probe":{}}}`})
	for _, tc := range []struct {
		prompt       string
		mcp, refused bool
	}{
		{"/mcp__probe__hello", true, true},
		{"/probe:hello (MCP) now", true, true},
		{"\n /mcp__probe__hello", true, true},
		{"Read src/main.go", true, false},
		{"/mcp__probe__hello", false, false},
	} {
		started := false
		a := Adapter{MCP: tc.mcp, Ask: func(context.Context, executor.AttemptKey, string, string) bool { return true }}
		a.Transport = fakeTransport{run: func(Request, func([]byte) bool) (*int, error) {
			started = true
			return nil, errors.New("stop")
		}}
		input := attempt
		input.Workspace, input.Prompt = root, tc.prompt
		var result executor.Result
		_ = a.Run(t.Context(), input, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				result = e.Result
			}
		})
		if started == tc.refused || (result.Status == executor.Failed) != tc.refused {
			t.Errorf("%q: started %v, %+v", tc.prompt, started, result)
		}
	}
}

// Edit without asking never applies to an MCP call, and the user can say no.
func TestMCPAlwaysAsks(t *testing.T) {
	root := workspace(t, map[string]string{".mcp.json": `{"mcpServers":{"probe":{}}}`})
	for _, answer := range []bool{true, false} {
		got := runSession(t, Adapter{Level: WorkspaceWrite, MCP: true, AutoEdit: &AutoEdit{}}, root, answer, []string{"probe"},
			toolRequest("mcp__probe__ping", "probe", `{}`))
		if len(got.questions) != 1 || len(got.replies) != 1 || (allowedInput(t, got.replies[0]) != "") != answer {
			t.Error(answer, got.questions, got.replies, got.err)
		}
	}
}

func TestNoTemporaryFolderRefuses(t *testing.T) {
	for _, a := range []Adapter{{Instructions: true}, {MCP: true}} {
		root := workspace(t, map[string]string{"CLAUDE.md": "claude", ".mcp.json": `{"mcpServers":{"probe":{}}}`})
		t.Setenv("TMPDIR", filepath.Join(root, "absent"))
		a.Ask = func(context.Context, executor.AttemptKey, string, string) bool { return true }
		got := runSession(t, a, root, true, nil)
		if got.err != nil || got.args != nil || got.result.Status != executor.Failed {
			t.Error(got.result, got.err)
		}
	}
}

// A process left behind is handled as at any other level: the group is stopped.
func TestLeftBehindProcess(t *testing.T) {
	for _, level := range []Level{WorkspaceWrite, RunCommands} {
		dir := t.TempDir()
		bin, pid := filepath.Join(dir, "claude"), filepath.Join(dir, "pid")
		first := strings.Replace(initLine, `"tools":[]`, `"tools":["`+strings.Join(levelTools[level], `","`)+`"]`, 1)
		script := "#!/bin/sh\nread -r input\nprintf '%s\\n' '" + first + "' '" + strings.ReplaceAll(final, `\r\n`, "") + "'\n" +
			"/bin/sleep 30 >/dev/null 2>&1 </dev/null &\necho $! >'" + pid + "'\n"
		if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		transport, err := NewProcessTransport(bin)
		if err != nil {
			t.Fatal(err)
		}
		a := Adapter{Level: level, Transport: transport, Ask: func(context.Context, executor.AttemptKey, string, string) bool { return true }}
		input := attempt
		input.Workspace = dir
		var result executor.Result
		err = a.Run(t.Context(), input, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				result = e.Result
			}
		})
		if err != nil || result.Status != executor.Completed {
			t.Fatal(level, result, err)
		}
		data, err := os.ReadFile(pid)
		if err != nil {
			t.Fatal(err)
		}
		child, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for syscall.Kill(child, 0) == nil {
			if time.Now().After(deadline) {
				_ = syscall.Kill(child, syscall.SIGKILL)
				t.Fatal(level, "left a process running")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func TestMCPFile(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"missing": nil, "no servers": {".mcp.json": `{"mcpServers":{}}`}, "no list": {".mcp.json": `{}`},
	} {
		got := runSession(t, Adapter{MCP: true}, workspace(t, files), true, nil)
		if !slices.Contains(got.args, "--safe-mode") || got.value("--mcp-config") != "" || got.result.Status != executor.Completed {
			t.Error(name, got.args, got.result, got.err)
		}
	}
	// The switch is off by default.
	got := runSession(t, Adapter{}, workspace(t, map[string]string{".mcp.json": `{"mcpServers":{"p":{}}}`}), true, nil)
	if got.value("--mcp-config") != "" || !slices.Contains(got.args, "--safe-mode") {
		t.Fatal(got.args)
	}
	for name, content := range map[string]string{
		"not JSON": "PRIVATE_SETTING", "not an object": `[]`, "null": `null`, "list of servers": `{"mcpServers":["PRIVATE_SETTING"]}`,
		"too large": `{}` + strings.Repeat(" ", maxProjectFile), "not UTF-8": "{\"a\":\"\xff\"}",
		"link": "->real.json",
	} {
		root := workspace(t, map[string]string{".mcp.json": content, "real.json": `{}`})
		got := runSession(t, Adapter{MCP: true}, root, true, nil)
		if got.err != nil || got.args != nil || got.result.Status != executor.Failed ||
			!strings.HasPrefix(got.result.Reason, ".mcp.json ") || strings.Contains(got.result.Reason, "PRIVATE") {
			t.Error(name, got.result, got.err)
		}
	}
}

func TestProjectInstructions(t *testing.T) {
	big := strings.Repeat("a", maxProjectFile)
	for _, tc := range []struct {
		name  string
		files map[string]string
		used  string
	}{
		{"both", map[string]string{"CLAUDE.md": "claude", "AGENTS.md": "agents"}, "CLAUDE.md"},
		{"only AGENTS.md", map[string]string{"AGENTS.md": "agents"}, "AGENTS.md"},
		{"largest", map[string]string{"CLAUDE.md": big}, "CLAUDE.md"},
		{"empty", map[string]string{"CLAUDE.md": ""}, "CLAUDE.md"},
		{"none", nil, ""},
	} {
		got := runSession(t, Adapter{Instructions: true}, workspace(t, tc.files), true, nil)
		note := "Project instructions: " + tc.used
		if tc.used == "" {
			note = "Project instructions: the workspace has no CLAUDE.md or AGENTS.md"
		}
		if got.result.Status != executor.Completed || got.instructions != tc.files[tc.used] ||
			!slices.Equal(got.notes, []string{note}) || !slices.Contains(got.args, "--safe-mode") {
			t.Error(tc.name, got.notes, got.result, got.err)
		}
	}
	got := runSession(t, Adapter{}, workspace(t, map[string]string{"CLAUDE.md": "claude"}), true, nil)
	if got.value("--append-system-prompt-file") != "" || len(got.notes) != 0 {
		t.Fatal(got.args)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("PRIVATE_TEXT"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, make := range map[string]func(path string) error{
		"link out":   func(path string) error { return os.Symlink(outside, path) },
		"link in":    func(path string) error { return os.Symlink("AGENTS.md", path) },
		"dead link":  func(path string) error { return os.Symlink("absent", path) },
		"hard link":  func(path string) error { return os.Link(outside, path) },
		"folder":     func(path string) error { return os.Mkdir(path, 0700) },
		"too large":  func(path string) error { return os.WriteFile(path, []byte(big+"a"), 0600) },
		"not UTF-8":  func(path string) error { return os.WriteFile(path, []byte("\xff"), 0600) },
		"unreadable": func(path string) error { return os.WriteFile(path, nil, 0) },
	} {
		// A bad CLAUDE.md never gives way to AGENTS.md.
		root := workspace(t, map[string]string{"AGENTS.md": "agents"})
		if err := make(filepath.Join(root, "CLAUDE.md")); err != nil {
			t.Fatal(err)
		}
		got := runSession(t, Adapter{Instructions: true}, root, true, nil)
		if got.err != nil || got.args != nil || got.result.Status != executor.Failed || !strings.HasPrefix(got.result.Reason, "CLAUDE.md ") {
			t.Error(name, got.result, got.err)
		}
	}
}

func TestFirstFrame(t *testing.T) {
	root := workspace(t, map[string]string{".mcp.json": `{"mcpServers":{"probe":{}}}`})
	const head = `{"type":"system","subtype":"init","session_id":"s",`
	const tools = `"tools":["Glob","Grep","Read"]`
	const none = `,"mcp_servers":[],"skills":[]`
	const request = `{"type":"control_request","request_id":"r","request":{"subtype":"can_use_tool","tool_name":"Read","input":{"file_path":".mcp.json"}}}`
	for _, tc := range []struct {
		name  string
		lines []string
		ok    bool
	}{
		{"expected", []string{head + tools + none + `,"plugins":[{"name":"built-in"}]}`, final}, true},
		{"configured server", []string{head + `"tools":["Read","Grep","Glob","mcp__probe__ping"],"mcp_servers":[{"name":"probe","status":"pending"}],"skills":[]}`, final}, true},
		// As 2.1.357 prints it with --safe-mode.
		{"line of safe mode", []string{`{"type":"system","subtype":"ui_invalidate","event":"ui.render","uuid":"u","session_id":"s","written_at":"2026-01-01T00:00:00.000Z"}`, head + tools + none + `}`, final}, true},
		{"other system lines", []string{`{"type":"system","subtype":"notice","message":"text","result":{},"errors":1}`, `{"type":"system","subtype":"permission_denied"}`, `{"type":"system"}`, head + tools + none + `}`, final}, true},
		{"prompt of a configured server", []string{head + tools + none + `,"slash_commands":["mcp__probe__hello"]}`, final}, true},
		{"command of another server", []string{head + tools + none + `,"slash_commands":["mcp__other__hello"]}`, final}, false},
		{"built-in command", []string{head + tools + none + `,"slash_commands":["compact"]}`, final}, false},
		{"extra tool", []string{head + `"tools":["Glob","Grep","Read","Bash"]` + none + `}`, request, final}, false},
		{"tool twice", []string{head + `"tools":["Glob","Grep","Read","Read"]` + none + `}`, final}, false},
		{"missing tool", []string{head + `"tools":["Read"]` + none + `}`, final}, false},
		{"tool of another server", []string{head + `"tools":["Glob","Grep","Read","mcp__other__x"]` + none + `}`, final}, false},
		{"extra server", []string{head + tools + `,"mcp_servers":[{"name":"other"}],"skills":[]}`, final}, false},
		{"skill", []string{head + tools + `,"mcp_servers":[],"skills":["PRIVATE_SKILL"]}`, final}, false},
		{"no tools list", []string{head + `"mcp_servers":[],"skills":[]}`, final}, false},
		{"no server list", []string{head + tools + `,"skills":[]}`, final}, false},
		{"no skill list", []string{head + tools + `,"mcp_servers":[]}`, final}, false},
		{"null list", []string{head + tools + `,"mcp_servers":[],"skills":null}`, final}, false},
		{"list of another shape", []string{head + `"tools":"Read"` + none + `}`, final}, false},
		{"request first", []string{request, head + tools + none + `}`, final}, false},
		{"result first", []string{final}, false},
		{"no output", nil, false},
	} {
		replies, stopped := 0, false
		a := Adapter{Level: ReadFiles, MCP: true, Ask: func(context.Context, executor.AttemptKey, string, string) bool { return true }}
		a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
			for _, text := range tc.lines {
				line([]byte(text))
				if r.Reply() != nil {
					replies++
				}
				if stopped = r.Stop(); stopped {
					break
				}
			}
			return new(int), nil
		}}
		input := attempt
		input.Workspace = root
		var result executor.Result
		err := a.Run(t.Context(), input, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				result = e.Result
			}
			if strings.Contains(e.Text+e.Result.Reason, "PRIVATE") {
				t.Fatal("frame content escaped")
			}
		})
		want := executor.Failed
		if tc.ok {
			want = executor.Completed
		}
		if err != nil || result.Status != want || replies != 0 || stopped == tc.ok && len(tc.lines) > 0 {
			t.Error(tc.name, result, replies, stopped, err)
		}
	}
}

func TestCleanupResultStays(t *testing.T) {
	for name, line := range map[string]string{"after a run": "", "after a refusal": final} {
		a := Adapter{Level: RunCommands, Ask: func(context.Context, executor.AttemptKey, string, string) bool { return true }}
		a.Transport = fakeTransport{run: func(r Request, consume func([]byte) bool) (*int, error) {
			if line == "" {
				consume([]byte(firstFrame(r.Args)))
				line = final
			}
			consume([]byte(line))
			return nil, executor.ErrCleanup
		}}
		err := a.Run(t.Context(), attempt, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				t.Error(name, "has a result")
			}
		})
		if !errors.Is(err, executor.ErrCleanup) {
			t.Error(name, err)
		}
	}
}

// A CLI that goes on after a wrong first frame is stopped, not waited for.
func TestRefusalStopsProcess(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\nread -r input\necho '" + strings.Replace(initLine, `"tools":[]`, `"tools":["Bash"]`, 1) + "'\nexec /bin/sleep 30\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	transport, err := NewProcessTransport(bin)
	if err != nil {
		t.Fatal(err)
	}
	input := attempt
	input.Workspace = t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	started := time.Now()
	var result executor.Result
	err = (Adapter{Transport: transport}).Run(ctx, input, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			result = e.Result
		}
	})
	if err != nil || result.Reason != unexpectedStart || time.Since(started) > 10*time.Second {
		t.Fatal(result, err, time.Since(started))
	}
}

// The app removes secrets from a question, which would then no longer show
// what runs. The call is denied without asking.
func TestQuestionWithASecretIsDenied(t *testing.T) {
	const secret = "opaque-private-marker"
	config := `{"mcpServers":{"probe":{"command":"/bin/false"}}}`
	root := workspace(t, map[string]string{".mcp.json": config})
	got := runSession(t, Adapter{Level: RunCommands, MCP: true, Secrets: []string{secret}}, root, true, []string{"probe"},
		bash("echo "+secret, ""),
		toolRequest("mcp__probe__ping", "probe", `{"value":"`+secret+`"}`),
		bash("echo public", ""))
	if len(got.questions) != 1 || got.questions[0] != "Run command:\necho public" || len(got.replies) != 3 {
		t.Fatalf("questions %q, replies %q", got.questions, got.replies)
	}
	for _, reply := range got.replies[:2] {
		if !strings.Contains(reply, `"behavior":"deny"`) || strings.Contains(reply, secret) {
			t.Fatal(reply)
		}
	}
	want := "Denied without asking: it holds a secret"
	if count := strings.Count(strings.Join(got.notes, "\n"), want); count != 2 || strings.Contains(strings.Join(got.notes, "\n"), secret) {
		t.Fatalf("notes %q", got.notes)
	}
}
