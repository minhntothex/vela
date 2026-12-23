package app

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

var (
	errSkills         = errors.New("Skills can be turned on for Codex only.")
	errSlashPrompt    = errors.New(`A Claude step with MCP servers on cannot have a prompt that starts with "/".`)
	errProfileChanged = errors.New("A profile's level or switches changed since this run was reviewed. Restore them or use Run again.")
	errProfileRemoved = errors.New("A profile this run used was removed. Use Run again.")
)

// What the preview and the native confirmation say about what a step may do.
const (
	noteNoSandbox   = "Claude's commands have no sandbox and use your account's access."
	noteAskCommands = "Vela asks before every command Claude runs."
	noteClaudeMCP   = "Vela asks before every MCP call Claude makes."
	noteMCPFile     = "Claude starts the servers in .mcp.json as the file is when the step starts, even if an earlier step changed it."
	noteSlash       = `Vela refuses a Claude prompt that starts with "/" while MCP servers are on.`
	notePersonal    = "Codex always applies your personal instructions in ~/.codex/AGENTS.md."
	noteCodexMCP    = "Codex MCP calls do not ask and run outside the sandbox."
	noteMCPWrites   = "MCP servers can change files, so a step that uses them counts as writing."
	noteDenied      = "One denied request fails the step."
)

// StepCapabilities is what an agent step may do and load, so the interface does
// not have to read it out of the policy text.
type StepCapabilities struct {
	Agent               string `json:"agent"`
	Level               string `json:"level"`
	ProjectInstructions bool   `json:"projectInstructions,omitempty"`
	MCPServers          bool   `json:"mcpServers,omitempty"`
	Skills              bool   `json:"skills,omitempty"`
	EditWithoutAsking   bool   `json:"editWithoutAsking,omitempty"`
	Model               string `json:"model,omitempty"`
	Effort              string `json:"effort,omitempty"`
	// ChangedForRun marks a model and effort chosen for this run.
	ChangedForRun bool     `json:"changedForRun,omitempty"`
	Notes         []string `json:"notes,omitempty"`
}

// checkCapabilities refuses a level or a switch that the agent does not have.
func checkCapabilities(agent string, p storage.Profile) error {
	switch claude.Level(p.Permission) {
	case claude.ReadOnly, claude.WorkspaceWrite:
	case claude.ReadFiles, claude.RunCommands:
		if agent != "claude" {
			return errPermission
		}
	default:
		return errPermission
	}
	if p.Skills && agent != "codex" {
		return errSkills
	}
	return nil
}

// editsUnaskedBy reports whether the profile's edit without asking applies.
func editsUnaskedBy(agent string, p storage.Profile) bool {
	level := claude.Level(p.Permission)
	return agent == "claude" && p.EditWithoutAsking && (level == claude.WorkspaceWrite || level == claude.RunCommands)
}

// recordFor is what a run records about the profile in effect for a step.
func recordFor(agent string, p storage.Profile) workflow.AgentRecord {
	return workflow.AgentRecord{
		Agent: agent, Profile: p.ID, Level: p.Permission,
		ProjectInstructions: p.ProjectInstructions, MCPServers: p.MCPServers, Skills: p.Skills,
		EditWithoutAsking: editsUnaskedBy(agent, p), Model: p.Model, Effort: p.Effort,
	}
}

func capabilitiesOf(agent string, p storage.Profile) *StepCapabilities {
	r := recordFor(agent, p)
	c := &StepCapabilities{
		Agent: agent, Level: r.Level, ProjectInstructions: r.ProjectInstructions, MCPServers: r.MCPServers,
		Skills: r.Skills, EditWithoutAsking: r.EditWithoutAsking, Model: r.Model, Effort: r.Effort,
	}
	switch agent {
	case "claude":
		if claude.Level(r.Level) == claude.RunCommands {
			c.Notes = append(c.Notes, noteNoSandbox, noteAskCommands)
		}
		if r.MCPServers {
			c.Notes = append(c.Notes, noteClaudeMCP, noteMCPFile, noteSlash, noteMCPWrites)
		}
		if level := claude.Level(r.Level); level == claude.WorkspaceWrite || level == claude.RunCommands || r.MCPServers {
			c.Notes = append(c.Notes, noteDenied)
		}
	case "codex":
		c.Notes = append(c.Notes, notePersonal)
		if r.MCPServers {
			c.Notes = append(c.Notes, noteCodexMCP, noteMCPWrites)
		}
	}
	return c
}

