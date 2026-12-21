package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// RunRequest refers only to a reviewed catalog version. It cannot supply
// executable paths, arguments, file selectors or a workspace.
type RunRequest struct {
	ProjectID  string            `json:"projectId"`
	WorkflowID string            `json:"workflowId"`
	VersionID  string            `json:"versionId"`
	Digest     string            `json:"digest"`
	Inputs     map[string]string `json:"inputs"`
}

type StepPreview struct {
	ID         string   `json:"id"`
	Executable string   `json:"executable"`
	Profile    string   `json:"profile"`
	Policy     string   `json:"policy"`
	Prompt     string   `json:"prompt"`
	Args       []string `json:"args"`
	Pending    []string `json:"pending"`
}

type RunPreview struct {
	Token     string        `json:"token"`
	Workspace string        `json:"workspace"`
	Steps     []StepPreview `json:"steps"`
	Warning   string        `json:"-"` // shown only in the native confirmation
}

var (
	errPolicy             = errors.New("Executable missing or not runnable. Check its path and execute permission.")
	errPreview            = errors.New("Check the step references and available outputs.")
	errPermission         = errors.New("Choose read-only or workspace-write permission.")
	errProfileEnvironment = errors.New("Remove environment references from the agent profile. Vela cannot apply them.")
)

type adapterKey struct{ agent, profile string }
type launchPlan struct {
	prepared
	ask      claude.AskPermission
	preview  RunPreview
	adapters map[adapterKey]executor.Adapter
	binaries map[string]os.FileInfo
	settings storage.Preferences
}

func profileFor(s workflow.Step, p storage.Project, profiles []storage.Profile) (storage.Profile, error) {
	fallback := storage.Profile{Agent: s.Agent, Permission: "read-only"}
	if s.Profile == "" && p.DefaultProfileID == "" {
		return fallback, nil
	}
	var matches []storage.Profile
	for _, profile := range profiles {
		if s.Profile == "" && profile.ID == p.DefaultProfileID {
			if profile.Agent != s.Agent {
				return fallback, nil
			}
			matches = append(matches, profile)
		} else if s.Profile != "" && (profile.Name == s.Profile || profile.ID == s.Profile) {
			matches = append(matches, profile)
		}
	}
	switch {
	case len(matches) == 0:
		return storage.Profile{}, errors.New("Profile not found. Select an existing profile or use the CLI default.")
	case len(matches) > 1:
		return storage.Profile{}, errors.New("More than one profile matches. Rename the conflicting profile.")
	case matches[0].Agent != s.Agent:
		return storage.Profile{}, errors.New("Choose a profile for the agent selected on this step.")
	}
	return matches[0], nil
}

func (l *launchPlan) configure(s workflow.Step, profiles []storage.Profile) (StepPreview, error) {
	row := StepPreview{ID: s.ID}
	name := s.Executable
	var profile storage.Profile
	if s.Type == workflow.Agent {
		var err error
		profile, err = profileFor(s, l.review.Project, profiles)
		if err != nil {
			return row, err
		}
		if len(profile.EnvironmentRefs) > 0 {
			return row, errProfileEnvironment
		}
		if profile.Permission != "read-only" && profile.Permission != "workspace-write" {
			return row, errPermission
		}
		if err := adapters.ValidateOptions(s.Agent, profile.Model, profile.Effort); err != nil {
			return row, err
		}
		row.Profile = profile.Name
		name = profile.Executable
		if name == "" {
			name = s.Agent
		}
	}
	// A slash-containing relative name could resolve differently after chdir.
	if strings.Contains(name, "/") && !filepath.IsAbs(name) {
		return row, errors.New("Use an absolute executable path or a command name on PATH.")
	}
	path, err := process.Resolve(name)
	if err != nil || strings.ContainsAny(path, "\r\n") {
		return row, errPolicy
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return row, errPolicy
	}
	l.binaries[path] = info
	row.Executable = path
	key := adapterKey{s.Agent, s.Profile}
	write := profile.Permission == "workspace-write"
	switch s.Agent {
	case "claude":
		t, err := claude.NewProcessTransport(path)
		if err != nil {
			return row, errPolicy
		}
		t.NoTools = !write
		a := claude.Adapter{Transport: t, Model: profile.Model, Effort: profile.Effort}
		row.Policy = "Claude Code · read-only · tools disabled"
		if write {
			a.Ask = l.ask
			row.Policy = "Claude Code · workspace-write · read and edit tools, asks before writing"
		}
		l.adapters[key] = a
	case "codex":
		t, err := codex.NewProcessTransport(path)
		if err != nil {
			return row, errPolicy
		}
		l.adapters[key] = codex.Adapter{Transport: t, Model: profile.Model, Effort: profile.Effort, WorkspaceWrite: write}
		row.Policy = "Codex · " + profile.Permission
	default:
		row.Policy = "Local command · may modify files"
	}
	if s.Type == workflow.Agent {
		row.Policy += " · Model: " + cmp.Or(profile.Model, "CLI default") + " · Effort: " + cmp.Or(profile.Effort, "CLI default")
	}
	return row, nil
}

