package app

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

var (
	errSkills         = errors.New("Skills can be turned on for Codex only.")
	errNoServers      = errors.New("Choose at least one MCP server, or turn MCP servers off.")
	errManyServers    = errors.New("Choose at most 64 MCP servers.")
	errServerName     = errors.New("An MCP server name must be a single line of up to 200 bytes.")
	errServerNames    = errors.New("Vela could not read the MCP servers of Codex. Verify the executable path.")
	errSlashPrompt    = errors.New(`A Claude step with MCP servers on cannot have a prompt that starts with "/".`)
	errProfileChanged = errors.New("A profile's level or switches changed since this run was reviewed. Restore them or use Run again.")
	errProfileRemoved = errors.New("A profile this run used was removed. Use Run again.")
	errAGYMCP         = errors.New("MCP servers cannot be turned on for Antigravity.")
	errAGYProfile     = errors.New("Choose an Antigravity profile for this step.")
	errAGYSlashPrompt = errors.New(`An Antigravity step cannot have a prompt that starts with "/".`)
	errAGYWorkspace   = errors.New("The workspace path contains characters that Antigravity cannot use in permission rules.")
	errAGYSessions    = errors.New("Session continuity is not available for Antigravity yet.")
	errAGYPrivateDir  = errors.New("Vela could not prepare its private folder for Antigravity. The folder agy next to its database must be a real folder, not a link.")
)

// What the preview and the native confirmation say about what a step may do.
const (
	noteNoSandbox   = "Claude's commands have no sandbox and use your account's access."
	noteAskCommands = "Vela asks before every command Claude runs."
	noteClaudeMCP   = "Vela asks before every MCP call Claude makes."
	noteMCPFile     = "Claude starts the servers in .mcp.json as the file is when the step starts, even if an earlier step changed it."
	noteSlash       = `Vela refuses a Claude prompt that starts with "/" while MCP servers are on.`
	// noteMCPFile for a profile that names its servers.
	noteMCPChosen     = "Claude starts only the chosen servers, as .mcp.json defines them when the step starts, even if an earlier step changed it."
	noteMCPUnreadable = "Vela cannot read .mcp.json now, and a step does not start while it is like this."
	notePersonal      = "Codex always applies your personal instructions in ~/.codex/AGENTS.md."
	noteCodexMCP      = "Codex MCP calls do not ask and run outside the sandbox."
	noteMCPWrites     = "MCP servers can change files, so a step that uses them counts as writing."
	noteDenied        = "One denied request fails the step."
	noteAGYPrivate    = "Antigravity runs with a private configuration, so your own Antigravity rules, hooks, servers and skills do not load."
	noteAGYFileList   = "Vela sends the names of the project files, up to 2,000, without files that Git ignores."
	noteAGYSandbox    = "Commands run in the sandbox of Antigravity, without network access and without your home folder. They can change files in the project and in temporary folders."
	noteAGYUnasked    = "At this level Antigravity's own file tools also change files in the project without asking."
	noteAGYRelies     = "Vela relies on Antigravity for that sandbox and does not check it."
)

// StepCapabilities is what an agent step may do and load, so the interface does
// not have to read it out of the policy text.
type StepCapabilities struct {
	Agent               string `json:"agent"`
	Level               string `json:"level"`
	ProjectInstructions bool   `json:"projectInstructions,omitempty"`
	MCPServers          bool   `json:"mcpServers,omitempty"`
	// MCPServerNames are the chosen servers; absent means every server.
	MCPServerNames    []string `json:"mcpServerNames,omitempty"`
	Skills            bool     `json:"skills,omitempty"`
	EditWithoutAsking bool     `json:"editWithoutAsking,omitempty"`
	Model             string   `json:"model,omitempty"`
	Effort            string   `json:"effort,omitempty"`
	// ChangedForRun marks a model and effort chosen for this run.
	ChangedForRun bool     `json:"changedForRun,omitempty"`
	Notes         []string `json:"notes,omitempty"`
}

// checkCapabilities refuses a level or a switch that the agent does not have.
func checkCapabilities(agent string, p storage.Profile) error {
	switch claude.Level(p.Permission) {
	case claude.ReadOnly, claude.WorkspaceWrite:
	case claude.ReadFiles:
		if agent != "claude" {
			return errPermission
		}
	case claude.RunCommands:
		if agent != "claude" && agent != "agy" {
			return errPermission
		}
	default:
		return errPermission
	}
	if p.Skills && agent != "codex" {
		return errSkills
	}
	if p.MCPServers && agent == "agy" {
		return errAGYMCP
	}
	// An empty list is not "every server": that form is no list at all.
	if p.MCPServers && p.MCPServerNames != nil {
		switch {
		case len(p.MCPServerNames) == 0:
			return errNoServers
		case len(p.MCPServerNames) > maxServerNames:
			return errManyServers
		case slices.ContainsFunc(p.MCPServerNames, func(name string) bool { return !validServerName(name) }):
			return errServerName
		}
	}
	return nil
}

const maxServerNames = 64

func validServerName(name string) bool { return validName(name) && utf8.ValidString(name) }

