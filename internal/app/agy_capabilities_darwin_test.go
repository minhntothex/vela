package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/agy"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestAGYProfileValidationRules(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	n := 0
	for _, level := range []string{"", "read-only", "read-files", "workspace-write", "run-commands", "admin"} {
		for bits := range 16 {
			n++
			p := storage.Profile{
				Name: fmt.Sprintf("agy-%d", n), Agent: "agy", Permission: level,
				Model: "gemini-4-neon", Effort: "medium",
				ProjectInstructions: bits&1 != 0, MCPServers: bits&2 != 0, Skills: bits&4 != 0, EditWithoutAsking: bits&8 != 0,
			}
			var want error
			switch {
			case level == "admin" || level == "read-files":
				want = errPermission
			case p.Skills:
				want = errSkills
			case p.MCPServers:
				want = errAGYMCP
			case p.EditWithoutAsking:
				want = errAutoEdit
			}
			saved, err := m.SaveProfile(t.Context(), p)
			if !errors.Is(err, want) {
				t.Fatalf("%+v: %v, want %v", p, err, want)
			}
			if want == nil {
				wantLevel := level
				if wantLevel == "" {
					wantLevel = "read-only"
				}
				if saved.Permission != wantLevel || saved.ProjectInstructions != p.ProjectInstructions || saved.MCPServers || saved.Skills || saved.EditWithoutAsking {
					t.Fatalf("saved %+v from %+v", saved, p)
				}
			}
		}
	}

	// Required model and effort, and effort/model format checks.
	for _, tc := range []struct {
		name    string
		model   string
		eff     string
		wantMsg string
	}{
		{"missing model", "", "medium", "Choose a model for Antigravity."},
		{"missing effort", "gemini-4-neon", "", "Choose an effort for Antigravity:"},
		{"max effort refused", "gemini-4-neon", "max", "Choose an effort for Antigravity:"},
		{"bad model", "bad model", "medium", "Enter a model ID or alias"},
		{"xhigh accepted", "gemini-4-neon", "xhigh", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.SaveProfile(t.Context(), storage.Profile{
				Name: "opt-" + tc.name, Agent: "agy", Permission: "read-only",
				Model: tc.model, Effort: tc.eff,
			})
			if tc.wantMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
					t.Fatalf("got %v, want substring %q", err, tc.wantMsg)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	// Unknown agent error names all three agents.
	if _, err := m.SaveProfile(t.Context(), storage.Profile{Name: "bad", Agent: "other"}); err == nil || err.Error() != "Choose Claude Code, Codex or Antigravity." {
		t.Fatalf("unknown agent error = %v", err)
	}
}

func TestAGYWorkflowValidationAndChoices(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	def := workflow.Definition{
		Version: 1, Name: "AGY flow",
		Steps: []workflow.Step{{ID: "plan", Type: workflow.Agent, Agent: "agy", Prompt: "Check."}},
	}
	if err := m.ValidateWorkflow(def); err != nil {
		t.Fatalf("ValidateWorkflow(agy): %v", err)
	}

	bad := def
	bad.Steps = []workflow.Step{{ID: "plan", Type: workflow.Agent, Agent: "other", Prompt: "Check."}}
	if err := m.ValidateWorkflow(bad); err == nil || !strings.Contains(err.Error(), "Choose Claude Code, Codex or Antigravity.") {
		t.Fatalf("unknown agent workflow error = %v", err)
	}

	// Step model/effort overrides for AGY require both values and reject max.
	if err := m.checkChoices(def, map[string]ModelChoice{"plan": {Model: "gemini-4-neon", Effort: "high"}}); err != nil {
		t.Fatalf("valid AGY choice failed: %v", err)
	}
	for _, tc := range []struct {
		choice  ModelChoice
		wantMsg string
	}{
		{ModelChoice{Model: "", Effort: "high"}, "Choose a model for Antigravity."},
		{ModelChoice{Model: "gemini-4-neon", Effort: ""}, "Choose an effort for Antigravity:"},
		{ModelChoice{Model: "gemini-4-neon", Effort: "max"}, "Choose an effort for Antigravity:"},
	} {
		err := m.checkChoices(def, map[string]ModelChoice{"plan": tc.choice})
		if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
			t.Fatalf("choice %+v: got %v, want substring %q", tc.choice, err, tc.wantMsg)
		}
	}
}

