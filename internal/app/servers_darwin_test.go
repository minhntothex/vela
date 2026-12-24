package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// A profile and a run record from before the list keep their bytes and meaning.
func TestOldMCPProfileAndRecord(t *testing.T) {
	const (
		oldProfile = `{"id":"p","name":"Writer","agent":"claude","executable":"","model":"","effort":"","permission":"read-only","mcpServers":true,"environmentRefs":null}`
		oldRecord  = `{"Agent":"claude","Profile":"p","Level":"read-only","MCPServers":true}`
	)
	var profile storage.Profile
	var record workflow.AgentRecord
	check(t, json.Unmarshal([]byte(oldProfile), &profile))
	check(t, json.Unmarshal([]byte(oldRecord), &record))
	for want, value := range map[string]any{oldProfile: profile, oldRecord: record, oldRecord + " ": recordFor("claude", profile)} {
		data, err := json.Marshal(value)
		if err != nil || string(data) != strings.TrimSpace(want) {
			t.Fatalf("%s, want %s: %v", data, want, err)
		}
	}
	if profile.MCPServerNames != nil || record.MCPServerNames != nil {
		t.Fatal("every server became a list")
	}
	step := workflow.Step{ID: "a", Type: workflow.Agent, Agent: "claude", Profile: "Writer"}
	got, err := profileInEffect(step, storage.Project{}, []storage.Profile{profile}, map[string]workflow.AgentRecord{"a": record}, "a", true)
	if err != nil || !got.MCPServers || got.MCPServerNames != nil {
		t.Fatal(got, err)
	}
	if words := capabilitiesOf("claude", profile).words(); words != "Claude Code · read-only · built-in tools disabled · MCP servers" {
		t.Fatal(words)
	}
	// The review digest does not hold records; its golden value is pinned by the
	// loop tests, and a record changes nothing in it.
	digest := func(f workflow.Frozen) string {
		sum, err := reviewDigest(7, storage.Project{ID: "p"}, Workflow{ID: "w"}, "/fixed", 1, 2, f)
		check(t, err)
		return sum
	}
	if digest(workflow.Frozen{}) != digest(workflow.Frozen{Agents: map[string]workflow.AgentRecord{"a": record}}) {
		t.Fatal("digest changed")
	}
}

func TestMCPServerListInEffect(t *testing.T) {
	step := workflow.Step{ID: "a", Type: workflow.Agent, Agent: "codex", Profile: "Coder"}
	with := func(names ...string) storage.Profile {
		return storage.Profile{ID: "1", Name: "Coder", Agent: "codex", Permission: "read-only", MCPServers: true, MCPServerNames: names}
	}
	every, list := with(), with("b", "a")
	if got := recordFor("codex", with("b", "a", "b")).MCPServerNames; !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
	for name, tc := range map[string]struct {
		reviewed, now storage.Profile
		want          error
	}{
		"the same":        {list, list, nil},
		"reordered":       {list, with("a", "b"), nil},
		"repeated":        {list, with("a", "b", "a"), nil},
		"one more":        {list, with("a", "b", "c"), errProfileChanged},
		"one fewer":       {list, with("a"), errProfileChanged},
		"another":         {list, with("a", "c"), errProfileChanged},
		"every to list":   {every, list, errProfileChanged},
		"list to every":   {list, every, errProfileChanged},
		"every stays":     {every, every, nil},
		"switched off":    {list, storage.Profile{ID: "1", Name: "Coder", Agent: "codex", Permission: "read-only"}, errProfileChanged},
		"list stored raw": {list, with("b", "a", "a"), nil},
	} {
		records := map[string]workflow.AgentRecord{"a": recordFor("codex", tc.reviewed)}
		got, err := profileInEffect(step, storage.Project{}, []storage.Profile{tc.now}, records, "a", true)
		if !errors.Is(err, tc.want) || err == nil && !slices.Equal(got.MCPServerNames, records["a"].MCPServerNames) {
			t.Error(name, got.MCPServerNames, err)
		}
	}
}

