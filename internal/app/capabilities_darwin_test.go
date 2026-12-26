package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

func TestProfileLevelAndSwitchCombinations(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	n := 0
	for _, agent := range []string{"claude", "codex"} {
		for _, level := range []string{"", "read-only", "read-files", "workspace-write", "run-commands", "admin"} {
			for bits := range 16 {
				n++
				p := storage.Profile{
					Name: fmt.Sprintf("p%d", n), Agent: agent, Permission: level,
					ProjectInstructions: bits&1 != 0, MCPServers: bits&2 != 0, Skills: bits&4 != 0, EditWithoutAsking: bits&8 != 0,
				}
				var want error
				switch {
				case level == "admin", agent == "codex" && (level == "read-files" || level == "run-commands"):
					want = errPermission
				case p.Skills && agent == "claude":
					want = errSkills
				case p.EditWithoutAsking && (agent != "claude" || level != "workspace-write" && level != "run-commands"):
					want = errAutoEdit
				}
				saved, err := m.SaveProfile(t.Context(), p)
				if !errors.Is(err, want) {
					t.Fatalf("%+v: %v, want %v", p, err, want)
				}
				if want == nil && (saved.Permission == "" || saved.ProjectInstructions != p.ProjectInstructions ||
					saved.MCPServers != p.MCPServers || saved.Skills != p.Skills) {
					t.Fatalf("saved %+v from %+v", saved, p)
				}
			}
		}
	}
}

// A stored row that no save would accept is refused before it runs.
func TestCapabilityPreview(t *testing.T) {
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		writeScript(t, filepath.Join(bin, name), "exit 0\n")
	}
	configure := func(agent string, p storage.Profile) (*launchPlan, StepPreview, error) {
		l := &launchPlan{
			adapters: stepAdapters{}, binaries: map[string]os.FileInfo{}, secrets: []string{"known"},
			askPermission: (&Runs{}).askPermission,
		}
		p.Agent, p.Executable = agent, filepath.Join(bin, agent)
		row, err := l.configure(workflow.Step{ID: "a", Type: workflow.Agent, Agent: agent}, p, false)
		return l, row, err
	}
	for agent, p := range map[string]storage.Profile{
		"codex":  {Permission: "run-commands"},
		"claude": {Permission: "read-only", Skills: true},
	} {
		if _, _, err := configure(agent, p); err == nil {
			t.Fatalf("%s accepted %+v", agent, p)
		}
	}

	const defaults = " · Model: CLI default · Effort: CLI default"
	for _, tc := range []struct {
		profile    storage.Profile
		policy     string
		notes      []string
		asks, auto bool
	}{
		{storage.Profile{Permission: "read-only"}, "Claude Code · read-only · tools disabled" + defaults, nil, false, false},
		{storage.Profile{Permission: "read-files", ProjectInstructions: true},
			"Claude Code · read-files · reads and searches workspace files without asking · project instructions" + defaults, nil, false, false},
		{storage.Profile{Permission: "read-only", MCPServers: true},
			"Claude Code · read-only · built-in tools disabled · MCP servers" + defaults + ". " + noteClaudeMCP + " " + noteMCPFile + " " + noteSlash + " " + noteMCPWrites + " " + noteDenied,
			[]string{noteClaudeMCP, noteMCPFile, noteSlash, noteMCPWrites, noteDenied}, true, false},
		{storage.Profile{Permission: "workspace-write"}, "Claude Code · workspace-write · read and edit tools, asks before writing" + defaults + ". " + noteDenied,
			[]string{noteDenied}, true, false},
		{storage.Profile{Permission: "run-commands"},
			"Claude Code · run-commands · read, edit and command tools, asks before writing" + defaults + ". " + noteNoSandbox + " " + noteAskCommands + " " + noteDenied,
			[]string{noteNoSandbox, noteAskCommands, noteDenied}, true, false},
		{storage.Profile{Permission: "run-commands", EditWithoutAsking: true},
			"Claude Code · run-commands · read, edit and command tools" + defaults + ". " + editsUnasked + " " + noteNoSandbox + " " + noteAskCommands + " " + noteDenied,
			[]string{noteNoSandbox, noteAskCommands, noteDenied}, true, true},
	} {
		l, row, err := configure("claude", tc.profile)
		check(t, err)
		a := l.adapters["a"].(claude.Adapter)
		c := row.Capabilities
		if row.Policy != tc.policy || !slices.Equal(c.Notes, tc.notes) || c.Agent != "claude" || c.Level != tc.profile.Permission ||
			c.MCPServers != tc.profile.MCPServers || c.ProjectInstructions != tc.profile.ProjectInstructions || c.EditWithoutAsking != tc.auto {
			t.Fatalf("row %q %+v", row.Policy, c)
		}
		if string(a.Level) != tc.profile.Permission || a.MCP != tc.profile.MCPServers || a.Instructions != tc.profile.ProjectInstructions ||
			(a.Ask != nil) != tc.asks || (a.AutoEdit != nil) != tc.auto || !slices.Equal(a.Secrets, l.secrets) {
			t.Fatalf("adapter for %+v: %+v", tc.profile, a)
		}
	}

	l, row, err := configure("codex", storage.Profile{Permission: "workspace-write", ProjectInstructions: true, MCPServers: true, Skills: true})
	check(t, err)
	want := "Codex · workspace-write · project instructions · MCP servers · skills" + defaults + ". " + notePersonal + " " + noteCodexMCP + " " + noteMCPWrites
	a := l.adapters["a"].(codex.Adapter)
	if row.Policy != want || !a.WorkspaceWrite || !a.ProjectInstructions || !a.MCPServers || !a.Skills {
		t.Fatalf("codex %q %+v", row.Policy, a)
	}
	l, row, err = configure("codex", storage.Profile{Permission: "read-only"})
	check(t, err)
	a = l.adapters["a"].(codex.Adapter)
	if row.Policy != "Codex · read-only"+defaults+". "+notePersonal || a.WorkspaceWrite || a.ProjectInstructions || a.MCPServers || a.Skills {
		t.Fatalf("codex %q %+v", row.Policy, a)
	}
}

