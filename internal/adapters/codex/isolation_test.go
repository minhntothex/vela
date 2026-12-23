package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

const (
	configRead   = `{"id":4,"result":{"config":{},"origins":{}}}`
	emptySources = `{"id":1,"result":{"thread":{"id":"T"},"sandbox":{"type":"readOnly"},"approvalPolicy":"on-request","instructionSources":[]}}`
	noThreads    = `{"id":5,"result":{"data":[],"nextCursor":null}}`
)

func configReply(servers ...string) string {
	named := map[string]any{}
	for _, name := range servers {
		named[name] = map[string]any{"command": "secret", "env": map[string]string{"TOKEN": "secret"}}
	}
	data, _ := json.Marshal(map[string]any{"id": 4, "result": map[string]any{"config": map[string]any{"mcp_servers": named}}})
	return string(data)
}

func listed(name, status string, tools ...string) map[string]any {
	found := map[string]any{}
	for _, tool := range tools {
		found[tool] = map[string]any{"name": tool}
	}
	return map[string]any{"name": name, "tools": found, "runtimeStatus": status}
}

func listReply(id int, next string, servers ...map[string]any) string {
	result := map[string]any{"data": append([]map[string]any{}, servers...)}
	if next != "" {
		result["nextCursor"] = next
	}
	data, _ := json.Marshal(map[string]any{"id": id, "result": result})
	return string(data)
}

func startupNotice(name, status string) string {
	return `{"method":"mcpServer/startupStatus/updated","params":{"threadId":"T","name":"` + name + `","status":"` + status + `"}}`
}

// allOff is the exchange of an adapter with every switch off.
func allOff(config, threadReply string, lists ...string) []string {
	frames := append([]string{initialized, config, threadReply}, lists...)
	return append(frames, started, final, completed)
}

type outcome struct {
	events   []executor.Event
	err      error
	provider []string
	script   *script
}

func exchange(ctx context.Context, t *testing.T, a Adapter, at executor.Attempt, s *script) outcome {
	t.Helper()
	out := outcome{script: s}
	a.Transport = &transport{session: s}
	at.ProviderError = func(text string) { out.provider = append(out.provider, text) }
	out.err = a.Run(ctx, at, func(e executor.Event) { out.events = append(out.events, e) })
	if !s.closed {
		t.Fatal("session left open")
	}
	return out
}

func (o outcome) methods() (methods []string) {
	for _, f := range o.script.sent {
		if f.Method != nil {
			methods = append(methods, *f.Method)
		}
	}
	return methods
}

func (o outcome) params(t *testing.T, method string) (all []map[string]any) {
	t.Helper()
	for _, f := range o.script.sent {
		if f.Method != nil && *f.Method == method {
			var params map[string]any
			if err := json.Unmarshal(f.Params, &params); err != nil {
				t.Fatal(err)
			}
			all = append(all, params)
		}
	}
	return all
}

func (o outcome) completed(t *testing.T) {
	t.Helper()
	if o.err != nil || len(o.events) != 1 || o.events[0].Result.Status != executor.Completed {
		t.Fatalf("turn did not run: %v %+v", o.err, o.events)
	}
}

// refused requires a definite failure that never reached the turn.
func (o outcome) refused(t *testing.T, want refusal) {
	t.Helper()
	result := executor.Result{Status: executor.Failed, Reason: string(want)}
	if o.err != nil || len(o.events) != 1 || o.events[0].Kind != executor.Terminal || o.events[0].Result != result {
		t.Fatalf("want refusal %q, got %v %+v", want, o.err, o.events)
	}
	if slices.Contains(o.methods(), "turn/start") || len(o.provider) != 0 {
		t.Fatalf("refusal sent a turn or a provider text: %v %v", o.methods(), o.provider)
	}
	if strings.Contains(o.events[0].Result.Reason, "secret") {
		t.Fatal("reason holds a setting")
	}
}

