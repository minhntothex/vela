package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, path string) *Management {
	t.Helper()
	db, err := storage.Open(t.Context(), path)
	check(t, err)
	t.Cleanup(func() { db.Close() })
	return New(db, "opaque-private-marker")
}

func sample(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../docs/examples/feature.yaml")
	check(t, err)
	return string(data)
}

func TestCatalogReopenAndRemoval(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "db")
	m := open(t, path)
	settings, err := m.Settings(ctx)
	check(t, err)
	if settings.MaxAttempts != 1 || settings.Theme != "system" || settings.MaxConcurrentRuns != 1 {
		t.Fatal(settings)
	}
	settings.Theme = "dark"
	settings.Notifications = true
	settings.MaxConcurrentRuns = 3
	check(t, m.SaveSettings(ctx, settings))
	profile, err := m.SaveProfile(ctx, storage.Profile{Name: "writer", Agent: "codex"})
	check(t, err)
	if profile.Permission != "read-only" {
		t.Fatal(profile)
	}
	profile.Model = "model"
	profile, err = m.SaveProfile(ctx, profile)
	check(t, err)
	root := t.TempDir()
	file := filepath.Join(root, "rules.md")
	check(t, os.WriteFile(file, []byte("source"), 0600))
	project, err := m.SaveProject(ctx, storage.Project{Name: "original", Root: root, ContextFiles: map[string]string{"rules": "rules.md"}, DefaultProfileID: profile.ID})
	check(t, err)
	project.Name = "edited"
	project, err = m.SaveProject(ctx, project)
	check(t, err)
	check(t, m.SelectProject(ctx, project.ID))
	check(t, m.db.Close())
	m = open(t, path)
	got, err := m.Settings(ctx)
	check(t, err)
	profiles, err := m.ListProfiles(ctx)
	check(t, err)
	projects, err := m.ListProjects(ctx)
	check(t, err)
	active, err := m.ActiveProject(ctx)
	check(t, err)
	if got != settings || !reflect.DeepEqual(profiles, []storage.Profile{profile}) || !reflect.DeepEqual(projects, []storage.Project{project}) || active != project.ID {
		t.Fatal(got, projects, profiles, active)
	}
	if m.RemoveProfile(ctx, profile.ID) == nil {
		t.Fatal("deleted referenced profile")
	}
	check(t, m.RemoveProject(ctx, project.ID))
	check(t, m.RemoveProfile(ctx, profile.ID))
	active, err = m.ActiveProject(ctx)
	check(t, err)
	data, err := os.ReadFile(file)
	check(t, err)
	if active != "" || string(data) != "source" {
		t.Fatal("project removal changed files or left selection")
	}
	if _, err = m.SaveProject(ctx, project); err == nil {
		t.Fatal("stale edit resurrected project")
	}
}

func TestWorkflowYAMLEdit(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "db"))
	project, err := m.SaveProject(ctx, storage.Project{Name: "A", Root: t.TempDir()})
	check(t, err)
	w, err := m.ImportWorkflow(ctx, markWorkflow)
	check(t, err)
	review, err := m.ReviewWorkflow(ctx, project.ID, w.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, review.Digest))
	source, err := m.ExportWorkflow(ctx, w.ID)
	check(t, err)
	for _, invalid := range []string{
		"version: 1\nunknown: opaque-private-marker",
		strings.Replace(source, "inputs.task", "inputs.missing", 1),
		strings.Replace(source, "type: command", "type: command\n      accepted_exit_codes: [256]", 1),
		strings.Replace(source, "Synthetic", "opaque-private-marker", 1),
	} {
		_, want := m.ImportWorkflow(ctx, invalid)
		_, save := m.SaveWorkflowYAML(ctx, w.ID, w.VersionID, invalid)
		validate := m.ValidateWorkflowYAML(invalid)
		if want == nil || validate == nil || save == nil || validate.Error() != want.Error() || save.Error() != want.Error() || strings.Contains(save.Error(), "opaque-private-marker") {
			t.Fatalf("import %v, validate %v, save %v", want, validate, save)
		}
	}
	edited := strings.Replace(source, "Synthetic", "Edited", 1)
	check(t, m.ValidateWorkflowYAML(edited))
	next, err := m.SaveWorkflowYAML(ctx, w.ID, w.VersionID, edited)
	check(t, err)
	if next.ID != w.ID || next.VersionID == w.VersionID || next.Definition.Name != "Edited" {
		t.Fatal(next)
	}
	for _, key := range [][2]string{{w.ID, w.VersionID}, {"", ""}, {w.ID, ""}} {
		if _, err := m.SaveWorkflowYAML(ctx, key[0], key[1], source); !errors.Is(err, errStaleWorkflow) {
			t.Fatal(err)
		}
	}
	heads, err := m.ListWorkflows(ctx)
	check(t, err)
	if len(heads) != 1 || heads[0].VersionID != next.VersionID {
		t.Fatal(heads)
	}
	if _, err := PrepareSnapshot(ctx, m, "blocked", project.ID, w.ID, workflow.NonsecretInputs{"task": "test"}); !errors.Is(err, ErrReviewRequired) {
		t.Fatal(err)
	}
}