func TestProfileInEffect(t *testing.T) {
	step := workflow.Step{ID: "a", Type: workflow.Agent, Agent: "claude", Profile: "Writer"}
	original := storage.Profile{ID: "1", Name: "Writer", Agent: "claude", Permission: "workspace-write", Model: "m1", Effort: "low"}
	records := map[string]workflow.AgentRecord{"a": recordFor("claude", original)}
	in := func(recorded map[string]workflow.AgentRecord, runs bool, profiles ...storage.Profile) (storage.Profile, error) {
		return profileInEffect(step, storage.Project{}, profiles, recorded, "a", runs)
	}

	later := original
	later.Name, later.Model, later.Effort = "Renamed", "m2", "high"
	got, err := in(records, true, later)
	check(t, err)
	if got.Name != "Renamed" || got.Model != "m1" || got.Effort != "low" {
		t.Fatalf("%+v", got)
	}
	for name, change := range map[string]func(*storage.Profile){
		"wider": func(p *storage.Profile) { p.Permission = "run-commands" }, "narrower": func(p *storage.Profile) { p.Permission = "read-only" },
		"instructions": func(p *storage.Profile) { p.ProjectInstructions = true }, "mcp": func(p *storage.Profile) { p.MCPServers = true },
		"skills": func(p *storage.Profile) { p.Skills = true }, "agent": func(p *storage.Profile) { p.Agent = "codex" },
		"edit without asking": func(p *storage.Profile) { p.EditWithoutAsking = true },
	} {
		changed := original
		change(&changed)
		if _, err := in(records, true, changed); !errors.Is(err, errProfileChanged) {
			t.Fatalf("%s: %v", name, err)
		}
		// A finished step refuses nothing and keeps what it ran with.
		if got, err := in(records, false, changed); name != "agent" && (err != nil || got.Permission != "workspace-write" || got.MCPServers) {
			t.Fatalf("finished %s: %+v %v", name, got, err)
		}
	}
	// Edit without asking is held in the other direction too.
	auto := original
	auto.EditWithoutAsking = true
	unasked := map[string]workflow.AgentRecord{"a": recordFor("claude", auto)}
	if _, err := in(unasked, true, original); !errors.Is(err, errProfileChanged) {
		t.Fatalf("turned off: %v", err)
	}
	for _, tc := range []struct {
		record  map[string]workflow.AgentRecord
		profile storage.Profile
		want    bool
	}{{unasked, original, true}, {records, auto, false}} {
		if got, err := in(tc.record, false, tc.profile); err != nil || got.EditWithoutAsking != tc.want {
			t.Fatalf("finished: %+v %v", got, err)
		}
	}
	// A record from v1.4.0 has no such field, whatever the run was reviewed
	// with, so it refuses a profile that has the option on.
	old := map[string]workflow.AgentRecord{"a": {Agent: "claude", Profile: "1", Level: "workspace-write", Model: "m1", Effort: "low"}}
	if _, err := in(old, true, auto); !errors.Is(err, errProfileChanged) {
		t.Fatalf("old record: %v", err)
	}
	// Stored where it does not apply, it is not recorded.
	reading := original
	reading.Permission = "read-only"
	stored := reading
	stored.EditWithoutAsking = true
	if _, err := in(map[string]workflow.AgentRecord{"a": recordFor("claude", reading)}, true, stored); err != nil {
		t.Fatalf("not applying: %v", err)
	}
	recreated := original
	recreated.ID = "2"
	if _, err := in(records, true, recreated); !errors.Is(err, errProfileRemoved) {
		t.Fatal(err)
	}
	if _, err := in(map[string]workflow.AgentRecord{}, true, original); !errors.Is(err, errProfileChanged) {
		t.Fatal(err)
	}
	// A run from before records uses the current profile, whatever it says now.
	wider := original
	wider.Permission, wider.MCPServers, wider.Model = "run-commands", true, "m2"
	got, err = in(nil, true, wider)
	check(t, err)
	if got.Permission != "run-commands" || !got.MCPServers || got.Model != "m2" {
		t.Fatalf("%+v", got)
	}
}