// words states the level and every switch that is on.
func (c *StepCapabilities) words() string {
	var text string
	if c.Agent == "claude" {
		tools := "tools disabled"
		switch claude.Level(c.Level) {
		case claude.ReadOnly:
			if c.MCPServers {
				tools = "built-in tools disabled"
			}
		case claude.ReadFiles:
			tools = "reads and searches workspace files without asking"
		case claude.WorkspaceWrite:
			tools = "read and edit tools"
			if !c.EditWithoutAsking {
				tools += ", asks before writing"
			}
		case claude.RunCommands:
			tools = "read, edit and command tools"
			if !c.EditWithoutAsking {
				tools += ", asks before writing"
			}
		}
		text = "Claude Code · " + c.Level + " · " + tools
	} else {
		text = "Codex · " + c.Level
	}
	if c.ProjectInstructions {
		text += " · project instructions"
	}
	if c.MCPServers {
		text += " · MCP servers"
	}
	if c.Skills {
		text += " · skills"
	}
	return text
}

// profileInEffect returns the profile an agent step runs with. A run with a
// record keeps its level, switches, model and effort, and is refused when the
// recorded profile now has another level or switch, Edit without asking among
// them. runs is false for a step that cannot run again, which refuses nothing.
func profileInEffect(s workflow.Step, p storage.Project, profiles []storage.Profile, recorded map[string]workflow.AgentRecord, source string, runs bool) (storage.Profile, error) {
	// A run from before records keeps using the current profile.
	if recorded == nil {
		return profileFor(s, p, profiles)
	}
	record, ok := recorded[source]
	if !ok {
		if runs {
			return storage.Profile{}, errProfileChanged
		}
		return profileFor(s, p, profiles)
	}
	profile := storage.Profile{ID: record.Profile, Agent: s.Agent, Permission: "read-only"} // the CLI default
	if record.Profile != "" {
		i := slices.IndexFunc(profiles, func(x storage.Profile) bool { return x.ID == record.Profile })
		if i < 0 {
			return storage.Profile{}, errProfileRemoved
		}
		profile = profiles[i]
	}
	// A finished step has no profile to show once it is gone or serves another
	// agent; the caller leaves such a step unchecked.
	if profile.Agent != s.Agent {
		return storage.Profile{}, errProfileChanged
	}
	if runs {
		now := recordFor(s.Agent, profile)
		now.Model, now.Effort, now.Chosen = record.Model, record.Effort, record.Chosen
		if now != record {
			return storage.Profile{}, errProfileChanged
		}
	}
	profile.Permission = record.Level
	profile.ProjectInstructions, profile.MCPServers, profile.Skills = record.ProjectInstructions, record.MCPServers, record.Skills
	profile.EditWithoutAsking = record.EditWithoutAsking
	profile.Model, profile.Effort = record.Model, record.Effort
	return profile, nil
}

// sameContent reports whether a rerun child, which copies the parent's prompts,
// context and timeout, would hold what was just reviewed.
func sameContent(a, b workflow.Frozen) bool {
	return maps.EqualFunc(a.Prompts, b.Prompts, bytes.Equal) && maps.Equal(a.Context, b.Context) && a.DefaultTimeout == b.DefaultTimeout
}

// recordRefusal is the refusal a continued run would get for a step that can
// still run, so the control preview says it before the user chooses the action.
func (r *Runs) recordRefusal(ctx context.Context, d workflow.Definition, frozen workflow.Frozen, prior earlier) (error, error) {
	if frozen.Agents == nil {
		return nil, nil
	}
	profiles, err := r.m.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	outlooks := forecast(d, frozen, prior).outlooks
	for i := max(prior.from, 0); i < len(d.Steps); i++ {
		s := d.Steps[i]
		if s.Type != workflow.Agent || s.Disabled || outlooks[i] == engine.WillSkip {
			continue
		}
		if _, err := profileInEffect(s, storage.Project{}, profiles, frozen.Agents, d.SourceID(s.ID), true); err != nil {
			return err, nil
		}
	}
	return nil, nil
}

// slashPrompt reports a step whose own prompt the Claude adapter would refuse.
// A resolved input can still make it refuse at run time.
func slashPrompt(p storage.Profile, agent string, prompt []byte) bool {
	return agent == "claude" && p.MCPServers && strings.HasPrefix(strings.TrimSpace(string(prompt)), "/")
}

// stepAdapters runs each agent step with the adapter reviewed for that step ID,
// so two steps that share a profile may still differ.
type stepAdapters map[string]executor.Adapter

var _ executor.Adapter = stepAdapters(nil)

func (a stepAdapters) Detect(context.Context) (executor.Capabilities, error) {
	return executor.Capabilities{}, errors.New("detect one step's adapter")
}

func (a stepAdapters) Run(ctx context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
	adapter := a[attempt.Key.StepID]
	if adapter == nil {
		return errors.New("missing agent configuration")
	}
	return adapter.Run(ctx, attempt, emit)
}