func decoded(t *testing.T, text string) (value map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestSwitches(t *testing.T) {
	const (
		docs      = `"project_doc_max_bytes":0,`
		skills    = `"skills":{"include_instructions":false,"bundled":{"enabled":false}},`
		mcpOff    = `"features":{"hooks":false,"plugins":false,"apps":false,"computer_use":false,"browser_use":false},"mcp_servers":{"tool":{"enabled":false}}`
		mcpOn     = `"features":{"hooks":false}`
		turnOff   = "config/read thread/start mcpServerStatus/list"
		leaveAsIs = "thread/start"
	)
	for name, tc := range map[string]struct {
		adapter Adapter
		config  string
		methods string
	}{
		"all off":           {Adapter{}, docs + skills + mcpOff, turnOff},
		"instructions only": {Adapter{ProjectInstructions: true}, skills + mcpOff, turnOff},
		"servers only":      {Adapter{MCPServers: true}, docs + skills + mcpOn, leaveAsIs},
		"skills only":       {Adapter{Skills: true}, docs + mcpOff, turnOff},
		"all on":            {Adapter{ProjectInstructions: true, MCPServers: true, Skills: true}, mcpOn, leaveAsIs},
	} {
		for _, write := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				tc.adapter.WorkspaceWrite = write
				threadReply, frames := emptySources, []string{}
				if strings.HasPrefix(tc.methods, "config/read") {
					frames = allOff(configReply("tool"), threadReply, listReply(5, "", listed("tool", "disabled")))
				} else {
					frames = []string{initialized, threadReply, started, final, completed}
				}
				o := exchange(t.Context(), t, tc.adapter, attempt(t), &script{frames: frames})
				o.completed(t)
				if got, want := strings.Join(o.methods(), " "), "initialize initialized "+tc.methods+" turn/start"; got != want {
					t.Fatalf("methods %q, want %q", got, want)
				}
				thread := o.params(t, "thread/start")[0]
				if got, want := thread["config"], decoded(t, "{"+tc.config+"}"); !reflect.DeepEqual(got, want) {
					t.Fatalf("config %v, want %v", got, want)
				}
				// Never a writable thread: Codex would trust the project for it.
				if thread["sandbox"] != "read-only" {
					t.Fatalf("thread sandbox %v", thread["sandbox"])
				}
				if policy := o.params(t, "turn/start")[0]["sandboxPolicy"]; (policy != nil) != write {
					t.Fatalf("turn policy %v", policy)
				}
			})
		}
	}
}

func TestServerNames(t *testing.T) {
	names := []string{"a.b", "c d", `q"x`, `it's`, "node_repl"}
	listedOff := make([]map[string]any, len(names))
	for i, name := range names {
		listedOff[i] = listed(name, "disabled")
	}
	a := attempt(t)
	o := exchange(t.Context(), t, Adapter{}, a, &script{frames: allOff(configReply(names...), emptySources, listReply(5, "", listedOff...))})
	o.completed(t)
	if read := o.params(t, "config/read")[0]; read["cwd"] != a.Workspace {
		t.Fatalf("configuration read for %v", read["cwd"])
	}
	servers := o.params(t, "thread/start")[0]["config"].(map[string]any)["mcp_servers"].(map[string]any)
	if len(servers) != len(names) {
		t.Fatalf("servers %v", servers)
	}
	for _, name := range names {
		if !reflect.DeepEqual(servers[name], map[string]any{"enabled": false}) {
			t.Fatalf("%q was not turned off: %v", name, servers[name])
		}
	}
	for _, f := range o.script.sent {
		if strings.Contains(string(f.Params), "secret") {
			t.Fatal("a server setting was sent back")
		}
	}
}

func TestNoServersConfigured(t *testing.T) {
	for _, config := range []string{configRead, `{"id":4,"result":{"config":{"mcp_servers":{}}}}`, `{"id":4,"result":{"config":{"mcp_servers":null}}}`} {
		o := exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: allOff(config, emptySources, noThreads)})
		o.completed(t)
		if _, sent := o.params(t, "thread/start")[0]["config"].(map[string]any)["mcp_servers"]; sent {
			t.Fatal("sent an empty server table")
		}
	}
}

