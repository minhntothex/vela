package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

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
	errPolicy  = errors.New("check executable and profile settings, and remove environment references")
	errPreview = errors.New("check required inputs, configured context, prompt files and output references")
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
	if len(matches) != 1 || matches[0].Agent != s.Agent {
		return storage.Profile{}, errPolicy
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
		if err != nil || (profile.Permission != "read-only" && profile.Permission != "workspace-write") || len(profile.EnvironmentRefs) > 0 {
			return row, errPolicy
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
		return row, errPolicy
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
	v, err := m.prepare(ctx, active, req.WorkflowID, req.Inputs, false)
	if err != nil {
		return nil, errPreview
	}
	if !v.review.Trusted || req.VersionID != v.key.VersionID || req.Digest != v.key.Digest {
		return nil, ErrReviewRequired
	}
	profiles, err := m.ListProfiles(ctx)
	if err != nil || len(v.review.Project.EnvironmentRefs) > 0 {
		return nil, errPolicy
	}
	settings, err := m.Settings(ctx)
	if err != nil {
		return nil, errPolicy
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
			return nil, errPreview
		}
		row.Prompt, row.Args = resolved.Prompt, resolved.Args
		l.preview.Steps = append(l.preview.Steps, row)
	}
	if len(l.preview.Steps) == 0 || !m.public(l.preview) {
		return nil, errPreview
	}
	return l, nil
}