func TestAGYProfileRequiredAndConfigure(t *testing.T) {
	// AGY step without a profile is refused instead of falling back to an empty profile.
	if _, err := profileFor(workflow.Step{ID: "plan", Type: workflow.Agent, Agent: "agy"}, storage.Project{}, nil); !errors.Is(err, errAGYProfile) {
		t.Fatalf("profileFor without profile = %v, want %v", err, errAGYProfile)
	}

	// configure builds agy.Adapter with Level, Model, Effort, Instructions, and Ask for writing levels.
	bin := filepath.Join(t.TempDir(), "agy")
	writeScript(t, bin, "exit 0\n")
	for _, tc := range []struct {
		level string
		asks  bool
	}{
		{"read-only", false},
		{"workspace-write", true},
		{"run-commands", true},
	} {
		l := &launchPlan{
			adapters: stepAdapters{}, binaries: map[string]os.FileInfo{},
			askPermission: (&Runs{}).askPermission,
		}
		p := storage.Profile{
			Name: "AGY", Agent: "agy", Executable: bin, Permission: tc.level,
			Model: "gemini-4-neon", Effort: "medium", ProjectInstructions: true,
		}
		row, err := l.configure(workflow.Step{ID: "plan", Type: workflow.Agent, Agent: "agy"}, p, false)
		check(t, err)
		a, ok := l.adapters["plan"].(agy.Adapter)
		if !ok {
			t.Fatalf("level %s: adapter type = %T, want agy.Adapter", tc.level, l.adapters["plan"])
		}
		if a.Level != agy.Level(tc.level) || a.Model != "gemini-4-neon" || a.Effort != "medium" || !a.Instructions || (a.Ask != nil) != tc.asks {
			t.Fatalf("level %s: adapter = %+v", tc.level, a)
		}
		if row.Capabilities == nil || row.Capabilities.Agent != "agy" || row.Capabilities.Level != tc.level {
			t.Fatalf("level %s: capabilities = %+v", tc.level, row.Capabilities)
		}
	}
}

func TestAGYCapabilitiesWordsAndNotes(t *testing.T) {
	for _, tc := range []struct {
		level string
		inst  bool
		words string
		notes []string
	}{
		{
			level: "read-only", inst: false,
			words: "Antigravity · read-only · reads files in the project",
			notes: []string{noteAGYPrivate, noteAGYFileList},
		},
		{
			level: "read-only", inst: true,
			words: "Antigravity · read-only · reads files in the project · project instructions",
			notes: []string{noteAGYPrivate, noteAGYFileList},
		},
		{
			level: "workspace-write", inst: false,
			words: "Antigravity · workspace-write · reads and writes files in the project, asks before each write",
			notes: []string{noteAGYPrivate, noteAGYFileList, noteDenied},
		},
		{
			level: "workspace-write", inst: true,
			words: "Antigravity · workspace-write · reads and writes files in the project, asks before each write · project instructions",
			notes: []string{noteAGYPrivate, noteAGYFileList, noteDenied},
		},
		{
			level: "run-commands", inst: false,
			words: "Antigravity · run-commands · reads, writes and runs commands, asks before every command",
			notes: []string{noteAGYPrivate, noteAGYSandbox, noteAGYUnasked, noteAGYRelies, noteDenied},
		},
		{
			level: "run-commands", inst: true,
			words: "Antigravity · run-commands · reads, writes and runs commands, asks before every command · project instructions",
			notes: []string{noteAGYPrivate, noteAGYSandbox, noteAGYUnasked, noteAGYRelies, noteDenied},
		},
	} {
		p := storage.Profile{
			Agent: "agy", Permission: tc.level, ProjectInstructions: tc.inst,
			Model: "gemini-4-neon", Effort: "medium",
		}
		c := capabilitiesOf("agy", p)
		if got := c.words(); got != tc.words {
			t.Fatalf("%s inst=%t words:\n got: %q\nwant: %q", tc.level, tc.inst, got, tc.words)
		}
		if !slices.Equal(c.Notes, tc.notes) {
			t.Fatalf("%s inst=%t notes:\n got: %#v\nwant: %#v", tc.level, tc.inst, c.Notes, tc.notes)
		}
	}
}

