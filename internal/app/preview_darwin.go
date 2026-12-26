package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/adapters/agy"
	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/gitrepo"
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
	// ModelChoices replaces a profile's model and effort for this run, by
	// source step ID.
	ModelChoices map[string]ModelChoice `json:"modelChoices,omitempty"`
	// AutoResume allows Vela to resume read-only steps automatically after a
	// usage limit resets, up to 3 times.
	AutoResume bool `json:"autoResume,omitempty"`
	// Worktree runs the workflow in its own Git worktree.
	Worktree bool `json:"worktree,omitempty"`
	// Test runs a single step of the workflow with sample values.
	Test  *StepTestRequest `json:"test,omitempty"`
	runID string           // Set by PreviewRun or planExisting for branch/folder naming.
}

type StepPreview struct {
	ID         string   `json:"id"`
	SourceID   string   `json:"sourceId,omitempty"`
	Loop       string   `json:"loop,omitempty"`
	Round      int      `json:"round,omitempty"`
	Executable string   `json:"executable"`
	Profile    string   `json:"profile"`
	Policy     string   `json:"policy"`
	Prompt     string   `json:"prompt"`
	Args       []string `json:"args"`
	Pending    []string `json:"pending"`
	Advisory   string   `json:"advisory,omitempty"`
	MayAsk     bool     `json:"mayAsk,omitempty"`
	// Capabilities is set for a checked agent step.
	Capabilities *StepCapabilities `json:"capabilities,omitempty"`
	Continues    string            `json:"continues,omitempty"`
	KeepsSession bool              `json:"keepsSession,omitempty"`
}

type LoopPreview struct {
	ID     string `json:"id"`
	First  string `json:"first"`
	Last   string `json:"last"`
	Rounds int    `json:"rounds"`
}

type RunPreview struct {
	Loops              []LoopPreview    `json:"loops,omitempty"`
	MaxAgentTurns      int              `json:"maxAgentTurns,omitempty"`
	LongestSeconds     int64            `json:"longestSeconds,omitempty"`
	EditsWithoutAsking []string         `json:"editsWithoutAsking,omitempty"`
	UntimedSteps       []string         `json:"untimedSteps,omitempty"`
	Token              string           `json:"token"`
	Workspace          string           `json:"workspace"`
	Steps              []StepPreview    `json:"steps"`
	Conditions         []StepCondition  `json:"conditions,omitempty"`
	Bypasses           []ApprovalBypass `json:"bypasses,omitempty"`
	AutoResume         bool             `json:"autoResume,omitempty"`
	Worktree           *WorktreePreview `json:"worktree,omitempty"`
	Test               *TestPreview     `json:"test,omitempty"`
	Warning            string           `json:"-"` // shown only in the native confirmation
}

var (
	errPolicy             = errors.New("Executable missing or not runnable. Check its path and execute permission.")
	errPreview            = errors.New("Check the step references and available outputs.")
	errPermission         = errors.New("Choose a permission level that this agent supports.")
	errProfileEnvironment = errors.New("Remove environment references from the agent profile. Vela cannot apply them.")
	errAutoEdit           = errors.New("Editing without asking needs Claude Code with workspace-write or run-commands permission.")
)

// editsUnasked is what the preview and the native confirmation say about a step
// that uses a profile with EditWithoutAsking.
const editsUnasked = "Claude edits files without asking. Later command steps run the edited code with your account's access."

const (
	autoResumeMax    = 3
	autoResumeNotice = "If a usage limit stops a read-only step, Vela resumes the run by itself after the reset, at most 3 times."
	mayAskNote       = "A step that may ask waits up to 30 minutes for an answer, and its timeout goes on meanwhile."
)

type launchPlan struct {
	prepared
	askPermission func(ctx context.Context, key executor.AttemptKey, provider, id, description string) bool
	// secrets are the values a question may not be asked about.
	secrets []string
	// protected lists the prompt and context files that always ask.
	protected    []string
	preview      RunPreview
	adapters     stepAdapters
	binaries     map[string]os.FileInfo
	settings     storage.Preferences
	repo         *gitrepo.Repository
	mcpWorkspace string
}