func TestImportedReviewAndVersioning(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "db")
	m := open(t, path)
	project, err := m.SaveProject(ctx, storage.Project{Name: "A", Root: t.TempDir()})
	check(t, err)
	other, err := m.SaveProject(ctx, storage.Project{Name: "B", Root: t.TempDir()})
	check(t, err)
	w, err := m.ImportWorkflow(ctx, sample(t))
	check(t, err)
	yaml, err := m.ExportWorkflow(ctx, w.ID)
	check(t, err)
	parsed, err := workflow.Parse(strings.NewReader(yaml))
	check(t, err)
	if len(parsed.Steps) != 6 || !reflect.DeepEqual(parsed, w.Definition) {
		t.Fatal("round trip")
	}
	inputs := workflow.NonsecretInputs{"task": "synthetic"}
	blocked := func(project, id string) {
		t.Helper()
		if _, err := PrepareSnapshot(ctx, m, "blocked", project, id, inputs); !errors.Is(err, ErrReviewRequired) {
			t.Fatal(err)
		}
		if _, err := m.db.LoadRunSnapshot(ctx, "blocked"); err == nil {
			t.Fatal("unreviewed snapshot")
		}
	}
	blocked(project.ID, w.ID)
	if _, err = m.db.CreateRunSnapshot(ctx, "unsafe", w.VersionID, project.Root, inputs); err == nil {
		t.Fatal("bypassed review")
	}
	review, err := m.ReviewWorkflow(ctx, project.ID, w.ID)
	check(t, err)
	if review.Trusted || review.Workflow.VersionID != w.VersionID || len(review.Digest) != 64 {
		t.Fatal(review)
	}
	if m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, "wrong") == nil {
		t.Fatal("accepted wrong digest")
	}
	check(t, m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, review.Digest))
	check(t, m.db.Close())
	m = open(t, path)
	reopened, err := m.ReviewWorkflow(ctx, project.ID, w.ID)
	check(t, err)
	if !reopened.Trusted {
		t.Fatal("review lost")
	}
	blocked(other.ID, w.ID)
	dup, err := m.DuplicateWorkflow(ctx, w.ID, "copy")
	check(t, err)
	blocked(project.ID, dup.ID)
	snap, err := PrepareSnapshot(ctx, m, "allowed", project.ID, w.ID, inputs)
	check(t, err)
	check(t, m.RevokeWorkflow(ctx, project.ID, w.VersionID))
	if _, err = m.db.StartRun(ctx, "allowed"); err == nil {
		t.Fatal("revoked snapshot started")
	}
	blocked(project.ID, w.ID)
	check(t, m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, review.Digest))
	if _, err = m.db.StartRun(ctx, "allowed"); err != nil {
		t.Fatal("reviewed snapshot blocked", err)
	}
	w.Definition.Name = "edited"
	edited, err := m.SaveWorkflow(ctx, w)
	check(t, err)
	if _, err = m.SaveWorkflow(ctx, w); err == nil {
		t.Fatal("stale edit")
	}
	blocked(project.ID, w.ID)
	if m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, review.Digest) == nil {
		t.Fatal("accepted old version")
	}
	check(t, m.RemoveWorkflow(ctx, w.ID, edited.VersionID))
	heads, err := m.ListWorkflows(ctx)
	check(t, err)
	if len(heads) != 1 || heads[0].ID != dup.ID {
		t.Fatal(heads)
	}
	after, err := m.db.LoadRunSnapshot(ctx, "allowed")
	check(t, err)
	if !reflect.DeepEqual(snap, after) {
		t.Fatal("history lost")
	}
}