func TestServerList(t *testing.T) {
	disabled := listed("tool", "disabled")
	plugin := listed("plugin-server", "disabled")
	plugin["pluginId"] = "bundle"
	noStatus := listed("tool", "disabled")
	delete(noStatus, "runtimeStatus")
	noTools := listed("tool", "disabled")
	delete(noTools, "tools")
	config := configReply("tool")

	o := exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: allOff(config, emptySources,
		listReply(5, "two", disabled), listReply(6, "", disabled))})
	o.completed(t)
	if pages := o.params(t, "mcpServerStatus/list"); len(pages) != 2 || pages[0]["cursor"] != nil ||
		pages[1]["cursor"] != "two" || pages[1]["threadId"] != "T" || string(o.script.sent[4].ID) == string(o.script.sent[5].ID) {
		t.Fatalf("pages %v", pages)
	}

	var endless []string
	for page := range maxServerPages {
		endless = append(endless, listReply(5+page, strings.Repeat("x", page+1)))
	}
	for name, tc := range map[string]struct {
		lists []string
		want  refusal
	}{
		"a server from a plugin":   {[]string{listReply(5, "", disabled, plugin)}, serverLeft},
		"a server nobody named":    {[]string{listReply(5, "", listed("other", "disabled"))}, serverLeft},
		"a server with tools":      {[]string{listReply(5, "", listed("tool", "disabled", "ping"))}, serverLeft},
		"a server still starting":  {[]string{listReply(5, "", listed("tool", "starting"))}, serverLeft},
		"a connected server":       {[]string{listReply(5, "", listed("tool", "connected"))}, serverLeft},
		"a failed server":          {[]string{listReply(5, "", listed("tool", "failed"))}, serverLeft},
		"a list without status":    {[]string{listReply(5, "", noStatus)}, serverLeft},
		"a list without tools":     {[]string{listReply(5, "", noTools)}, noThreadList},
		"a notice before the list": {[]string{startupNotice("late", "starting"), listReply(5, "", disabled)}, serverLeft},
		"a failed start notice":    {[]string{startupNotice("tool", "failed"), listReply(5, "", disabled)}, serverLeft},
		"a notice between pages":   {[]string{listReply(5, "two", disabled), startupNotice("late", "ready"), listReply(6, "")}, serverLeft},
		"a second page":            {[]string{listReply(5, "two", disabled), listReply(6, "", listed("tool", "connected", "ping"))}, serverLeft},
		"a repeated cursor":        {[]string{listReply(5, "two"), listReply(6, "two")}, noThreadList},
		"pages without end":        {endless, noThreadList},
		"an error":                 {[]string{`{"id":5,"error":{"code":-32601,"message":"secret"}}`}, noThreadList},
		"no data":                  {[]string{`{"id":5,"result":{}}`}, noThreadList},
		"data of another shape":    {[]string{`{"id":5,"result":{"data":"secret"}}`}, noThreadList},
		"an oversized list":        {[]string{`{"id":5,"result":{"data":[],"pad":"` + strings.Repeat("x", MaxFrameBytes) + `"}}`}, noThreadList},
		"a broken frame":           {[]string{`{"id":5,`}, noThreadList},
		"a lost connection":        {nil, noThreadList},
	} {
		t.Run(name, func(t *testing.T) {
			frames := append([]string{initialized, config, emptySources}, tc.lists...)
			exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: frames}).refused(t, tc.want)
		})
	}

	t.Run("a notice before the thread reply", func(t *testing.T) {
		s := &script{frames: []string{initialized, config, startupNotice("tool", "starting"), emptySources, listReply(5, "", disabled)}}
		exchange(t.Context(), t, Adapter{}, attempt(t), s).refused(t, serverLeft)
	})
	t.Run("servers on", func(t *testing.T) {
		s := &script{frames: []string{initialized, startupNotice("tool", "starting"), emptySources, started, final, completed}}
		exchange(t.Context(), t, Adapter{MCPServers: true}, attempt(t), s).completed(t)
	})
}