func profileFor(s workflow.Step, p storage.Project, profiles []storage.Profile) (storage.Profile, error) {
	fallback := storage.Profile{Agent: s.Agent, Permission: "read-only"}
	if s.Profile == "" && p.DefaultProfileID == "" {
		if s.Agent == "agy" {
			return storage.Profile{}, errAGYProfile
		}
		return fallback, nil
	}
	var matches []storage.Profile
	for _, profile := range profiles {
		if s.Profile == "" && profile.ID == p.DefaultProfileID {
			if profile.Agent != s.Agent {
				if s.Agent == "agy" {
					return storage.Profile{}, errAGYProfile
				}
				return fallback, nil
			}
			matches = append(matches, profile)
		} else if s.Profile != "" && (profile.Name == s.Profile || profile.ID == s.Profile) {
			matches = append(matches, profile)
		}
	}
	switch {
	case len(matches) == 0:
		if s.Profile == "" && s.Agent == "agy" {
			return storage.Profile{}, errAGYProfile
		}
		return storage.Profile{}, errors.New("Profile not found. Select an existing profile or use the CLI default.")
	case len(matches) > 1:
		return storage.Profile{}, errors.New("More than one profile matches. Rename the conflicting profile.")
	case matches[0].Agent != s.Agent:
		return storage.Profile{}, errors.New("Choose a profile for the agent selected on this step.")
	}
	return matches[0], nil
}