func TestReviewBindsFilesAndConfig(t *testing.T) {
	ctx := t.Context()
	m := open(t, filepath.Join(t.TempDir(), "db"))
	root := t.TempDir()
	path := filepath.Join(root, "prompt.md")
	check(t, os.WriteFile(path, []byte("first"), 0600))
	p, err := m.SaveProject(ctx, storage.Project{Name: "demo", Root: root})
	check(t, err)
	w, err := m.ImportWorkflow(ctx, "version: 1\nname: a\nsteps: [{id: plan, type: agent, agent: codex, prompt_file: prompt.md}]")
	check(t, err)
	r, err := m.ReviewWorkflow(ctx, p.ID, w.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, p.ID, w.ID, w.VersionID, r.Digest))
	check(t, os.WriteFile(path, []byte("second"), 0600))
	if _, err = PrepareSnapshot(ctx, m, "run", p.ID, w.ID, nil); !errors.Is(err, ErrReviewRequired) {
		t.Fatal(err)
	}
	if m.ConfirmWorkflow(ctx, p.ID, w.ID, w.VersionID, r.Digest) == nil {
		t.Fatal("old prompt")
	}
	check(t, os.WriteFile(path, []byte("first"), 0600))
	p.Name = "changed"
	_, err = m.SaveProject(ctx, p)
	check(t, err)
	if _, err = PrepareSnapshot(ctx, m, "run", p.ID, w.ID, nil); !errors.Is(err, ErrReviewRequired) {
		t.Fatal(err)
	}
	check(t, os.Remove(path))
	check(t, os.Symlink(t.TempDir(), path))
	if _, err = m.ReviewWorkflow(ctx, p.ID, w.ID); err == nil {
		t.Fatal("unsafe prompt")
	}
	p.WorkingDirectory = "prompt.md"
	if _, err = m.SaveProject(ctx, p); err == nil {
		t.Fatal("outside project")
	}
}

func TestValidationIdentifiesReorderedStep(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	w, err := m.ImportWorkflow(t.Context(), sample(t))
	check(t, err)
	steps := w.Definition.Steps
	steps[0], steps[1] = steps[1], steps[0]
	if err = m.ValidateWorkflow(w.Definition); err == nil || !strings.Contains(err.Error(), "implement") {
		t.Fatal("missing affected step", err)
	}
	if _, err = m.SaveWorkflow(t.Context(), w); err == nil {
		t.Fatal("invalid edit persisted")
	}
	original, err := m.GetWorkflow(t.Context(), w.ID)
	check(t, err)
	if original.VersionID != w.VersionID || original.Definition.Steps[0].ID != "plan" {
		t.Fatal("invalid edit changed current version")
	}
}

func TestProfileSaveAdvice(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := t.Context()
	p := storage.Profile{Name: "reader", Agent: "codex"}
	_, err := m.SaveProfile(ctx, p)
	check(t, err)
	for want, mutate := range map[string]func(*storage.Profile){
		"already in use":         func(*storage.Profile) {},
		"profile name":           func(p *storage.Profile) { p.Name = "" },
		"Claude Code or Codex":   func(p *storage.Profile) { p.Agent = "other" },
		"permission":             func(p *storage.Profile) { p.Permission = "other" },
		"absolute executable":    func(p *storage.Profile) { p.Executable = "relative" },
		"environment references": func(p *storage.Profile) { p.EnvironmentRefs = []string{"DEMO"} },
		"model ID":               func(p *storage.Profile) { p.Model = "bad model" },
		"Unsupported effort":     func(p *storage.Profile) { p.Effort = "other" },
	} {
		v := p
		mutate(&v)
		if _, err := m.SaveProfile(ctx, v); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %s, got %v", want, err)
		}
	}
}