func TestConfigurationReply(t *testing.T) {
	large := `{"id":4,"result":{"config":{},"pad":"` + strings.Repeat("x", MaxFrameBytes) + `"}}`
	exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: allOff(large, emptySources, noThreads)}).completed(t)

	for name, reply := range map[string]string{
		"a missing method":  `{"id":4,"error":{"code":-32601,"message":"secret"}}`,
		"no config":         `{"id":4,"result":{"origins":{}}}`,
		"a null config":     `{"id":4,"result":{"config":null}}`,
		"servers as a list": `{"id":4,"result":{"config":{"mcp_servers":["secret"]}}}`,
		"a server as text":  `{"id":4,"result":{"config":{"mcp_servers":{"tool":"secret"}}}}`,
		"another shape":     `{"id":4,"result":[]}`,
		"an oversized one":  `{"id":4,"result":{"config":{},"pad":"` + strings.Repeat("x", maxConfigBytes) + `"}}`,
		"a broken frame":    `{"id":4,`,
		"a lost connection": "",
	} {
		t.Run(name, func(t *testing.T) {
			frames := []string{initialized}
			if reply != "" {
				frames = append(frames, reply)
			}
			o := exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: frames})
			o.refused(t, noServerList)
			if slices.Contains(o.methods(), "thread/start") {
				t.Fatal("started a thread")
			}
		})
	}
}

func TestRejectedThread(t *testing.T) {
	s := &script{frames: []string{initialized, configRead, `{"id":1,"error":{"message":"invalid mcp_servers secret"}}`}}
	exchange(t.Context(), t, Adapter{}, attempt(t), s).refused(t, threadRejected)
}

// Replies of a Codex that has none of the newer fields.
func TestOldReplies(t *testing.T) {
	oldConfig, oldList := `{"id":4,"result":{"config":{}}}`, `{"id":5,"result":{"data":[]}}`
	exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: allOff(oldConfig, emptySources, oldList)}).completed(t)
	exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: []string{initialized, oldConfig, thread}}).refused(t, noSources)
	null := strings.Replace(emptySources, "[]", "null", 1)
	exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: []string{initialized, oldConfig, null}}).refused(t, noSources)
	for _, shape := range []string{`"secret"`, `[1]`, `[null]`, `{}`} {
		odd := strings.Replace(emptySources, "[]", shape, 1)
		exchange(t.Context(), t, Adapter{}, attempt(t), &script{frames: []string{initialized, oldConfig, odd}}).refused(t, noSources)
	}
	// With instructions on, nothing depends on the field.
	exchange(t.Context(), t, Adapter{ProjectInstructions: true}, attempt(t), &script{frames: allOff(oldConfig, thread, oldList)}).completed(t)
}