// configure builds the row and the adapter of a step. profile is the zero value
// for a step that is not an agent. chosen marks a model and effort chosen for
// this run.
func (l *launchPlan) configure(s workflow.Step, profile storage.Profile, chosen bool) (StepPreview, error) {
	row := StepPreview{ID: s.ID}
	name := s.Executable
	if s.Type == workflow.Agent {
		if len(profile.EnvironmentRefs) > 0 {
			return row, errProfileEnvironment
		}
		if err := checkCapabilities(s.Agent, profile); err != nil {
			return row, err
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
	unasked := editsUnaskedBy(s.Agent, profile)
	level := claude.Level(profile.Permission)
	switch s.Agent {
	case "claude":
		t, err := claude.NewProcessTransport(path)
		if err != nil {
			return row, errPolicy
		}
		a := claude.Adapter{
			Transport: t, Model: profile.Model, Effort: profile.Effort, Level: level,
			Instructions: profile.ProjectInstructions, MCP: profile.MCPServers, Servers: profile.MCPServerNames,
			Secrets: l.secrets,
		}
		if level == claude.WorkspaceWrite || level == claude.RunCommands || a.MCP {
			ask := l.askPermission
			a.Ask = func(ctx context.Context, key executor.AttemptKey, id, description string) bool {
				return ask(ctx, key, "claude", id, description)
			}
		}
		if unasked {
			a.AutoEdit = &claude.AutoEdit{Protected: l.protected}
		}
		l.adapters[s.ID] = a
	case "codex":
		t, err := codex.NewProcessTransport(path)
		if err != nil {
			return row, errPolicy
		}
		l.adapters[s.ID] = codex.Adapter{
			Transport: t, Model: profile.Model, Effort: profile.Effort, WorkspaceWrite: level == claude.WorkspaceWrite,
			ProjectInstructions: profile.ProjectInstructions, MCPServers: profile.MCPServers, Skills: profile.Skills,
			Servers: profile.MCPServerNames,
		}
	case "agy":
		t, err := agy.NewProcessTransport(path)
		if err != nil {
			return row, errPolicy
		}
		a := agy.Adapter{
			Transport:    t,
			Model:        profile.Model,
			Effort:       profile.Effort,
			Level:        agy.Level(profile.Permission),
			Instructions: profile.ProjectInstructions,
		}
		if level == claude.WorkspaceWrite || level == claude.RunCommands {
			ask := l.askPermission
			a.Ask = func(ctx context.Context, key executor.AttemptKey, id, description string) bool {
				return ask(ctx, key, "agy", id, description)
			}
		}
		l.adapters[s.ID] = a
	default:
		row.Policy = "Local command · may modify files"
		return row, nil
	}
	row.Capabilities = capabilitiesOf(s.Agent, profile)
	row.Capabilities.ChangedForRun = chosen
	// Only Claude Code's servers can be looked up without starting anything.
	if names := row.Capabilities.MCPServerNames; s.Agent == "claude" && names != nil {
		row.Capabilities.Notes = append(row.Capabilities.Notes, leftOut(l.mcpWorkspace, names)...)
	}
	row.Policy = row.Capabilities.words() + " · Model: " + cmp.Or(profile.Model, "CLI default") + " · Effort: " + cmp.Or(profile.Effort, "CLI default")
	if chosen {
		row.Policy += " · chosen for this run"
	}
	if s.Questions {
		row.MayAsk = true
		row.Policy += " · may ask you questions"
		row.Capabilities.Notes = append(row.Capabilities.Notes, mayAskNote)
	}
	if unasked {
		row.Policy += ". " + editsUnasked
	}
	// The native confirmation lists each note once, so they end the policy.
	if notes := row.Capabilities.Notes; len(notes) > 0 {
		row.Policy = strings.TrimSuffix(row.Policy, ".") + ". " + strings.Join(notes, " ")
	}
	return row, nil
}

// protectedPaths lists every prompt file of the workflow and the context files
// of the project now and, for a continued run, of its snapshot.
func protectedPaths(d workflow.Definition, frozen workflow.Frozen, prior *workflow.Frozen) []string {
	var paths []string
	for _, s := range d.Steps {
		if s.PromptFile != "" {
			paths = append(paths, s.PromptFile)
		}
	}
	for _, ref := range frozen.Context {
		paths = append(paths, ref.Path)
	}
	if prior != nil {
		for _, ref := range prior.Context {
			paths = append(paths, ref.Path)
		}
	}
	return paths
}

// resolveRow resolves a step with placeholders for outputs that do not exist
// yet. Content of a producer that empty reports is blank, as it is at run time.
func resolveRow(d workflow.Definition, frozen workflow.Frozen, stepID string, empty func(producer string) bool, ran func(string) bool, unsettled bool) (workflow.ResolvedStep, []string, error) {
	var pending []string
	steps := storage.OriginSteps(d)
	resolved, err := workflow.ResolveStep(d, frozen, stepID, workflow.ResolveOptions{
		Ran: ran,
		ReadOutput: func(ref workflow.OutputReference) (string, error) {
			if !unsettled && !ref.Path && empty(ref.StepID) {
				return "", nil
			}
			name := outputName(d, steps, ref, unsettled)
			pending = append(pending, name)
			return "[Pending output " + name + "]", nil
		},
	})
	return resolved, pending, err
}

// outputName names a referenced output. A step after an unfinished loop has no
// chosen round yet, so only the source step is named.
func outputName(d workflow.Definition, steps []storage.StepDetail, ref workflow.OutputReference, unsettled bool) string {
	step := storage.StepName(steps, ref.StepID)
	if unsettled {
		step = d.SourceID(ref.StepID)
	}
	return step + "." + ref.Name
}

func blankPrompt(err error) bool {
	return err != nil && strings.Contains(err.Error(), "prompt is blank")
}

// resolveProblem explains a resolution error. missing reports an unresolved
// reference, which a certainly skipped step may keep.
func resolveProblem(err error) (problem error, missing bool) {
	switch {
	case strings.Contains(err.Error(), "missing template input"):
		return errors.New("Supply a value for the input used in the template."), true
	case strings.Contains(err.Error(), "artifact path access"):
		return errors.New("This step cannot read artifact paths. Reference the output content instead."), true
	case strings.Contains(err.Error(), "project context has changed"):
		return errors.New("A context file changed. Review the workflow again."), false
	case strings.Contains(err.Error(), "project context"):
		return errors.New("Check that each referenced context file is configured and readable."), true
	case strings.Contains(err.Error(), "byte limit"):
		return errors.New("Resolved text exceeds 1 MiB. Shorten inputs or use an output path."), false
	case strings.Contains(err.Error(), "shell options"):
		return errors.New("Keep shell options and scripts static. Pass inputs as separate arguments."), false
	case blankPrompt(err):
		return errors.New("The resolved prompt is blank. Add text or fill in its inputs."), true
	}
	return errPreview, false
}

func (r *Runs) plan(ctx context.Context, req RunRequest) (*launchPlan, error) {
	return r.planFrom(ctx, req, earlier{})
}

// planFrom previews a run that continues from what prior has already decided.
func (r *Runs) planFrom(ctx context.Context, req RunRequest, prior earlier) (*launchPlan, error) {
	m := r.m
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
	if req.Test != nil {
		if req.AutoResume {
			return nil, errTestAutoResume
		}
		for _, value := range req.Test.Samples {
			if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
				return nil, errSampleUTF8
			}
		}
		if !m.public(req.Test.Samples) {
			return nil, errSampleCredential
		}
	}
	v, err := m.prepareFrom(ctx, req.ProjectID, req.WorkflowID, req.Inputs, req.Test != nil, prior.definition)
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
	if req.Test != nil {
		derived, testFrozen, err := workflow.FreezeTest(v.review.Workflow.Definition, v.frozen, req.Test.StepID, req.Inputs, req.Test.Samples)
		if err != nil {
			return nil, mapStepTestError(err)
		}
		v.definition = derived
		v.frozen = testFrozen
	}
	v.frozen.UIStart = true
	projectWorkspace := v.frozen.Workspace
	l := &launchPlan{prepared: v, settings: settings, adapters: make(stepAdapters), binaries: make(map[string]os.FileInfo)}
	l.askPermission, l.secrets = r.askPermission, m.secrets
	l.preview.Workspace = projectWorkspace
	l.mcpWorkspace = projectWorkspace
	if prior.frozen != nil && prior.frozen.Worktree != nil {
		wt := *prior.frozen.Worktree
		l.frozen.Workspace = prior.frozen.Workspace
		l.frozen.Worktree = &wt
		l.preview.Worktree = &WorktreePreview{Branch: wt.Branch, Base: wt.Base, Folder: wt.Root, New: false}
		l.mcpWorkspace = prior.frozen.Workspace
	} else if req.Worktree {
		repo, frozenWT, wtWorkspace, previewWT, err := planNewWorktree(ctx, r.worktreesRoot(), req.runID, v.review.Workflow.Definition.Name, projectWorkspace, v.frozen.Context)
		if err != nil {
			return nil, err
		}
		l.repo = repo
		l.frozen.Workspace = wtWorkspace
		l.frozen.Worktree = frozenWT
		l.preview.Worktree = previewWT
	}
	d := v.definition
	// Checked before the steps: a certainly skipped step tolerates a problem.
	if err := m.checkChoices(d, req.ModelChoices); err != nil {
		return nil, err
	}
	protectedDef := d
	if req.Test != nil {
		protectedDef = v.review.Workflow.Definition
	}
	l.protected = protectedPaths(protectedDef, v.frozen, prior.frozen)
	if req.Test != nil {
		tp := testPreviewOf(v.review.Workflow.Definition, req.Test.StepID)
		l.preview.Test = &tp
	}
	f := forecast(d, v.frozen, prior)
	l.preview.Conditions, l.preview.Bypasses = f.conditions, f.bypasses
	l.preview.Warning = bypassNotice(f.bypasses)
	if req.AutoResume {
		l.frozen.AutoResumeMax = autoResumeMax
		if prior.frozen != nil && prior.frozen.AutoResumeMax > 0 {
			l.frozen.AutoResumeMax = prior.frozen.AutoResumeMax
		}
		l.preview.AutoResume = true
		addWarning(&l.preview, autoResumeNotice)
	}
	outlooks := make(map[string]engine.Outlook, len(d.Steps))
	for i, s := range d.Steps {
		outlooks[s.ID] = f.outlooks[i]
	}
	certainlyEmpty := func(id string) bool { return outlooks[id] == engine.WillSkip }
	possiblyEmpty := func(id string) bool { return outlooks[id] != engine.WillRun }
	ran := func(id string) bool {
		for i, step := range prior.steps {
			if step.StepID == id && i < prior.from {
				return step.Status == storage.Completed
			}
		}
		return false
	}
	origins := d.Origins()
	if req.Test == nil {
		for _, loop := range v.review.Workflow.Definition.Loops {
			l.preview.Loops = append(l.preview.Loops, LoopPreview{loop.ID, loop.First, loop.Last, loop.MaxRounds})
		}
	}
	unfinished := false
	needsClaudeMCP := false
	keepSessions := d.KeepSessions()
	for i, s := range d.Steps {
		if s.Type.LoopLimit() {
			if i >= prior.from {
				unfinished = true
			}
			row := StepPreview{ID: s.ID, Policy: "Loop limit"}
			if len(origins) > 0 {
				row.Loop = origins[i].Loop
			}
			l.preview.Steps = append(l.preview.Steps, row)
			continue
		}
		if s.Disabled || s.Type == workflow.Approval {
			continue
		}
		skipped := certainlyEmpty(s.ID)
		source := d.SourceID(s.ID)
		row := StepPreview{ID: s.ID}
		var profile storage.Profile
		var chosen bool
		var problem error
		if s.Type == workflow.Agent {
			profile, problem = profileInEffect(s, v.review.Project, profiles, prior.records, source, i >= prior.from && !skipped)
			if problem == nil {
				chosen, problem = chooseModel(&profile, s, source, req.ModelChoices, prior)
			}
		}
		if problem == nil {
			row, problem = l.configure(s, profile, chosen)
		}
		if problem == nil && i >= prior.from && slashPrompt(profile, s.Agent, v.frozen.Prompts[source], l.mcpWorkspace) {
			problem = errSlashPrompt
		}
		if problem == nil && i >= prior.from && s.Type == workflow.Agent && s.Agent == "agy" {
			switch {
			case !agy.ValidWorkspaceRule(l.frozen.Workspace):
				problem = errAGYWorkspace
			case !skipped && (s.Continue != "" || keepSessions[s.ID]):
				problem = errAGYSessions
			case strings.HasPrefix(strings.TrimSpace(string(v.frozen.Prompts[source])), "/"):
				problem = errAGYSlashPrompt
			}
		}
		if problem == nil && i >= prior.from && !skipped && s.Type == workflow.Agent && s.Agent == "claude" && profile.MCPServers {
			needsClaudeMCP = true
		}
		if len(origins) > 0 {
			row.SourceID, row.Loop, row.Round = origins[i].SourceID, origins[i].Loop, origins[i].Round
		}
		if i >= prior.from && !skipped {
			if s.Continue != "" {
				row.Continues = s.Continue
			}
			if keepSessions[s.ID] {
				row.KeepsSession = true
			}
			attempts := 1
			if s.Retry != nil {
				attempts = s.Retry.MaxAttempts
			}
			if s.Type == workflow.Agent {
				l.preview.MaxAgentTurns += attempts
			}
			timeout := s.Timeout
			if timeout == 0 {
				timeout = v.frozen.DefaultTimeout
			}
			l.preview.LongestSeconds += int64(timeout/time.Second) * int64(attempts)
			// Without a timeout the total above is not a maximum.
			if timeout == 0 && !slices.Contains(l.preview.UntimedSteps, source) {
				l.preview.UntimedSteps = append(l.preview.UntimedSteps, source)
			}
			if c := row.Capabilities; c != nil && c.EditWithoutAsking && !slices.Contains(l.preview.EditsWithoutAsking, source) {
				l.preview.EditsWithoutAsking = append(l.preview.EditsWithoutAsking, source)
			}
		}
		tolerated := problem != nil
		if problem == nil {
			resolved, pending, err := resolveRow(d, v.frozen, s.ID, certainlyEmpty, ran, unfinished)
			if s.Type == workflow.Agent && !skipped {
				if blankPrompt(err) {
					// Blank only because a producer is skipped: the step stays
					// reviewed, and fails if it runs.
					if _, _, e := resolveRow(d, v.frozen, s.ID, func(string) bool { return false }, ran, unfinished); e == nil {
						resolved, err, row.Advisory = workflow.ResolvedStep{}, nil, advisoryEmptyPrompt
					}
				} else if err == nil {
					if _, _, e := resolveRow(d, v.frozen, s.ID, possiblyEmpty, ran, unfinished); blankPrompt(e) {
						row.Advisory = advisoryEmptyPrompt
					}
				}
			}
			if err != nil {
				problem, tolerated = resolveProblem(err)
			}
			if problem == nil && i >= prior.from && s.Type == workflow.Agent && s.Agent == "agy" && strings.HasPrefix(strings.TrimSpace(resolved.Prompt), "/") {
				problem = errAGYSlashPrompt
			}
			row.Prompt, row.Args, row.Pending = resolved.Prompt, resolved.Args, pending
			if problem == nil && s.Type == workflow.Agent && s.Agent == "agy" && row.Advisory == "" {
				row.Prompt = agy.ProjectPromptPrefix(agy.Level(profile.Permission), l.frozen.Workspace) + "\n\n" + row.Prompt
			}
		}
		if problem != nil {
			// Only a step that certainly will not run may stay unverified, or a
			// finished one whose profile is gone or serves another agent. The row
			// has no executable, so it cannot be dispatched.
			finished := i < prior.from && (errors.Is(problem, errProfileRemoved) || errors.Is(problem, errProfileChanged))
			if !finished && (!skipped || !tolerated) {
				return nil, problem
			}
			row = StepPreview{ID: s.ID, Policy: policySkippedUnverified}
			if finished {
				row.Policy = policyFinishedUnverified
			}
			if len(origins) > 0 {
				row.SourceID, row.Loop, row.Round = origins[i].SourceID, origins[i].Loop, origins[i].Round
			}
		} else if s.Type == workflow.Agent {
			if l.frozen.Agents == nil {
				l.frozen.Agents = make(map[string]workflow.AgentRecord)
			}
			record := recordFor(s.Agent, profile)
			record.Chosen = chosen
			l.frozen.Agents[source] = record
		}
		l.preview.Steps = append(l.preview.Steps, row)
	}
	if len(l.preview.Steps) == 0 {
		return nil, errors.New("Enable an agent or command step before running.")
	}
	if needsClaudeMCP && l.repo != nil {
		if err := checkWorktreeMCP(ctx, *l.repo, projectWorkspace); err != nil {
			return nil, err
		}
	}
	if !m.public(l.preview) {
		return nil, errInvalid
	}
	return l, nil
}