func TestWorkflowAdvice(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "test.db"))
	ctx := t.Context()
	w, err := m.ImportWorkflow(ctx, markWorkflow)
	check(t, err)
	w.Definition.Name = "Next"
	_, err = m.SaveWorkflow(ctx, w)
	check(t, err)
	if _, err = m.SaveWorkflow(ctx, w); err == nil || !strings.Contains(err.Error(), "out of date") {
		t.Fatal("stale workflow version", err)
	}
	for source, want := range map[string]string{
		"version: 1\nprivate_field: opaque-private-marker\nother: bad": "YAML line 2: Remove or correct the unknown YAML field.",
		"version: 1\nname: first\nname: second":                        "duplicate YAML key",
		"version: 1\nsteps: [":                                         "YAML line",
		"version: 3":                                                   "version 1",
		"version: 1\n---\nname: other":                                 "one YAML document",
		"\xff":                                                         "UTF-8",
		"":                                                             "Enter a YAML workflow",
		strings.Replace(markWorkflow, "inputs.task", "inputs.missing", 1): "declared workflow input",
		strings.Repeat("x", (8<<20)+1):                                    "8 MiB",
	} {
		if _, err := m.ImportWorkflow(ctx, source); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "opaque-private-marker") {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	for want, mutate := range map[string]func(*workflow.Definition){
		"workflow name":      func(d *workflow.Definition) { d.Name = "" },
		"at least one":       func(d *workflow.Definition) { d.Steps = nil },
		"unique ID":          func(d *workflow.Definition) { d.Steps = append(d.Steps, d.Steps[0]) },
		"command executable": func(d *workflow.Definition) { d.Steps[0].Executable = "" },
		"exit codes":         func(d *workflow.Definition) { d.Steps[0].AcceptedExitCodes = []int{256} },
		"timeout":            func(d *workflow.Definition) { d.Steps[0].Timeout = 1 << 53 },
	} {
		d, err := workflow.Parse(strings.NewReader(markWorkflow))
		check(t, err)
		mutate(&d)
		if _, err := m.SaveWorkflow(ctx, Workflow{Definition: d}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %s, got %v", want, err)
		}
	}
}

func TestPrivacyAndSurface(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db")
	m := open(t, path)
	const marker = "opaque-private-marker"
	checkPrivate := func(err error) {
		t.Helper()
		if err == nil || strings.Contains(err.Error(), marker) {
			t.Fatal("sensitive input accepted or echoed")
		}
	}
	_, err := m.SaveProfile(ctx, storage.Profile{Name: "x", Agent: "codex", EnvironmentRefs: []string{"KEY=" + marker}})
	checkPrivate(err)
	_, err = m.SaveProfile(ctx, storage.Profile{Name: "x", Agent: "codex", EnvironmentRefs: []string{"KEY=value"}})
	checkPrivate(err)
	_, err = m.ImportWorkflow(ctx, strings.Replace(sample(t), "Inspect", marker, 1))
	checkPrivate(err)
	_, err = m.ImportWorkflow(ctx, strings.Replace(sample(t), "Inspect", "Bearer abc123", 1))
	checkPrivate(err)
	_, err = m.ImportWorkflow(ctx, "bad: ["+marker)
	checkPrivate(err)
	check(t, m.db.Close())
	data, err := os.ReadFile(path)
	check(t, err)
	if bytes.Contains(data, []byte(marker)) {
		t.Fatal("stored private input")
	}
	typ := reflect.TypeOf(m)
	var names []string
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name)
	}
	if strings.Join(names, " ") != "ActiveProject ConditionReferences ConfirmWorkflow DuplicateWorkflow ExportWorkflow GetWorkflow ImportWorkflow ListProfiles ListProjects ListWorkflows ProjectLogo PromptReferences RemoveProfile RemoveProject RemoveWorkflow ReviewWorkflow RevokeWorkflow SaveProfile SaveProject SaveSettings SaveWorkflow SaveWorkflowYAML SelectProject Settings ValidateWorkflow ValidateWorkflowYAML WorkflowWarnings WorkflowYAMLWarnings" {
		t.Fatal("review bound surface", names)
	}
}
