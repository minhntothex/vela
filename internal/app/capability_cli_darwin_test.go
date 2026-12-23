package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
)

const (
	oneClaudeStep = `version: 1
name: Capabilities
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, profile: Writer, prompt: "{{ inputs.task }}"}
`
	oneCodexStep = `version: 1
name: Capabilities
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: codex, profile: Coder, prompt: go}
`
	bothAgents = `version: 1
name: Capabilities
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, profile: Writer, prompt: go}
  - {id: second, type: agent, agent: codex, profile: Coder, prompt: go}
`
)

// recordingClaude keeps each argument on its own line, and the files a start
// names, which are removed when it ends. Flag files change what it reports.
func (c *capabilityRun) recordingClaude() {
	c.t.Helper()
	writeScript(c.t, filepath.Join(c.bin, "claude"), `dir='`+c.trace+`'
read -r input
printf '[%s]\n' "$@" >"$dir/argv"
prev=
for a; do
  case "$prev" in
  --append-system-prompt-file) /bin/cat "$a" >"$dir/instructions" ;;
  --mcp-config) /bin/cat "$a" >"$dir/mcp" ;;
  esac
  prev=$a
done
[ -f "$dir/silent" ] && exit 1
for last; do :; done
tools= skills= commands=
[ -z "$last" ] || tools="\"$(printf %s "$last" | /usr/bin/sed 's/,/","/g')\""
[ -f "$dir/tool" ] && tools="\"WebFetch\""
[ -f "$dir/skill" ] && skills='"extra"'
[ -f "$dir/command" ] && commands='"extra"'
printf '{"type":"system","subtype":"init","session_id":"s","tools":[%s],"mcp_servers":[],"skills":[%s],"slash_commands":[%s]}\n' "$tools" "$skills" "$commands"
if [ -f "$dir/edit" ]; then
  echo '{"type":"control_request","request_id":"q","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"new.txt","content":"x"}}}'
  read -r reply
  printf '%s\n' "$reply" >"$dir/reply"
fi
echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"done"}'
`)
}

// recordingCodex keeps every line it receives. It has one configured MCP
// server, and flag files make it answer the way a refusal needs.
func (c *capabilityRun) recordingCodex() {
	c.t.Helper()
	writeScript(c.t, filepath.Join(c.bin, "codex"), `dir='`+c.trace+`'
root='`+c.root+`'
case "$1" in --version) echo 'codex-cli 0.179.0'; exit 0 ;; esac
: >"$dir/rpc"
while IFS= read -r line; do
  printf '%s\n' "$line" >>"$dir/rpc"
  case "$line" in
  *'"method":"initialize"'*) echo '{"id":0,"result":{"userAgent":"synthetic"}}' ;;
  *'"method":"config/read"'*)
    if [ -f "$dir/noconfig" ]; then echo '{"id":4,"error":{"code":1,"message":"no"}}'
    else echo '{"id":4,"result":{"config":{"mcp_servers":{"probe":{"command":"/bin/false"}}}}}'; fi ;;
  *'"method":"thread/start"'*)
    sources=
    [ -f "$dir/loaded" ] && sources="\"$root/AGENTS.md\""
    if [ -f "$dir/rejected" ]; then echo '{"id":1,"error":{"code":1,"message":"no"}}'
    else printf '{"id":1,"result":{"thread":{"id":"t"},"sandbox":{"type":"readOnly"},"approvalPolicy":"on-request","instructionSources":[%s]}}\n' "$sources"; fi ;;
  *'"method":"mcpServerStatus/list"'*)
    status=disabled
    [ -f "$dir/left" ] && status=ready
    printf '{"id":5,"result":{"data":[{"name":"probe","tools":{},"runtimeStatus":"%s"}]}}\n' $status ;;
  *'"method":"turn/start"'*)
    status=completed
    [ -f "$dir/fail" ] && status=failed
    [ -f "$dir/noturn" ] && { echo '{"id":2,"error":{"code":1,"message":"no turn today"}}'; continue; }
    [ -f "$dir/mute" ] && { echo '{"id":2,"error":{"code":1}}'; continue; }
    echo '{"id":2,"result":{"turn":{"id":"u","status":"inProgress"}}}'
    echo '{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"id":"i","type":"agentMessage","phase":"final_answer","text":"done"}}}'
    printf '{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"%s"}}}\n' $status ;;
  esac
done
`)
}