// serverNames is a chosen list in its stored form: sorted and without repeats,
// so order does not count as a change. No list stays no list.
func serverNames(names []string) []string {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

// editsUnaskedBy reports whether the profile's edit without asking applies.
func editsUnaskedBy(agent string, p storage.Profile) bool {
	level := claude.Level(p.Permission)
	return agent == "claude" && p.EditWithoutAsking && (level == claude.WorkspaceWrite || level == claude.RunCommands)
}

// recordFor is what a run records about the profile in effect for a step.
func recordFor(agent string, p storage.Profile) workflow.AgentRecord {
	record := workflow.AgentRecord{
		Agent: agent, Profile: p.ID, Level: p.Permission,
		ProjectInstructions: p.ProjectInstructions, MCPServers: p.MCPServers, Skills: p.Skills,
		EditWithoutAsking: editsUnaskedBy(agent, p), Model: p.Model, Effort: p.Effort,
	}
	if p.MCPServers {
		record.MCPServerNames = serverNames(p.MCPServerNames)
	}
	return record
}

func capabilitiesOf(agent string, p storage.Profile) *StepCapabilities {
	r := recordFor(agent, p)
	c := &StepCapabilities{
		Agent: agent, Level: r.Level, ProjectInstructions: r.ProjectInstructions, MCPServers: r.MCPServers,
		Skills: r.Skills, EditWithoutAsking: r.EditWithoutAsking, Model: r.Model, Effort: r.Effort,
		MCPServerNames: r.MCPServerNames,
	}
	switch agent {
	case "claude":
		if claude.Level(r.Level) == claude.RunCommands {
			c.Notes = append(c.Notes, noteNoSandbox, noteAskCommands)
		}
		if r.MCPServers {
			file := noteMCPFile
			if r.MCPServerNames != nil {
				file = noteMCPChosen
			}
			c.Notes = append(c.Notes, noteClaudeMCP, file, noteSlash, noteMCPWrites)
		}
		if level := claude.Level(r.Level); level == claude.WorkspaceWrite || level == claude.RunCommands || r.MCPServers {
			c.Notes = append(c.Notes, noteDenied)
		}
	case "codex":
		c.Notes = append(c.Notes, notePersonal)
		if r.MCPServers {
			c.Notes = append(c.Notes, noteCodexMCP, noteMCPWrites)
		}
	case "agy":
		c.Notes = append(c.Notes, noteAGYPrivate)
		switch claude.Level(r.Level) {
		case claude.ReadOnly:
			c.Notes = append(c.Notes, noteAGYFileList)
		case claude.WorkspaceWrite:
			c.Notes = append(c.Notes, noteAGYFileList, noteDenied)
		case claude.RunCommands:
			c.Notes = append(c.Notes, noteAGYSandbox, noteAGYUnasked, noteAGYRelies, noteDenied)
		}
	}
	return c
}

// words states the level and every switch that is on.
func (c *StepCapabilities) words() string {
	var text string
	switch c.Agent {
	case "claude":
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
	case "agy":
		tools := "reads files in the project"
		switch claude.Level(c.Level) {
		case claude.WorkspaceWrite:
			tools = "reads and writes files in the project, asks before each write"
		case claude.RunCommands:
			tools = "reads, writes and runs commands, asks before every command"
		}
		text = "Antigravity · " + c.Level + " · " + tools
	default:
		text = "Codex · " + c.Level
	}
	if c.ProjectInstructions {
		text += " · project instructions"
	}
	if c.MCPServers {
		text += " · MCP servers"
		if c.MCPServerNames != nil {
			text += ": " + adapters.QuoteList(c.MCPServerNames)
		}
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
		now, then := recordFor(s.Agent, profile), record
		now.Model, now.Effort, now.Chosen = record.Model, record.Effort, record.Chosen
		then.MCPServerNames = serverNames(record.MCPServerNames)
		// DeepEqual keeps no list, every server, apart from any list.
		if !reflect.DeepEqual(now, then) {
			return storage.Profile{}, errProfileChanged
		}
	}
	profile.Permission = record.Level
	profile.ProjectInstructions, profile.MCPServers, profile.Skills = record.ProjectInstructions, record.MCPServers, record.Skills
	profile.MCPServerNames = record.MCPServerNames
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

// leftOut says which chosen servers the workspace's .mcp.json lacks now. An
// earlier step may still change the file.
func leftOut(workspace string, chosen []string) []string {
	present, err := claude.ProjectServers(workspace)
	if err != nil {
		return []string{noteMCPUnreadable}
	}
	var missing []string
	for _, name := range chosen {
		if !slices.Contains(present, name) {
			missing = append(missing, name)
		}
	}
	if missing == nil {
		return nil
	}
	return []string{"Left out, not in .mcp.json now: " + adapters.QuoteList(missing) + "."}
}

// slashPrompt reports a step whose own prompt the Claude adapter would refuse.
// A resolved input can still make it refuse at run time.
func slashPrompt(p storage.Profile, agent string, prompt []byte, workspace string) bool {
	if agent != "claude" || !p.MCPServers || !strings.HasPrefix(strings.TrimSpace(string(prompt)), "/") {
		return false
	}
	if p.MCPServerNames == nil {
		return true
	}
	// With none of the chosen servers in the file, none is passed.
	present, _ := claude.ProjectServers(workspace)
	return slices.ContainsFunc(p.MCPServerNames, func(name string) bool { return slices.Contains(present, name) })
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