func (r *Runs) plan(ctx context.Context, req RunRequest) (*launchPlan, error) {
	m := r.m
	active, err := m.ActiveProject(ctx)
	if err != nil {
		return nil, errStore
	}
	if active == "" || active != req.ProjectID {
		return nil, ErrProjectMismatch
	}
	if req.VersionID == "" || req.Digest == "" {
		return nil, ErrReviewRequired
	}
	for _, value := range req.Inputs {
		if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			return nil, errors.New("Run inputs must be UTF-8 text without NUL characters.")
		}
	}
	if !m.public(req.Inputs) {
		return nil, errors.New("Remove credentials from run inputs.")
	}
	v, err := m.prepare(ctx, active, req.WorkflowID, req.Inputs, false)
	if err != nil {
		if err.Error() == "check required inputs and workspace prompt files" {
			w, readErr := m.GetWorkflow(ctx, req.WorkflowID)
			if readErr != nil {
				return nil, readErr
			}
			for name := range req.Inputs {
				if _, ok := w.Definition.Inputs[name]; !ok {
					return nil, errors.New("An input is no longer defined. Reopen the workflow.")
				}
			}
			for name, input := range w.Definition.Inputs {
				if input.Required && strings.TrimSpace(req.Inputs[name]) == "" {
					return nil, errors.New("Fill in every required run input.")
				}
			}
			return nil, errors.New("Check prompt files for missing, blank or invalid text and references.")
		}
		return nil, err
	}
	if req.VersionID != v.key.VersionID {
		return nil, safeError{ErrReviewRequired, "The workflow version changed. Reopen the saved workflow."}
	}
	if req.Digest != v.key.Digest {
		return nil, safeError{ErrReviewRequired, "Project settings, context or prompt files changed. Reopen and review the workflow."}
	}
	if !v.review.Trusted {
		return nil, ErrReviewRequired
	}
	profiles, err := m.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	if len(v.review.Project.EnvironmentRefs) > 0 {
		return nil, errors.New("Remove environment references from the project. Vela cannot apply them.")
	}
	settings, err := m.Settings(ctx)
	if err != nil {
		return nil, err
	}
	v.frozen.UIStart = true
	l := &launchPlan{prepared: v, settings: settings, adapters: make(map[adapterKey]executor.Adapter), binaries: make(map[string]os.FileInfo)}
	l.ask = r.askClaude
	l.preview.Workspace = v.frozen.Workspace
	d := v.review.Workflow.Definition
	for _, s := range d.Steps {
		if s.Disabled || s.Type == workflow.Approval {
			continue
		}
		row, err := l.configure(s, profiles)
		if err != nil {
			return nil, err
		}
		resolved, err := workflow.ResolveStep(d, v.frozen, s.ID, workflow.ResolveOptions{
			ReadOutput: func(ref workflow.OutputReference) (string, error) {
				name := ref.StepID + "." + ref.Name
				row.Pending = append(row.Pending, name)
				return "[Pending output " + name + "]", nil
			},
		})
		if err != nil {
			switch {
			case strings.Contains(err.Error(), "missing template input"):
				return nil, errors.New("Supply a value for the input used in the template.")
			case strings.Contains(err.Error(), "artifact path access"):
				return nil, errors.New("This step cannot read artifact paths. Reference the output content instead.")
			case strings.Contains(err.Error(), "project context has changed"):
				return nil, errors.New("A context file changed. Review the workflow again.")
			case strings.Contains(err.Error(), "project context"):
				return nil, errors.New("Check that each referenced context file is configured and readable.")
			case strings.Contains(err.Error(), "byte limit"):
				return nil, errors.New("Resolved text exceeds 1 MiB. Shorten inputs or use an output path.")
			case strings.Contains(err.Error(), "shell options"):
				return nil, errors.New("Keep shell options and scripts static. Pass inputs as separate arguments.")
			case strings.Contains(err.Error(), "prompt is blank"):
				return nil, errors.New("The resolved prompt is blank. Add text or fill in its inputs.")
			}
			return nil, errPreview
		}
		row.Prompt, row.Args = resolved.Prompt, resolved.Args
		l.preview.Steps = append(l.preview.Steps, row)
	}
	if len(l.preview.Steps) == 0 {
		return nil, errors.New("Enable an agent or command step before running.")
	}
	if !m.public(l.preview) {
		return nil, errInvalid
	}
	return l, nil
}