func (c *capabilityRun) read(name string) string {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.trace, name))
	if !os.IsNotExist(err) {
		check(c.t, err)
	}
	return string(data)
}

// argv holds the arguments of the last Claude start.
func (c *capabilityRun) argv() (args []string) {
	c.t.Helper()
	for line := range strings.Lines(c.read("argv")) {
		args = append(args, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(line, "\n"), "["), "]"))
	}
	return args
}

// rpc returns the params of each request the last Codex received.
func (c *capabilityRun) rpc() map[string]map[string]any {
	c.t.Helper()
	all := map[string]map[string]any{}
	for line := range strings.Lines(c.read("rpc")) {
		var frame struct {
			Method string
			Params map[string]any
		}
		check(c.t, json.Unmarshal([]byte(line), &frame))
		all[frame.Method] = frame.Params
	}
	return all
}

func valueAfter(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return "(absent)"
}

func (c *capabilityRun) put(name, content string) {
	c.t.Helper()
	check(c.t, os.WriteFile(filepath.Join(c.root, name), []byte(content), 0600))
}

func TestLevelsAndSwitchesReachClaude(t *testing.T) {
	const (
		servers = `{"mcpServers":{"probe":{"command":"/bin/false"}}}`
		askBash = `{"permissions":{"ask":["Bash"]}}`
	)
	for _, tc := range []struct {
		level                         string
		instructions, mcp, autoEdit   bool
		edit                          bool
		tools, settings, wantEditSaid string
	}{
		{level: "read-only", settings: "(absent)"},
		{level: "read-only", instructions: true, settings: "(absent)"},
		{level: "read-only", mcp: true, settings: "(absent)"},
		{level: "read-files", tools: "Read,Glob,Grep", settings: "(absent)"},
		{level: "workspace-write", tools: "Read,Edit,Write,Glob,Grep", settings: "(absent)", edit: true, wantEditSaid: `"behavior":"deny"`},
		{level: "workspace-write", autoEdit: true, tools: "Read,Edit,Write,Glob,Grep", settings: "(absent)", edit: true, wantEditSaid: `"behavior":"allow"`},
		{level: "run-commands", tools: "Read,Edit,Write,Glob,Grep,Bash", settings: askBash},
		{level: "run-commands", instructions: true, mcp: true, autoEdit: true, tools: "Read,Edit,Write,Glob,Grep,Bash", settings: askBash},
	} {
		name := tc.level
		for switched, on := range map[string]bool{" instructions": tc.instructions, " mcp": tc.mcp, " edits unasked": tc.autoEdit} {
			if on {
				name += switched
			}
		}
		t.Run(name, func(t *testing.T) {
			c := newCapabilityRun(t, oneClaudeStep, tc.level)
			c.recordingClaude()
			c.put("CLAUDE.md", "project rule")
			c.put(".mcp.json", servers)
			p := c.profile
			p.ProjectInstructions, p.MCPServers, p.EditWithoutAsking, p.Effort = tc.instructions, tc.mcp, tc.autoEdit, "high"
			c.save(p)
			if tc.edit {
				c.flag("edit", true)
			}
			runID := c.start()
			if tc.edit && !tc.autoEdit {
				c.answer(runID, false)
			}
			c.settled(runID, storage.Completed)

			args := c.argv()
			for flag, want := range map[string]string{
				"--model": "m1", "--effort": "high", "--tools": tc.tools, "--settings": tc.settings, "--permission-mode": "manual",
			} {
				if got := valueAfter(args, flag); got != want {
					t.Fatalf("%s %q, want %q: %q", flag, got, want, args)
				}
			}
			// Safe mode would ignore the MCP file.
			if slices.Contains(args, "--safe-mode") == tc.mcp || !slices.Contains(args, "--restricted") || !slices.Contains(args, "--strict-mcp-config") {
				t.Fatalf("%q", args)
			}
			wantInstructions, wantServers := "", ""
			if tc.instructions {
				wantInstructions = "project rule"
			}
			if tc.mcp {
				wantServers = servers
			}
			if slices.Contains(args, "--append-system-prompt-file") != tc.instructions || c.read("instructions") != wantInstructions ||
				slices.Contains(args, "--mcp-config") != tc.mcp || c.read("mcp") != wantServers {
				t.Fatalf("instructions %q, servers %q: %q", c.read("instructions"), c.read("mcp"), args)
			}
			if said := c.read("reply"); tc.edit && !strings.Contains(said, tc.wantEditSaid) {
				t.Fatalf("edit answered %q", said)
			}
		})
	}
}