// capabilityRun is an app with a Claude that fails, waits or asks when a file
// in its trace directory says so.
type capabilityRun struct {
	t          *testing.T
	ctx        context.Context
	r          *Runs
	execs      *Executions
	req        RunRequest
	bin, trace string
	root       string
	// profile is the profile as first saved.
	profile storage.Profile
}

func newCapabilityRun(t *testing.T, source string, level string) *capabilityRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	c := &capabilityRun{t: t, ctx: ctx, bin: t.TempDir(), trace: t.TempDir(), root: t.TempDir()}
	writeScript(t, filepath.Join(c.bin, "claude"), `dir='`+c.trace+`'
read -r input
echo "$*" >>"$dir/args"
n=0
while [ -f "$dir/hold" ] && [ "$n" -lt 600 ]; do /bin/sleep 0.05; n=$((n+1)); done
`+fakeInit+`if [ -f "$dir/ask" ]; then
  printf '%s\n' '{"type":"control_request","request_id":"q","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"echo one\necho two"}}}'
  read -r reply
fi
if [ -f "$dir/fail" ]; then
  echo '{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"no"}'
else
  echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"CHANGES"}'
fi
`)
	t.Setenv("PATH", c.bin+":/usr/bin:/bin")
	c.r, c.req = runFixtureAt(t, ctx, source, storage.Project{Root: c.root}, t.TempDir())
	c.execs = NewExecutions(c.r.m, c.r.store, events.NewHub(events.HubConfig{}))
	AttachExecutionHub(c.r, c.execs)
	t.Cleanup(func() { ShutdownExecutions(c.execs) })
	c.profile = c.save(storage.Profile{Name: "Writer", Agent: "claude", Permission: level, Model: "m1"})
	return c
}

// save stores a profile and reviews the workflow again, as the app requires.
func (c *capabilityRun) save(p storage.Profile) storage.Profile {
	c.t.Helper()
	p, err := c.r.m.SaveProfile(c.ctx, p)
	check(c.t, err)
	c.review()
	return p
}

func (c *capabilityRun) review() {
	c.t.Helper()
	v, err := c.r.m.ReviewWorkflow(c.ctx, c.req.ProjectID, c.req.WorkflowID)
	check(c.t, err)
	c.req.Digest = v.Digest
	check(c.t, c.r.m.ConfirmWorkflow(c.ctx, c.req.ProjectID, c.req.WorkflowID, c.req.VersionID, c.req.Digest))
}

func (c *capabilityRun) flag(name string, on bool) {
	c.t.Helper()
	path := filepath.Join(c.trace, name)
	if on {
		check(c.t, os.WriteFile(path, []byte("x"), 0600))
	} else {
		check(c.t, os.Remove(path))
	}
}