func TestInstructionSources(t *testing.T) {
	base := t.TempDir()
	write := func(path string) string {
		full := filepath.Join(base, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return full
	}
	link := func(target, path string) string {
		full := filepath.Join(base, path)
		if err := os.Symlink(target, full); err != nil {
			t.Fatal(err)
		}
		return full
	}
	repo := filepath.Join(base, "repo")
	write("repo/.git/HEAD")
	root := write("repo/AGENTS.md")
	nested := write("repo/sub/deep/AGENTS.md")
	outside := write("elsewhere/AGENTS.md")
	personal := write("home/.codex/AGENTS.md")
	write("worktree/.git")
	linked := write("worktree/AGENTS.md")
	write("plain/AGENTS.md")
	write("home/.git/HEAD")
	homeFile := write("home/AGENTS.md")
	write("home/project/file")

	for name, tc := range map[string]struct {
		workspace, home string
		sources         []string
		want            refusal
	}{
		"nothing loaded":                {"repo/sub", "", []string{}, ""},
		"only files elsewhere":          {"repo/sub", "home/.codex", []string{outside, personal}, ""},
		"above the workspace":           {"repo/sub/deep", "home/.codex", []string{personal, root}, sourcesLoaded},
		"below the root":                {"repo", "home/.codex", []string{nested}, sourcesLoaded},
		"a worktree with a .git file":   {"worktree", "home/.codex", []string{linked}, sourcesLoaded},
		"without a repository":          {"plain", "home/.codex", []string{filepath.Join(base, "plain/AGENTS.md")}, sourcesLoaded},
		"the parent without repository": {"plain", "home/.codex", []string{outside}, ""},
		"a link that leaves":            {"repo", "", []string{link(outside, "repo/linked.md")}, sourcesLoaded},
		"a link that enters":            {"repo", "", []string{link(root, "elsewhere/in.md")}, sourcesLoaded},
		"through a linked folder":       {"repo", "", []string{filepath.Join(link(repo, "alias"), "AGENTS.md")}, sourcesLoaded},
		"personal in a home repository": {"home/project", "home/.codex", []string{personal}, ""},
		"other file of that repository": {"home/project", "home/.codex", []string{homeFile}, sourcesLoaded},
		"no Codex home reported":        {"home/project", "", []string{personal}, sourcesLoaded},
		"a relative path":               {"repo", "", []string{"AGENTS.md"}, noSources},
		"a path that is gone":           {"repo", "", []string{filepath.Join(base, "gone.md")}, noSources},
	} {
		t.Run(name, func(t *testing.T) {
			reply := map[string]any{"userAgent": "codex"}
			if tc.home != "" {
				reply["codexHome"] = filepath.Join(base, tc.home)
			}
			first, _ := json.Marshal(map[string]any{"id": 0, "result": reply})
			sources, _ := json.Marshal(tc.sources)
			frames := allOff(configRead, strings.Replace(emptySources, "[]", string(sources), 1), noThreads)
			frames[0] = string(first)
			a := attempt(t)
			a.Workspace = filepath.Join(base, tc.workspace)
			o := exchange(t.Context(), t, Adapter{}, a, &script{frames: frames})
			if tc.want == "" {
				o.completed(t)
			} else {
				o.refused(t, tc.want)
			}
		})
	}
}

func TestStoppedDuringChecks(t *testing.T) {
	defer func(limit time.Duration) { startupLimit = limit }(startupLimit)
	for _, request := range []struct {
		name   string
		before []string
		want   refusal
	}{
		{"configuration", []string{initialized}, noServerList},
		{"server list", []string{initialized, configRead, emptySources}, noThreadList},
	} {
		// stall blocks the read of the pending reply until stop ends the wait.
		stall := func(stop func()) *script {
			return &script{frames: slices.Clone(request.before), beforeRead: func(s *script, ctx context.Context) {
				if len(s.frames) == 0 {
					stop()
					<-ctx.Done()
				}
			}}
		}
		interrupted := func(t *testing.T, o outcome, want error) {
			t.Helper()
			if !errors.Is(o.err, want) || len(o.events) != 0 || slices.Contains(o.methods(), "turn/start") {
				t.Fatalf("%v %+v %v", o.err, o.events, o.methods())
			}
		}
		t.Run(request.name+" cancelled", func(t *testing.T) {
			startupLimit = 10 * time.Second
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			interrupted(t, exchange(ctx, t, Adapter{}, attempt(t), stall(cancel)), context.Canceled)
		})
		t.Run(request.name+" past the step deadline", func(t *testing.T) {
			startupLimit = 10 * time.Second
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			interrupted(t, exchange(ctx, t, Adapter{}, attempt(t), stall(func() {})), context.DeadlineExceeded)
		})
		t.Run(request.name+" past the startup limit", func(t *testing.T) {
			startupLimit = 50 * time.Millisecond
			exchange(t.Context(), t, Adapter{}, attempt(t), stall(func() {})).refused(t, request.want)
		})
	}
}