// answer waits for the question of a run and answers it.
func (c *capabilityRun) answer(runID string, allow bool) {
	c.t.Helper()
	for {
		items, err := c.r.PermissionInteractions(c.ctx, runID)
		check(c.t, err)
		if i := slices.IndexFunc(items, func(v PermissionInteraction) bool { return v.Interactive }); i >= 0 {
			check(c.t, c.r.RespondPermission(c.ctx, PermissionResponseRequest{RunID: runID, PermissionID: items[i].ID, Allow: allow}))
			return
		}
		check(c.t, c.ctx.Err())
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLevelsAndSwitchesReachCodex(t *testing.T) {
	for _, tc := range []struct {
		level                     string
		instructions, mcp, skills bool
	}{
		{level: "read-only"},
		{level: "read-only", instructions: true},
		{level: "read-only", mcp: true},
		{level: "read-only", skills: true},
		{level: "workspace-write"},
		{level: "workspace-write", instructions: true, mcp: true, skills: true},
	} {
		name := tc.level
		for switched, on := range map[string]bool{" instructions": tc.instructions, " mcp": tc.mcp, " skills": tc.skills} {
			if on {
				name += switched
			}
		}
		t.Run(name, func(t *testing.T) {
			c := newCapabilityRun(t, oneCodexStep, "read-only")
			c.recordingCodex()
			c.save(storage.Profile{
				Name: "Coder", Agent: "codex", Permission: tc.level, Model: "m2", Effort: "high",
				ProjectInstructions: tc.instructions, MCPServers: tc.mcp, Skills: tc.skills,
			})
			c.settled(c.start(), storage.Completed)

			features := map[string]any{"hooks": false}
			config := map[string]any{"features": features}
			if !tc.instructions {
				config["project_doc_max_bytes"] = float64(0)
			}
			if !tc.skills {
				config["skills"] = map[string]any{"include_instructions": false, "bundled": map[string]any{"enabled": false}}
			}
			if !tc.mcp {
				for _, feature := range []string{"plugins", "apps", "computer_use", "browser_use"} {
					features[feature] = false
				}
				config["mcp_servers"] = map[string]any{"probe": map[string]any{"enabled": false}}
			}
			sent := c.rpc()
			thread, turn := sent["thread/start"], sent["turn/start"]
			if !reflect.DeepEqual(thread["config"], config) || thread["model"] != "m2" || thread["sandbox"] != "read-only" {
				t.Fatalf("thread %v, want config %v", thread, config)
			}
			policy, _ := turn["sandboxPolicy"].(map[string]any)
			if write := tc.level == "workspace-write"; turn["effort"] != "high" || (policy != nil) != write ||
				write && (policy["type"] != "workspaceWrite" || policy["networkAccess"] != false) {
				t.Fatalf("turn %v", turn)
			}
		})
	}
}

func TestRefusalAtStartFailsDefinitelyAndRetries(t *testing.T) {
	const (
		claudeStart = "Claude Code offered tools, MCP servers, skills or commands that this step does not allow"
		badServers  = ".mcp.json must be a readable server list of at most 64 KiB in the workspace"
	)
	flagged := func(name string) (func(*capabilityRun), func(*capabilityRun)) {
		return func(c *capabilityRun) { c.flag(name, true) }, func(c *capabilityRun) { c.flag(name, false) }
	}
	type refusal struct {
		name, agent, reason string
		profile             storage.Profile
		input               string
		inWorkspace         bool
		turnSent            bool // Codex answered turn/start itself with an error.
		broken, fixed       func(*capabilityRun)
	}
	flags := func(name, agent, flag, reason string, p storage.Profile) refusal {
		broken, fixed := flagged(flag)
		return refusal{name: name, agent: agent, reason: reason, profile: p, broken: broken, fixed: fixed}
	}
	turn := func(name, flag, reason string) refusal {
		tc := flags(name, "codex", flag, reason, storage.Profile{})
		tc.turnSent = true
		return tc
	}
	for _, tc := range []refusal{
		flags("extra tool", "claude", "tool", claudeStart, storage.Profile{}),
		flags("extra skill", "claude", "skill", claudeStart, storage.Profile{}),
		flags("extra command", "claude", "command", claudeStart, storage.Profile{}),
		flags("no first frame", "claude", "silent", "Claude Code did not report its tools before it started", storage.Profile{}),
		{name: "bad server list", inWorkspace: true, agent: "claude", reason: badServers, profile: storage.Profile{MCPServers: true},
			broken: func(c *capabilityRun) { c.put(".mcp.json", "not JSON") },
			fixed:  func(c *capabilityRun) { c.put(".mcp.json", `{"mcpServers":{}}`) }},
		{name: "instructions that are a folder", inWorkspace: true, agent: "claude", profile: storage.Profile{ProjectInstructions: true},
			reason: "CLAUDE.md must be a regular UTF-8 file of at most 64 KiB in the workspace",
			broken: func(c *capabilityRun) { check(c.t, os.Mkdir(filepath.Join(c.root, "CLAUDE.md"), 0700)) },
			fixed: func(c *capabilityRun) {
				check(c.t, os.Remove(filepath.Join(c.root, "CLAUDE.md")))
				c.put("CLAUDE.md", "rule")
			}},
		{name: "prompt that is a command", inWorkspace: true, agent: "claude", input: "/status", profile: storage.Profile{MCPServers: true},
			reason: `A prompt that starts with "/" would run an MCP server command without a question`,
			broken: func(c *capabilityRun) { c.put(".mcp.json", `{"mcpServers":{"probe":{"command":"/bin/false"}}}`) },
			fixed:  func(c *capabilityRun) { c.put(".mcp.json", `{"mcpServers":{}}`) }},
		flags("no configuration", "codex", "noconfig", "Codex could not report its configured MCP servers", storage.Profile{}),
		flags("rejected thread", "codex", "rejected", "Codex rejected the thread settings", storage.Profile{}),
		flags("server left on", "codex", "left", "Codex kept an MCP server that Vela could not turn off", storage.Profile{}),
		{name: "instructions loaded", agent: "codex", reason: "Codex loaded project instructions although they are off",
			broken: func(c *capabilityRun) { c.put("AGENTS.md", "rule"); c.flag("loaded", true) },
			fixed:  func(c *capabilityRun) { c.flag("loaded", false) }},
		turn("turn refused", "noturn", "no turn today"),
		turn("turn refused in silence", "mute", "Codex refused to start the turn"),
	} {
		t.Run(tc.agent+" "+tc.name, func(t *testing.T) {
			source := oneClaudeStep
			if tc.agent == "codex" {
				source = oneCodexStep
			}
			c := newCapabilityRun(t, source, "read-only")
			c.recordingClaude()
			c.recordingCodex()
			p := tc.profile
			p.Agent, p.Permission = tc.agent, "read-only"
			if tc.agent == "claude" {
				p.ID, p.Name = c.profile.ID, "Writer"
			} else {
				p.Name = "Coder"
			}
			if tc.input != "" {
				c.req.Inputs = map[string]string{"task": tc.input}
			}
			c.save(p)
			tc.broken(c)
			runID := c.start()
			detail := c.settled(runID, storage.Failed)
			if got := detail.Steps[0].Attempts; len(got) != 1 || got[0].Reason != "Agent: "+tc.reason || got[0].Uncertain {
				t.Fatalf("attempts %+v", got)
			}
			if _, sent := c.rpc()["turn/start"]; sent != tc.turnSent {
				t.Fatalf("turn/start sent = %t", sent)
			}
			retry, err := c.r.PreviewControl(c.ctx, ControlPreviewRequest{RunID: runID, Action: "retry"})
			check(t, err)
			if c.checkpoint(runID).Uncertain || !retry.Allowed {
				t.Fatalf("retry %+v", retry)
			}

			again := func() error {
				_, err := c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
				return err
			}
			if !tc.inWorkspace {
				tc.fixed(c)
				check(t, again())
				if got := c.settled(runID, storage.Completed).Steps[0].Attempts; len(got) != 2 {
					t.Fatalf("attempts %+v", got)
				}
				return
			}
			// The cause is a file of the workspace, which the checkpoint holds: a
			// retry finds the same refusal, and the corrected file needs a new run.
			check(t, again())
			if got := c.settled(runID, storage.Failed).Steps[0].Attempts; len(got) != 2 || got[1].Reason != got[0].Reason {
				t.Fatalf("attempts %+v", got)
			}
			tc.fixed(c)
			if err := again(); err == nil || err.Error() != workspaceReason {
				t.Fatalf("retry over a changed workspace: %v", err)
			}
			fresh, err := c.r.RunAgain(c.ctx, runID)
			check(t, err)
			c.settled(fresh.ID, storage.Completed)
		})
	}
}

func TestCapabilityRecordAfterReopen(t *testing.T) {
	c := newCapabilityRun(t, oneClaudeStep, "read-only")
	c.recordingClaude()
	c.recordingCodex()
	state := t.TempDir()
	open := func() (closeApp func()) {
		c.r.m, c.r, c.execs, closeApp = openPersistentControlsApp(t, c.ctx, state, filepath.Join(state, "vela.db"))
		return closeApp
	}
	// The app of newCapabilityRun only lends its fakes and folders.
	c.r = &Runs{}
	closeApp := open()
	project, err := c.r.m.SaveProject(c.ctx, storage.Project{Name: "Reopen", Root: c.root})
	check(t, err)
	check(t, c.r.m.SelectProject(c.ctx, project.ID))
	w, err := c.r.m.ImportWorkflow(c.ctx, bothAgents)
	check(t, err)
	c.req = RunRequest{ProjectID: project.ID, WorkflowID: w.ID, VersionID: w.VersionID, Inputs: map[string]string{"task": "marker"},
		ModelChoices: map[string]ModelChoice{"second": {Model: "chosen", Effort: "low"}}}
	c.save(storage.Profile{Name: "Writer", Agent: "claude", Permission: "run-commands", ProjectInstructions: true, MCPServers: true, Model: "m1", Effort: "high"})
	coder := c.save(storage.Profile{Name: "Coder", Agent: "codex", Permission: "workspace-write", Skills: true, Model: "m2", Effort: "high"})
	c.flag("fail", true)
	runID := c.start()
	c.settled(runID, storage.Failed)

	snapshot, err := c.r.m.db.LoadRunSnapshot(c.ctx, runID)
	check(t, err)
	detail, err := c.execs.GetRunSnapshot(c.ctx, runID)
	check(t, err)
	closeApp()
	open()
	reopened, err := c.r.m.db.LoadRunSnapshot(c.ctx, runID)
	check(t, err)
	shown, err := c.execs.GetRunSnapshot(c.ctx, runID)
	check(t, err)
	if len(snapshot.Frozen.Agents) != 2 || !reflect.DeepEqual(reopened, snapshot) || !reflect.DeepEqual(shown, detail) {
		t.Fatalf("after reopening:\n%+v\n%+v", reopened.Frozen.Agents, snapshot.Frozen.Agents)
	}

	// The retry of the reopened run uses the recorded choice, not the profile.
	coder.Model, coder.Effort = "m3", "medium"
	c.save(coder)
	c.flag("fail", false)
	_, err = c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "second", Sequence: c.checkpoint(runID).LastSequence})
	check(t, err)
	c.settled(runID, storage.Completed)
	sent := c.rpc()
	if sent["thread/start"]["model"] != "chosen" || sent["turn/start"]["effort"] != "low" {
		t.Fatalf("thread %v, turn %v", sent["thread/start"], sent["turn/start"])
	}
}