// starts holds the arguments of every Claude start.
func (c *capabilityRun) starts() []string {
	data, err := os.ReadFile(filepath.Join(c.trace, "args"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	check(c.t, err)
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func (c *capabilityRun) start() string {
	c.t.Helper()
	p, err := c.r.PreviewRun(c.ctx, c.req)
	check(c.t, err)
	run, err := c.r.StartRun(c.ctx, p.Token)
	check(c.t, err)
	return run.ID
}

func (c *capabilityRun) settled(runID string, want storage.Status) storage.RunDetail {
	c.t.Helper()
	detail := waitRunSettled(c.t, c.ctx, c.r, c.execs, runID)
	if detail.Status != want {
		c.t.Fatalf("status = %s, want %s: %+v", detail.Status, want, detail.Steps)
	}
	return detail
}

func (c *capabilityRun) checkpoint(runID string) storage.Checkpoint {
	c.t.Helper()
	cp, err := c.r.m.db.LoadCheckpoint(c.ctx, runID)
	check(c.t, err)
	return cp
}

func (c *capabilityRun) records(runID string) map[string]workflow.AgentRecord {
	c.t.Helper()
	snap, err := c.r.m.db.LoadRunSnapshot(c.ctx, runID)
	check(c.t, err)
	return snap.Frozen.Agents
}

const (
	capabilitySteps = `version: 1
name: Capabilities
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, profile: Writer, prompt: go}
  - {id: second, type: agent, agent: claude, profile: Writer, prompt: go}
`
	capabilityGate = `version: 1
name: Capabilities
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, profile: Writer, prompt: go}
  - {id: gate, type: approval, action: review, target: second}
  - {id: second, type: agent, agent: claude, profile: Writer, prompt: go}
`
	capabilityLoop = `version: 1
name: Capabilities
inputs: {task: {type: string}}
steps:
  - id: review
    type: agent
    agent: claude
    profile: Writer
    prompt: go
    timeout: 1m
    outputs:
      report: {source: final_response, filename: review.md, required: true}
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [CHANGES, PASS]}
  - {id: after, type: agent, agent: claude, profile: Writer, prompt: go, timeout: 1m}
loops:
  - {id: rounds, first: review, last: review, until: {output: verdict, not_equals: CHANGES}, max_rounds: 2}
`
)

// stopped runs a workflow until it needs the named control, and returns that
// control.
func stopped(t *testing.T, kind string) (c *capabilityRun, runID string, next func() error) {
	t.Helper()
	source := capabilitySteps
	switch kind {
	case "approve":
		source = capabilityGate
	case "continue_limit":
		source = capabilityLoop
	}
	c = newCapabilityRun(t, source, "workspace-write")
	switch kind {
	case "retry":
		c.flag("fail", true)
		runID = c.start()
		c.settled(runID, storage.Failed)
		c.flag("fail", false)
		next = func() error {
			_, err := c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
			return err
		}
	case "resume":
		c.flag("hold", true)
		runID = c.start()
		for len(c.starts()) == 0 {
			check(t, c.ctx.Err())
			time.Sleep(10 * time.Millisecond)
		}
		check(t, c.r.PauseRun(c.ctx, runID))
		c.flag("hold", false)
		c.settled(runID, storage.Paused)
		next = func() error { _, err := c.r.ResumeRun(c.ctx, runID); return err }
	case "approve":
		runID = c.start()
		c.settled(runID, storage.AwaitingApproval)
		next = func() error {
			detail, err := c.execs.GetRunSnapshot(c.ctx, runID)
			check(t, err)
			_, err = c.r.DecideApproval(c.ctx, ApprovalDecisionRequest{
				RunID: runID, StepID: "gate", ApprovalID: detail.PendingApproval.ID,
				EvidenceVersion: detail.PendingApproval.EvidenceVersion, Decision: storage.Approved,
			})
			return err
		}
	case "continue_limit":
		runID = c.start()
		c.settled(runID, storage.Paused)
		next = func() error {
			cp := c.checkpoint(runID)
			_, err := c.r.ContinuePastLimit(c.ctx, StepControlRequest{RunID: runID, StepID: cp.Steps[cp.NextStep].StepID, Sequence: cp.LastSequence})
			return err
		}
	}
	return c, runID, next
}

// refused asserts that the control and its preview give the reason and leave
// the run where it was.
func (c *capabilityRun) refused(kind, runID string, next func() error, want error) {
	c.t.Helper()
	before, starts := c.checkpoint(runID), len(c.starts())
	if kind != "approve" {
		p, err := c.r.PreviewControl(c.ctx, ControlPreviewRequest{RunID: runID, Action: kind})
		check(c.t, err)
		if p.Allowed || p.Reason != want.Error() {
			c.t.Fatalf("%s preview: %+v", kind, p)
		}
	}
	if err := next(); err == nil || err.Error() != want.Error() {
		c.t.Fatalf("%s: %v, want %v", kind, err, want)
	}
	after := c.checkpoint(runID)
	if after.Status != before.Status || after.LastSequence != before.LastSequence || len(c.starts()) != starts {
		c.t.Fatalf("%s changed the run: %+v", kind, after)
	}
}

func TestSameRunControlsKeepTheRecord(t *testing.T) {
	for _, kind := range []string{"retry", "resume", "approve", "continue_limit"} {
		t.Run(kind, func(t *testing.T) {
			c, runID, next := stopped(t, kind)
			keys := []string{"first", "second"}
			if kind == "continue_limit" {
				keys = []string{"after", "review"} // one record for every round
			}
			want := workflow.AgentRecord{Agent: "claude", Profile: c.profile.ID, Level: "workspace-write", Model: "m1"}
			records := c.records(runID)
			if len(records) != len(keys) || !reflect.DeepEqual(records[keys[0]], want) || !reflect.DeepEqual(records[keys[1]], want) {
				t.Fatalf("records %+v", records)
			}
			for _, change := range []func(*storage.Profile){
				func(p *storage.Profile) { p.Permission = "run-commands" },
				func(p *storage.Profile) { p.Permission = "read-only" },
				func(p *storage.Profile) { p.ProjectInstructions = true },
				func(p *storage.Profile) { p.MCPServers = true },
				func(p *storage.Profile) { p.EditWithoutAsking = true },
			} {
				p := c.profile
				change(&p)
				c.save(p)
				c.refused(kind, runID, next, errProfileChanged)
			}

			// Restored under another name and with another model, the run goes on
			// with the recorded model.
			p := c.profile
			p.Name, p.Model = "Renamed", "m2"
			c.save(p)
			before := len(c.starts())
			check(t, next())
			c.settled(runID, storage.Completed)
			starts := c.starts()[before:]
			if len(starts) == 0 {
				t.Fatal("nothing ran")
			}
			for _, args := range starts {
				if !strings.Contains(args, "--model m1") {
					t.Fatalf("started with %q", args)
				}
			}
		})
		t.Run(kind+" removed profile", func(t *testing.T) {
			c, runID, next := stopped(t, kind)
			check(t, c.r.m.RemoveProfile(c.ctx, c.profile.ID))
			// A new profile of the same name does not stand in for it.
			c.profile.ID = ""
			c.save(c.profile)
			c.refused(kind, runID, next, errProfileRemoved)
		})
	}
}

func TestRerunAndRunAgainRecordTheCurrentProfile(t *testing.T) {
	c, parent, retryParent := stopped(t, "retry")
	old := c.records(parent)
	p := c.profile
	p.Permission, p.Model = "read-files", "m2"
	c.save(p)
	c.flag("fail", true)
	child, err := c.r.RerunFromStep(c.ctx, LinkedRerunRequest{ParentRunID: parent, StepID: "first", Sequence: c.checkpoint(parent).LastSequence})
	check(t, err)
	c.settled(child.ID, storage.Failed)
	want := workflow.AgentRecord{Agent: "claude", Profile: p.ID, Level: "read-files", Model: "m2"}
	if got := c.records(child.ID); !reflect.DeepEqual(got["first"], want) || !reflect.DeepEqual(got["second"], want) {
		t.Fatalf("child records %+v", got)
	}
	if got := c.records(parent); !reflect.DeepEqual(got["first"], old["first"]) {
		t.Fatalf("parent records changed: %+v", got)
	}
	c.refused("retry", parent, retryParent, errProfileChanged)

	// The child is held to its own record.
	p.Model = "m3"
	c.save(p)
	c.flag("fail", false)
	before := len(c.starts())
	_, err = c.r.RetryStep(c.ctx, StepControlRequest{RunID: child.ID, StepID: "first", Sequence: c.checkpoint(child.ID).LastSequence})
	check(t, err)
	c.settled(child.ID, storage.Completed)
	for _, args := range c.starts()[before:] {
		if !strings.Contains(args, "--model m2") || !strings.HasSuffix(args, "--tools Read,Glob,Grep") {
			t.Fatalf("started with %q", args)
		}
	}

	// A rerun is a new run: it finds the profile by the name the step gives.
	renamed := p
	renamed.Name = "Renamed"
	c.save(renamed)
	if _, err := c.r.RerunFromStep(c.ctx, LinkedRerunRequest{ParentRunID: parent, StepID: "first", Sequence: c.checkpoint(parent).LastSequence}); err == nil {
		t.Fatal("rerun found a renamed profile")
	}
	c.save(p)

	again, err := c.r.RunAgain(c.ctx, parent)
	check(t, err)
	c.settled(again.ID, storage.Completed)
	want.Model = "m3"
	if got := c.records(again.ID); !reflect.DeepEqual(got["first"], want) {
		t.Fatalf("new run records %+v", got)
	}
}

// A run reviewed with Edit without asking keeps it until it is run anew.
func TestRunKeepsEditWithoutAsking(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	on := c.profile
	on.EditWithoutAsking = true
	off := c.profile
	c.save(on)
	c.flag("fail", true)
	runID := c.start()
	c.settled(runID, storage.Failed)
	c.flag("fail", false)
	retry := func() error {
		_, err := c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
		return err
	}
	// unasked lists the steps a new run would edit without asking.
	unasked := func() []string {
		t.Helper()
		p, err := c.r.PreviewRun(c.ctx, c.req)
		check(t, err)
		return p.EditsWithoutAsking
	}

	c.save(off)
	c.refused("retry", runID, retry, errProfileChanged)

	// A new run takes the profile as it is now, and records it.
	child, err := c.r.RerunFromStep(c.ctx, LinkedRerunRequest{ParentRunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
	check(t, err)
	c.settled(child.ID, storage.Completed)
	if got := c.records(child.ID); got["first"].EditWithoutAsking || got["second"].EditWithoutAsking || len(unasked()) != 0 {
		t.Fatalf("child records %+v", got)
	}
	c.save(on)
	again, err := c.r.RunAgain(c.ctx, child.ID)
	check(t, err)
	c.settled(again.ID, storage.Completed)
	if got := c.records(again.ID); !got["first"].EditWithoutAsking || !got["second"].EditWithoutAsking || len(unasked()) != 2 {
		t.Fatalf("new run records %+v", got)
	}

	// Unchanged, the run goes on.
	if !c.records(runID)["first"].EditWithoutAsking {
		t.Fatalf("parent records %+v", c.records(runID))
	}
	check(t, retry())
	c.settled(runID, storage.Completed)
}

// An option that a row keeps at a level where it does not apply changes nothing.
func TestOptionThatDoesNotApplyRefusesNothing(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "read-only")
	c.flag("fail", true)
	runID := c.start()
	c.settled(runID, storage.Failed)
	c.flag("fail", false)
	stored := c.profile
	stored.EditWithoutAsking = true // SaveProfile would refuse it.
	_, err := c.r.m.db.PutProfile(c.ctx, stored)
	check(t, err)
	c.review()
	_, err = c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
	check(t, err)
	c.settled(runID, storage.Completed)
}

func TestDefaultProfileInEffectIsKept(t *testing.T) {
	for _, atStart := range []bool{true, false} {
		t.Run(fmt.Sprint("default at start ", atStart), func(t *testing.T) {
			c := newCapabilityRun(t, "version: 1\nname: Default\ninputs: {task: {type: string}}\nsteps: [{id: first, type: agent, agent: claude, prompt: go}]\n", "workspace-write")
			setDefault := func(id string) {
				t.Helper()
				project, err := c.r.m.db.Projects(c.ctx)
				check(t, err)
				project[0].DefaultProfileID = id
				_, err = c.r.m.SaveProject(c.ctx, project[0])
				check(t, err)
				c.review()
			}
			other := c.save(storage.Profile{Name: "Other", Agent: "claude", Permission: "run-commands", Model: "m9"})
			recorded, level, model := "", "read-only", ""
			if atStart {
				setDefault(c.profile.ID)
				recorded, level, model = c.profile.ID, "workspace-write", "m1"
			}
			c.flag("fail", true)
			runID := c.start()
			c.settled(runID, storage.Failed)
			if got := c.records(runID)["first"]; got.Profile != recorded || got.Level != level || got.Model != model {
				t.Fatalf("record %+v", got)
			}
			setDefault(other.ID)
			c.flag("fail", false)
			_, err := c.r.RetryStep(c.ctx, StepControlRequest{RunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
			check(t, err)
			c.settled(runID, storage.Completed)
			starts := c.starts()
			if starts[1] != starts[0] {
				t.Fatalf("retry started %q, first %q", starts[1], starts[0])
			}
		})
	}
}

func TestFinishedStepWithoutItsProfileDoesNotBlock(t *testing.T) {
	c := newCapabilityRun(t, strings.Replace(capabilitySteps, "profile: Writer", "profile: First", 1), "workspace-write")
	first := c.save(storage.Profile{Name: "First", Agent: "claude", Executable: filepath.Join(c.bin, "claude"), Permission: "read-only"})
	c.profile.Executable = filepath.Join(c.bin, "claude")
	c.save(c.profile)
	// No claude is left on PATH to stand in for the removed profile.
	t.Setenv("PATH", "/usr/bin:/bin")
	c.flag("hold", true)
	runID := c.start()
	for len(c.starts()) == 0 {
		check(t, c.ctx.Err())
		time.Sleep(10 * time.Millisecond)
	}
	check(t, c.r.PauseRun(c.ctx, runID))
	c.flag("hold", false)
	c.settled(runID, storage.Paused)
	check(t, c.r.m.RemoveProfile(c.ctx, first.ID))
	c.review()
	var shown []StepPreview
	c.r.confirm = func(_ context.Context, _ Review, p RunPreview, start bool) bool {
		if start {
			shown = p.Steps
		}
		return true
	}
	_, err := c.r.ResumeRun(c.ctx, runID)
	check(t, err)
	c.settled(runID, storage.Completed)
	if len(shown) != 2 || shown[0].Policy != policyFinishedUnverified || shown[0].Executable != "" || shown[1].Executable == "" {
		t.Fatalf("shown %+v", shown)
	}
}

func TestProfileChangeBetweenPreviewAndStart(t *testing.T) {
	c := newCapabilityRun(t, capabilitySteps, "workspace-write")
	p, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	plan := c.r.pending.plan
	other := *plan
	other.frozen.Agents = map[string]workflow.AgentRecord{"first": {Agent: "claude", Level: "run-commands"}}
	if !samePlan(plan, plan) || samePlan(plan, &other) {
		t.Fatal("the record is not compared")
	}
	changed := c.profile
	changed.Permission = "run-commands"
	_, err = c.r.m.SaveProfile(c.ctx, changed)
	check(t, err)
	if run, err := c.r.StartRun(c.ctx, p.Token); err == nil {
		t.Fatalf("started %s after the profile changed", run.ID)
	}
	if len(c.starts()) != 0 {
		t.Fatal(c.starts())
	}
}

func TestSlashPromptWithMCPServers(t *testing.T) {
	c := newCapabilityRun(t, "version: 1\nname: Slash\ninputs: {task: {type: string}}\nsteps: [{id: first, type: agent, agent: claude, profile: Writer, prompt: \"  /status\"}]\n", "read-only")
	_, err := c.r.PreviewRun(c.ctx, c.req)
	check(t, err)
	p := c.profile
	p.MCPServers = true
	c.save(p)
	if _, err := c.r.PreviewRun(c.ctx, c.req); err == nil || err.Error() != errSlashPrompt.Error() {
		t.Fatalf("preview: %v", err)
	}

	// An input that puts the slash there fails definitely, so retry works.
	c = newCapabilityRun(t, "version: 1\nname: Slash\ninputs: {task: {type: string}}\nsteps: [{id: first, type: agent, agent: claude, profile: Writer, prompt: \"{{ inputs.task }}\"}]\n", "read-only")
	check(t, os.WriteFile(filepath.Join(c.root, ".mcp.json"), []byte(`{"mcpServers":{"probe":{"command":"/bin/false"}}}`), 0600))
	p = c.profile
	p.MCPServers = true
	c.save(p)
	c.req.Inputs = map[string]string{"task": "/status"}
	runID := c.start()
	c.settled(runID, storage.Failed)
	retry, err := c.r.PreviewControl(c.ctx, ControlPreviewRequest{RunID: runID, Action: "retry"})
	check(t, err)
	if cp := c.checkpoint(runID); cp.Uncertain || !retry.Allowed || len(c.starts()) != 0 {
		t.Fatalf("uncertain %v, retry %+v, starts %q", cp.Uncertain, retry, c.starts())
	}
}

// A command question keeps its lines, and a step that can change files holds
// the workspace alone.
func TestCommandQuestionAndWorkspaceLock(t *testing.T) {
	for _, tc := range []struct {
		name, level string
		mcp         bool
		secret      string
	}{
		{"run-commands", "run-commands", false, ""},
		{"read-only with MCP servers", "read-only", true, ""},
		// The app would show the question with this value removed.
		{"secret in the command", "run-commands", false, "echo two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCapabilityRun(t, capabilitySteps, tc.level)
			p := c.profile
			p.MCPServers = tc.mcp
			if tc.mcp {
				check(t, os.WriteFile(filepath.Join(c.root, ".mcp.json"), []byte(`{"mcpServers":{}}`), 0600))
			} else {
				c.flag("ask", true)
			}
			c.flag("hold", true)
			c.save(p)
			if tc.secret != "" {
				c.r.m.secrets = []string{tc.secret}
			}
			runID := c.start()
			for len(c.starts()) == 0 {
				check(t, c.ctx.Err())
				time.Sleep(10 * time.Millisecond)
			}
			snap, err := c.r.m.db.LoadRunSnapshot(c.ctx, runID)
			check(t, err)
			readers := map[string]bool{"first": true, "second": true}
			if l, err := workspace.Acquire(snap.Frozen.Workspace, "reader", snap.Version.Definition.Steps, readers); !errors.Is(err, workspace.ErrBusy) {
				t.Fatalf("a reader got the workspace: %v %v", l, err)
			}
			c.flag("hold", false)
			// Without a question the run finishes by itself.
			if tc.mcp || tc.secret != "" {
				c.settled(runID, storage.Completed)
				return
			}
			for answered := 0; answered < 2; {
				items, err := c.r.PermissionInteractions(c.ctx, runID)
				check(t, err)
				i := slices.IndexFunc(items, func(v PermissionInteraction) bool { return v.Interactive })
				if i < 0 {
					check(t, c.ctx.Err())
					time.Sleep(10 * time.Millisecond)
					continue
				}
				if items[i].Reason != "Run command:\necho one\necho two" {
					t.Fatalf("question %q", items[i].Reason)
				}
				check(t, c.r.RespondPermission(c.ctx, PermissionResponseRequest{RunID: runID, PermissionID: items[i].ID}))
				answered++
			}
			c.settled(runID, storage.Completed)
		})
	}
}

// A rerun copies the parent's prompts, context and timeout, so a change to them
// must not let the child pass as reviewed.
func TestRerunRefusesChangedContent(t *testing.T) {
	for name, change := range map[string]func(c *capabilityRun){
		"timeout": func(c *capabilityRun) {
			settings, err := c.r.m.Settings(c.ctx)
			check(c.t, err)
			settings.TimeoutSeconds += 60
			check(c.t, c.r.m.SaveSettings(c.ctx, settings))
		},
		"prompt file": func(c *capabilityRun) {
			check(c.t, os.WriteFile(filepath.Join(c.root, "prompt.md"), []byte("changed {{ project.context.rules }}"), 0600))
		},
		"context file": func(c *capabilityRun) {
			check(c.t, os.WriteFile(filepath.Join(c.root, "rules.md"), []byte("changed"), 0600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			c := &capabilityRun{t: t, ctx: ctx, bin: t.TempDir(), trace: t.TempDir(), root: t.TempDir()}
			writeScript(t, filepath.Join(c.bin, "claude"), "dir='"+c.trace+"'\n"+`read -r input
echo "$*" >>"$dir/args"
`+fakeInit+`echo '{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"no"}'
`)
			t.Setenv("PATH", c.bin+":/usr/bin:/bin")
			for _, file := range []string{"prompt.md", "rules.md"} {
				text := "original"
				if file == "prompt.md" {
					text += " {{ project.context.rules }}"
				}
				check(t, os.WriteFile(filepath.Join(c.root, file), []byte(text), 0600))
			}
			c.r, c.req = runFixtureAt(t, ctx, `version: 1
name: Content
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, prompt_file: prompt.md}
  - {id: second, type: command, executable: "true"}
`, storage.Project{Root: c.root, ContextFiles: map[string]string{"rules": "rules.md"}}, t.TempDir())
			c.execs = NewExecutions(c.r.m, c.r.store, events.NewHub(events.HubConfig{}))
			AttachExecutionHub(c.r, c.execs)
			t.Cleanup(func() { ShutdownExecutions(c.execs) })
			c.review()
			runID := c.start()
			c.settled(runID, storage.Failed)
			change(c)
			c.review()
			_, err := c.r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: runID, StepID: "first", Sequence: c.checkpoint(runID).LastSequence})
			if err == nil || len(c.starts()) != 1 {
				t.Fatalf("rerun with a changed %s: %v, starts %q", name, err, c.starts())
			}
		})
	}
}