func TestSaveMCPServerList(t *testing.T) {
	c := newCapabilityRun(t, oneCodexStep, "read-only")
	save := func(on bool, names []string) (storage.Profile, error) {
		return c.r.m.SaveProfile(c.ctx, storage.Profile{Name: "Coder " + strconv.Itoa(len(names)), Agent: "codex", MCPServers: on, MCPServerNames: names})
	}
	many := make([]string, maxServerNames+1)
	for i := range many {
		many[i] = strconv.Itoa(i)
	}
	for name, tc := range map[string]struct {
		names []string
		want  error
	}{
		"empty":        {[]string{}, errNoServers},
		"too many":     {many, errManyServers},
		"blank":        {[]string{" "}, errServerName},
		"two lines":    {[]string{"a\nb"}, errServerName},
		"too long":     {[]string{strings.Repeat("a", 201)}, errServerName},
		"a credential": {[]string{"sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}, errInvalid},
		"a NUL":        {[]string{"a\x00"}, errInvalid},
	} {
		if _, err := save(true, tc.names); err == nil || err.Error() != tc.want.Error() {
			t.Error(name, err)
		}
	}
	p, err := save(true, []string{"b", "a", "b"})
	if err != nil || !slices.Equal(p.MCPServerNames, []string{"a", "b"}) {
		t.Fatal(p.MCPServerNames, err)
	}
	stored, err := c.r.m.ListProfiles(c.ctx)
	check(t, err)
	if i := slices.IndexFunc(stored, func(x storage.Profile) bool { return x.ID == p.ID }); !slices.Equal(stored[i].MCPServerNames, p.MCPServerNames) {
		t.Fatal(stored[i])
	}
	// With the switch off a list means nothing and is not kept.
	for _, names := range [][]string{{}, {"a", "b", "c", "d"}} {
		if p, err := save(false, names); err != nil || p.MCPServerNames != nil {
			t.Fatal(p.MCPServerNames, err)
		}
	}
}

// logged requires the text once in the log of the run's first attempt.
func (c *capabilityRun) logged(runID, want string) {
	c.t.Helper()
	detail, err := c.r.m.db.LoadRunDetail(c.ctx, runID)
	check(c.t, err)
	export, err := c.execs.ExportAttemptLogs(c.ctx, LogExportRequest{
		RunID: runID, StepID: "first", AttemptID: detail.Steps[0].Attempts[0].ID, Format: "text",
	})
	check(c.t, err)
	if strings.Count(export.Content, want) != 1 {
		c.t.Fatalf("log lacks %q: %q", want, export.Content)
	}
}

func TestChosenServersReachClaude(t *testing.T) {
	const servers = `{"mcpServers":{"probe":{"command":"/bin/false"},"other":{"command":"/bin/true"}}}`
	c := newCapabilityRun(t, oneClaudeStep, "read-only")
	c.recordingClaude()
	c.put(".mcp.json", servers)
	p := c.profile
	p.MCPServers, p.MCPServerNames = true, []string{"probe", "gone"}
	c.save(p)
	preview, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	row := preview.Steps[0]
	for _, want := range []string{`MCP servers: "gone", "probe"`, noteMCPChosen, `Left out, not in .mcp.json now: "gone".`, noteClaudeMCP} {
		if !strings.Contains(row.Policy, want) {
			t.Fatalf("policy without %q: %s", want, row.Policy)
		}
	}
	if strings.Contains(row.Policy, noteMCPFile) || !slices.Equal(row.Capabilities.MCPServerNames, []string{"gone", "probe"}) {
		t.Fatal(row.Policy, row.Capabilities)
	}
	run, err := c.r.StartRun(c.ctx, preview.Token)
	check(t, err)
	c.settled(run.ID, storage.Completed)
	c.logged(run.ID, `MCP servers left out, not in .mcp.json: "gone"`)
	const copied = `{"mcpServers":{"probe":{"command":"/bin/false"}}}` + "\n"
	if args := c.argv(); slices.Contains(args, "--safe-mode") || c.read("mcp") != copied {
		t.Fatalf("%q %q", args, c.read("mcp"))
	}
	want := workflow.AgentRecord{Agent: "claude", Profile: p.ID, Level: "read-only", Model: "m1", MCPServers: true, MCPServerNames: []string{"gone", "probe"}}
	if got := c.records(run.ID)["first"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}

	// None of the chosen servers is in the file: as with no servers.
	p.MCPServerNames = []string{"gone"}
	c.save(p)
	c.settled(c.start(), storage.Completed)
	if args := c.argv(); !slices.Contains(args, "--safe-mode") || slices.Contains(args, "--mcp-config") {
		t.Fatalf("%q", args)
	}

	// A file Vela cannot read is said in the preview, and the step refuses.
	c.put(".mcp.json", "PRIVATE")
	preview, err = c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	if policy := preview.Steps[0].Policy; !strings.Contains(policy, noteMCPUnreadable) || strings.Contains(policy, "PRIVATE") {
		t.Fatal(policy)
	}
}

func TestChangedServerListRefusesControls(t *testing.T) {
	c := newCapabilityRun(t, oneClaudeStep, "read-only")
	c.put(".mcp.json", `{"mcpServers":{"a":{},"b":{}}}`)
	p := c.profile
	p.MCPServers, p.MCPServerNames = true, []string{"a", "b"}
	c.save(p)
	c.flag("fail", true)
	// The fake of newCapabilityRun reports no server in its first frame.
	runID := c.start()
	c.settled(runID, storage.Failed)
	retry := func() error {
		_, err := c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
		return err
	}
	for _, names := range [][]string{{"a"}, {"a", "b", "c"}, nil} {
		p.MCPServerNames = names
		c.save(p)
		c.refused("retry", runID, retry, errProfileChanged)
	}
	p.MCPServerNames = []string{"b", "a", "b"}
	c.save(p)
	c.flag("fail", false)
	check(t, retry())
	c.settled(runID, storage.Completed)
}

func TestSlashPromptWithChosenServers(t *testing.T) {
	c := newCapabilityRun(t, "version: 1\nname: Slash\ninputs: {task: {type: string}}\nsteps: [{id: first, type: agent, agent: claude, profile: Writer, prompt: \"  /status\"}]\n", "read-only")
	c.put(".mcp.json", `{"mcpServers":{"probe":{}}}`)
	p := c.profile
	p.MCPServers, p.MCPServerNames = true, []string{"gone"}
	c.save(p)
	_, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	p.MCPServerNames = []string{"gone", "probe"}
	c.save(p)
	if _, err := c.r.PreviewRun(c.ctx, c.req); err == nil || err.Error() != errSlashPrompt.Error() {
		t.Fatalf("preview: %v", err)
	}
}

func TestChosenServersReachCodex(t *testing.T) {
	c := newCapabilityRun(t, oneCodexStep, "read-only")
	c.recordingCodex()
	p := c.save(storage.Profile{Name: "Coder", Agent: "codex", MCPServers: true, MCPServerNames: []string{"probe", "gone"}})
	// The fake reports "probe" as started, which a chosen server may be.
	c.flag("left", true)
	preview, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	if policy := preview.Steps[0].Policy; !strings.Contains(policy, `MCP servers: "gone", "probe"`) || !strings.Contains(policy, noteCodexMCP) {
		t.Fatal(policy)
	}
	run, err := c.r.StartRun(c.ctx, preview.Token)
	check(t, err)
	c.settled(run.ID, storage.Completed)
	c.logged(run.ID, `MCP servers left out, not in the Codex configuration: "gone"`)
	config := c.rpc()["thread/start"]["config"].(map[string]any)
	if _, sent := config["mcp_servers"]; sent || config["features"].(map[string]any)["plugins"] != false {
		t.Fatal(config)
	}

	p.MCPServerNames = []string{"gone"}
	c.save(p)
	runID := c.start()
	detail := c.settled(runID, storage.Failed)
	if got := detail.Steps[0].Attempts[0].Reason; got != "Agent: Codex kept an MCP server that Vela could not turn off" {
		t.Fatal(got)
	}
	if _, sent := c.rpc()["turn/start"]; sent {
		t.Fatal("sent a turn")
	}
	c.flag("noconfig", true)
	detail = c.settled(c.start(), storage.Failed)
	if got := detail.Steps[0].Attempts[0].Reason; got != "Agent: Codex could not report its configured MCP servers" {
		t.Fatal(got)
	}
	if _, started := c.rpc()["thread/start"]; started {
		t.Fatal("started a thread")
	}
}

func TestMCPServerNamesForClaude(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "db"))
	project := func(name, content string) {
		root := t.TempDir()
		if content != "" {
			check(t, os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(content), 0600))
		}
		_, err := m.SaveProject(ctx, storage.Project{Name: name, Root: root})
		check(t, err)
	}
	project("Two", `{"mcpServers":{"b":{"command":"PRIVATE","env":{"K":"PRIVATE"}},"a":{"url":"PRIVATE"}}}`)
	project("Shared", `{"mcpServers":{"a":{},"two\nlines":{}}}`)
	project("Broken", `PRIVATE`)
	project("None", "")
	l := NewLocal(m, func(context.Context, string, string, bool) bool {
		t.Fatal("asked, although nothing runs")
		return false
	})
	list, err := l.MCPServerNames(ctx, "claude", "/no/such/claude")
	check(t, err)
	if !reflect.DeepEqual(list, ServerList{Names: []string{"a", "b"}, Unreadable: []string{"Broken"}}) {
		t.Fatalf("%+v", list)
	}
	if _, err := l.MCPServerNames(ctx, "other", ""); err != errInvalid {
		t.Fatal(err)
	}
}