func buildOfflineAgentCLI(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	bin := filepath.Join(t.TempDir(), "agentcli")
	check(t, exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", bin, "../../testdata/agentcli").Run())
	check(t, exec.CommandContext(ctx, bin, "--version").Run())
	return bin
}

func writeModeWrapper(t *testing.T, dir, name, bin, mode, project, fixtureDir string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	env := fmt.Sprintf("VELA_FIXTURE_MODE=%s", mode)
	if project != "" {
		env += fmt.Sprintf(" VELA_FIXTURE_PROJECT=%q", project)
	}
	if fixtureDir != "" {
		env += fmt.Sprintf(" VELA_FIXTURE_DIR=%q", fixtureDir)
	}
	writeScript(t, p, fmt.Sprintf("%s exec %q \"$@\"\n", env, bin))
	return p
}

func TestAGYDetectProfile(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	bin := buildOfflineAgentCLI(t)
	m := open(t, filepath.Join(dir, "db"))
	local := NewLocal(m, func(context.Context, string, string, bool) bool { return true })

	okBin := writeModeWrapper(t, dir, "agy-ok", bin, "agy-success", "", "")
	pOK, err := m.SaveProfile(ctx, storage.Profile{
		Name: "AGY OK", Agent: "agy", Executable: okBin, Permission: "read-only",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)
	det, err := local.DetectProfile(ctx, pOK.ID)
	check(t, err)
	if det.Version != agy.TestedVersion || det.Authentication != "Unknown" || det.Interrupt != "Available" {
		t.Fatalf("DetectProfile(1.6.4) = %+v", det)
	}

	verBin := writeModeWrapper(t, dir, "agy-ver", bin, "agy-version", "", "")
	pVer, err := m.SaveProfile(ctx, storage.Profile{
		Name: "AGY BadVer", Agent: "agy", Executable: verBin, Permission: "read-only",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)
	if _, err := local.DetectProfile(ctx, pVer.ID); err == nil || err.Error() != "Vela works with Antigravity 1.6.4. This is 1.6.5." {
		t.Fatalf("DetectProfile(1.6.5) err = %v", err)
	}

	badBin := filepath.Join(dir, "agy-fail")
	writeScript(t, badBin, "exit 1\n")
	pBad, err := m.SaveProfile(ctx, storage.Profile{
		Name: "AGY Fail", Agent: "agy", Executable: badBin, Permission: "read-only",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)
	if _, err := local.DetectProfile(ctx, pBad.ID); err == nil || err.Error() != "agent check failed" {
		t.Fatalf("DetectProfile(fail) err = %v", err)
	}
}

func TestAGYPreviewPrefixAndRefusals(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	ws := filepath.Join(dir, "workspace")
	check(t, os.Mkdir(ws, 0o700))
	ws, err := filepath.EvalSymlinks(ws)
	check(t, err)
	m := open(t, filepath.Join(dir, "vela.db"))
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	defer store.Close()
	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	agyDir := filepath.Join(dir, "agy")
	AttachAGYDir(r, agyDir)

	agyBin := filepath.Join(dir, "agy-bin")
	writeScript(t, agyBin, "exit 0\n")
	_, err = m.SaveProfile(ctx, storage.Profile{
		Name: "AGY Reader", Agent: "agy", Executable: agyBin, Permission: "read-only",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)

	proj, err := m.SaveProject(ctx, storage.Project{Name: "Demo", Root: ws, WorkingDirectory: "."})
	check(t, err)

	reviewAndPreview := func(def workflow.Definition, inputs map[string]string) (RunPreview, error) {
		w, err := m.SaveWorkflow(ctx, Workflow{Definition: def})
		check(t, err)
		rev, err := m.ReviewWorkflow(ctx, proj.ID, w.ID)
		check(t, err)
		check(t, m.ConfirmWorkflow(ctx, proj.ID, w.ID, rev.Workflow.VersionID, rev.Digest))
		return r.PreviewRun(ctx, RunRequest{
			ProjectID: proj.ID, WorkflowID: w.ID, VersionID: rev.Workflow.VersionID, Digest: rev.Digest, Inputs: inputs,
		})
	}

	// 1. Normal preview includes ProjectPromptPrefix and noteAGYFileList, and does NOT create agyDir.
	prev, err := reviewAndPreview(workflow.Definition{
		Version: 1, Name: "Normal",
		Steps: []workflow.Step{{ID: "scan", Type: workflow.Agent, Agent: "agy", Profile: "AGY Reader", Prompt: "Inspect."}},
	}, nil)
	check(t, err)
	wantPrefix := agy.ProjectPromptPrefix(agy.ReadOnly, ws)
	if !strings.HasPrefix(prev.Steps[0].Prompt, wantPrefix+"\n\nInspect.") {
		t.Fatalf("preview prompt = %q, want prefix %q", prev.Steps[0].Prompt, wantPrefix)
	}
	if !slices.Contains(prev.Steps[0].Capabilities.Notes, noteAGYFileList) {
		t.Fatalf("notes = %#v, want %q", prev.Steps[0].Capabilities.Notes, noteAGYFileList)
	}
	if _, err := os.Lstat(agyDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("agyDir created at preview: err=%v", err)
	}

	// 2. Prompt starting with "/" refused (both raw and via input).
	if _, err := reviewAndPreview(workflow.Definition{
		Version: 1, Name: "SlashRaw",
		Steps: []workflow.Step{{ID: "scan", Type: workflow.Agent, Agent: "agy", Profile: "AGY Reader", Prompt: "  /compact"}},
	}, nil); !errors.Is(err, errAGYSlashPrompt) {
		t.Fatalf("raw slash prompt err = %v, want %v", err, errAGYSlashPrompt)
	}
	if _, err := reviewAndPreview(workflow.Definition{
		Version: 1, Name: "SlashInput",
		Inputs: map[string]workflow.Input{"task": {Type: "string", Required: true}},
		Steps:  []workflow.Step{{ID: "scan", Type: workflow.Agent, Agent: "agy", Profile: "AGY Reader", Prompt: "{{ inputs.task }}"}},
	}, map[string]string{"task": "/tmp/file"}); !errors.Is(err, errAGYSlashPrompt) {
		t.Fatalf("resolved slash prompt err = %v, want %v", err, errAGYSlashPrompt)
	}

	// 3. Session continuity is accepted in preview for AGY (same agent only).
	sessPrev, err := reviewAndPreview(workflow.Definition{
		Version: 1, Name: "Sessions",
		Steps: []workflow.Step{
			{ID: "first", Type: workflow.Agent, Agent: "agy", Profile: "AGY Reader", Prompt: "First."},
			{ID: "second", Type: workflow.Agent, Agent: "agy", Profile: "AGY Reader", Continue: "first", Prompt: "Second."},
		},
	}, nil)
	check(t, err)
	if len(sessPrev.Steps) != 2 || !sessPrev.Steps[0].KeepsSession || sessPrev.Steps[1].Continues != "first" {
		t.Fatalf("AGY session preview = %+v", sessPrev.Steps)
	}
	if err := m.ValidateWorkflow(workflow.Definition{
		Version: 1, Name: "CrossAgent",
		Steps: []workflow.Step{
			{ID: "first", Type: workflow.Agent, Agent: "claude", Prompt: "First."},
			{ID: "second", Type: workflow.Agent, Agent: "agy", Continue: "first", Prompt: "Second."},
		},
	}); err == nil {
		t.Fatal("cross-agent continue claude->agy was accepted")
	}

	// 4. Workspace path with rule characters refused in preview.
	badWS := filepath.Join(dir, "bad[ws]")
	check(t, os.Mkdir(badWS, 0o700))
	badProj, err := m.SaveProject(ctx, storage.Project{Name: "BadWS", Root: badWS, WorkingDirectory: "."})
	check(t, err)
	w, err := m.SaveWorkflow(ctx, Workflow{Definition: workflow.Definition{
		Version: 1, Name: "BadWSFlow",
		Steps: []workflow.Step{{ID: "scan", Type: workflow.Agent, Agent: "agy", Profile: "AGY Reader", Prompt: "Inspect."}},
	}})
	check(t, err)
	rev, err := m.ReviewWorkflow(ctx, badProj.ID, w.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, badProj.ID, w.ID, rev.Workflow.VersionID, rev.Digest))
	if _, err := r.PreviewRun(ctx, RunRequest{
		ProjectID: badProj.ID, WorkflowID: w.ID, VersionID: rev.Workflow.VersionID, Digest: rev.Digest,
	}); !errors.Is(err, errAGYWorkspace) {
		t.Fatalf("bad workspace err = %v, want %v", err, errAGYWorkspace)
	}
}

func waitAGYRunDone(t *testing.T, m *Management, runID string) storage.RunDetail {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		d, err := m.db.LoadRunDetail(t.Context(), runID)
		check(t, err)
		switch d.Status {
		case storage.Completed, storage.Failed, storage.Cancelled:
			return d
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("run %s did not finish in time", runID)
	return storage.RunDetail{}
}

func assertNoLeftoverAGYAttempts(t *testing.T, agyDir string) {
	t.Helper()
	entries, err := os.ReadDir(agyDir)
	check(t, err)
	if len(entries) != 0 {
		t.Fatalf("leftover entries in %s: %v", agyDir, entries)
	}
}

func TestAGYEndToEndOffline(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	ws := filepath.Join(dir, "workspace")
	check(t, os.Mkdir(ws, 0o700))
	ws, err := filepath.EvalSymlinks(ws)
	check(t, err)
	bin := buildOfflineAgentCLI(t)

	m := open(t, filepath.Join(dir, "vela.db"))
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	defer store.Close()
	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	defer ShutdownRuns(r)
	agyDir := filepath.Join(dir, "agy")
	AttachAGYDir(r, agyDir)

	proj, err := m.SaveProject(ctx, storage.Project{Name: "Demo", Root: ws, WorkingDirectory: "."})
	check(t, err)

	startWorkflow := func(def workflow.Definition) (RunResult, error) {
		w, err := m.SaveWorkflow(ctx, Workflow{Definition: def})
		check(t, err)
		rev, err := m.ReviewWorkflow(ctx, proj.ID, w.ID)
		check(t, err)
		check(t, m.ConfirmWorkflow(ctx, proj.ID, w.ID, rev.Workflow.VersionID, rev.Digest))
		prev, err := r.PreviewRun(ctx, RunRequest{
			ProjectID: proj.ID, WorkflowID: w.ID, VersionID: rev.Workflow.VersionID, Digest: rev.Digest,
		})
		check(t, err)
		return r.StartRun(ctx, prev.Token)
	}

	// 1. Read-only to completed step with output; agyDir created (0700) on start and empty after attempt.
	roBin := writeModeWrapper(t, dir, "agy-ro", bin, "agy-success", ws, "")
	_, err = m.SaveProfile(ctx, storage.Profile{
		Name: "AGY RO", Agent: "agy", Executable: roBin, Permission: "read-only",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)
	res, err := startWorkflow(workflow.Definition{
		Version: 1, Name: "RO",
		Steps: []workflow.Step{{
			ID: "scan", Type: workflow.Agent, Agent: "agy", Profile: "AGY RO", Prompt: "Check.",
			Outputs: map[string]workflow.Output{"report": {Source: workflow.FinalResponse, Filename: "report.md"}},
		}},
	})
	check(t, err)
	d := waitAGYRunDone(t, m, res.ID)
	if d.Status != storage.Completed || len(d.Steps[0].Attempts[0].Artifacts) != 1 {
		t.Fatalf("read-only run = %+v", d)
	}
	info, err := os.Lstat(agyDir)
	check(t, err)
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("agyDir mode = %o, want 0700", info.Mode().Perm())
	}
	assertNoLeftoverAGYAttempts(t, agyDir)

	// 2. Workspace-write: permission allowed, then permission denied.
	wwBin := writeModeWrapper(t, dir, "agy-ww", bin, "agy-write", ws, "")
	_, err = m.SaveProfile(ctx, storage.Profile{
		Name: "AGY WW", Agent: "agy", Executable: wwBin, Permission: "workspace-write",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)
	for _, allow := range []bool{true, false} {
		res, err := startWorkflow(workflow.Definition{
			Version: 1, Name: fmt.Sprintf("WW-%t", allow),
			Steps: []workflow.Step{{ID: "edit", Type: workflow.Agent, Agent: "agy", Profile: "AGY WW", Prompt: "Edit."}},
		})
		check(t, err)
		var perm PermissionInteraction
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			list, err := r.PermissionInteractions(ctx, res.ID)
			check(t, err)
			if len(list) > 0 {
				perm = list[0]
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if perm.ID == "" || perm.Provider != "agy" {
			t.Fatalf("allow=%t permission = %+v", allow, perm)
		}
		check(t, r.RespondPermission(ctx, PermissionResponseRequest{RunID: res.ID, PermissionID: perm.ID, Allow: allow}))
		d := waitAGYRunDone(t, m, res.ID)
		want := storage.Completed
		if !allow {
			want = storage.Failed
		}
		if d.Status != want {
			t.Fatalf("allow=%t status = %s, want %s", allow, d.Status, want)
		}
		assertNoLeftoverAGYAttempts(t, agyDir)
	}

	// 3. Stopped run (cancelled while active).
	fixDir := filepath.Join(dir, "fixture")
	check(t, os.Mkdir(fixDir, 0o700))
	hangBin := writeModeWrapper(t, dir, "agy-hang", bin, "agy-hang", ws, fixDir)
	_, err = m.SaveProfile(ctx, storage.Profile{
		Name: "AGY Hang", Agent: "agy", Executable: hangBin, Permission: "read-only",
		Model: "gemini-4-hydrogen", Effort: "low",
	})
	check(t, err)
	res, err = startWorkflow(workflow.Definition{
		Version: 1, Name: "Stop",
		Steps: []workflow.Step{{ID: "wait", Type: workflow.Agent, Agent: "agy", Profile: "AGY Hang", Prompt: "Wait."}},
	})
	check(t, err)
	// Wait briefly for the step to enter running state, then cancel.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := m.db.LoadRunDetail(ctx, res.ID)
		check(t, err)
		if len(snap.Steps) > 0 && snap.Steps[0].Status == storage.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	check(t, r.CancelActiveRun(ctx, res.ID))
	d = waitAGYRunDone(t, m, res.ID)
	if d.Status != storage.Cancelled {
		t.Fatalf("stopped run status = %s, want cancelled", d.Status)
	}
	assertNoLeftoverAGYAttempts(t, agyDir)

	// 4. Mixed workflow: Claude, Codex, and AGY in one workflow, all offline.
	claudeBin := writeModeWrapper(t, dir, "claude-ok", bin, "claude-success", "", "")
	codexBin := writeModeWrapper(t, dir, "codex-ok", bin, "codex-success", "", "")
	_, err = m.SaveProfile(ctx, storage.Profile{Name: "Claude RO", Agent: "claude", Executable: claudeBin, Permission: "read-only"})
	check(t, err)
	_, err = m.SaveProfile(ctx, storage.Profile{Name: "Codex RO", Agent: "codex", Executable: codexBin, Permission: "read-only"})
	check(t, err)
	res, err = startWorkflow(workflow.Definition{
		Version: 1, Name: "Mixed",
		Steps: []workflow.Step{
			{ID: "c1", Type: workflow.Agent, Agent: "claude", Profile: "Claude RO", Prompt: "Plan.",
				Outputs: map[string]workflow.Output{"out": {Source: workflow.FinalResponse, Filename: "c1.md"}}},
			{ID: "c2", Type: workflow.Agent, Agent: "codex", Profile: "Codex RO", Prompt: "Review {{ steps.c1.outputs.out.content }}.",
				Outputs: map[string]workflow.Output{"out": {Source: workflow.FinalResponse, Filename: "c2.md"}}},
			{ID: "c3", Type: workflow.Agent, Agent: "agy", Profile: "AGY RO", Prompt: "Verify {{ steps.c2.outputs.out.content }}.",
				Outputs: map[string]workflow.Output{"out": {Source: workflow.FinalResponse, Filename: "c3.md"}}},
		},
	})
	check(t, err)
	d = waitAGYRunDone(t, m, res.ID)
	if d.Status != storage.Completed {
		t.Fatalf("mixed workflow status = %s (%+v)", d.Status, d.Steps)
	}
	for _, st := range d.Steps {
		if st.Status != storage.Completed || len(st.Attempts) == 0 || len(st.Attempts[0].Artifacts) != 1 {
			t.Fatalf("mixed step %s = %+v", st.StepID, st)
		}
	}
	assertNoLeftoverAGYAttempts(t, agyDir)

	// 5. Private folder that is a symlink -> StartRun refused cleanly.
	realTarget := filepath.Join(dir, "target")
	check(t, os.Mkdir(realTarget, 0o700))
	linkDir := filepath.Join(dir, "agy-link")
	check(t, os.Symlink(realTarget, linkDir))
	AttachAGYDir(r, linkDir)
	if _, err := startWorkflow(workflow.Definition{
		Version: 1, Name: "LinkFail",
		Steps: []workflow.Step{{ID: "scan", Type: workflow.Agent, Agent: "agy", Profile: "AGY RO", Prompt: "Check."}},
	}); !errors.Is(err, errAGYPrivateDir) {
		t.Fatalf("symlink agyDir err = %v, want %v", err, errAGYPrivateDir)
	}
}