func TestMCPServerNamesForCodex(t *testing.T) {
	c := newCapabilityRun(t, oneCodexStep, "read-only")
	c.recordingCodex()
	approved, asked := false, 0
	l := NewLocal(c.r.m, func(_ context.Context, agent, path string, names bool) bool {
		asked++
		resolved, err := filepath.EvalSymlinks(filepath.Join(c.bin, "codex"))
		check(t, err)
		if agent != "codex" || path != resolved || !names {
			t.Fatal("wrong question", agent, path, names)
		}
		return approved
	})
	if _, err := l.MCPServerNames(c.ctx, "codex", "codex"); err != errExecutable || asked != 0 {
		t.Fatal(err, asked)
	}
	if _, err := l.MCPServerNames(c.ctx, "codex", ""); err == nil || err.Error() != "check cancelled" || c.read("rpc") != "" {
		t.Fatal(err, c.read("rpc"))
	}
	approved = true
	list, err := l.MCPServerNames(c.ctx, "codex", "")
	check(t, err)
	if !reflect.DeepEqual(list, ServerList{Names: []string{"probe"}, Unreadable: []string{}}) {
		t.Fatalf("%+v", list)
	}
	sent := c.rpc()
	if _, started := sent["thread/start"]; started || len(sent) != 3 || len(sent["config/read"]) != 0 {
		t.Fatal(sent)
	}
	c.flag("noconfig", true)
	if list, err := l.MCPServerNames(c.ctx, "codex", ""); err != errServerNames || list.Names != nil {
		t.Fatal(list, err)
	}
}
