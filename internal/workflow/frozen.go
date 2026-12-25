package workflow

import "time"

// ContextReference binds a configured workspace-relative file to its reviewed bytes.
type ContextReference struct {
	Path   string
	SHA256 [32]byte
}

// NonsecretInputs contains only values cleared for persistence by the caller.
// Credentials are resolved separately and must never be passed here.
type NonsecretInputs map[string]string

// AgentRecord is the profile in effect for one agent step when its run was
// reviewed. Resume, retry, approve and continue hold the step to it.
type AgentRecord struct {
	Agent string
	// Profile is the ID of the profile, or empty for the CLI default.
	Profile             string `json:",omitempty"`
	Level               string
	ProjectInstructions bool `json:",omitempty"`
	MCPServers          bool `json:",omitempty"`
	// MCPServerNames is sorted and without repeats. Absent means every server.
	MCPServerNames []string `json:",omitempty"`
	Skills         bool     `json:",omitempty"`
	// EditWithoutAsking is absent from records of v1.4.0, so such a run is
	// refused for a profile that has the option on.
	EditWithoutAsking bool   `json:",omitempty"`
	Model             string `json:",omitempty"`
	Effort            string `json:",omitempty"`
	// Chosen marks a model and effort chosen for the run in place of the
	// profile's.
	Chosen bool `json:",omitempty"`
}

// Worktree records a run's Git worktree. Stored in Frozen so every later
// action checks the worktree against the repository and base commit.
type Worktree struct {
	Project    string
	Repository string
	Root       string
	Branch     string
	Base       string
}

// Frozen holds the captured workspace, input values and prompt bytes. Prompts
// are keyed by the ID of the enabled agent step in the reviewed definition, so
// every round of a loop shares one, and have not had substitutions applied.
type Frozen struct {
	Workspace string
	Inputs    NonsecretInputs
	Prompts   map[string][]byte
	// UIStart marks a start from the interface: the claim requires the project to
	// exist, and each attempt rechecks the workspace and the executable.
	UIStart bool `json:",omitempty"`
	// Managed distinguishes a reviewed empty context from an unmanaged fixture.
	Managed        bool                        `json:",omitempty"`
	Context        map[string]ContextReference `json:",omitempty"`
	DefaultTimeout time.Duration               `json:",omitempty"`
	// Agents records what each agent step was reviewed to run with, keyed as
	// Prompts is. A run from before v1.4.0 has none.
	Agents map[string]AgentRecord `json:",omitempty"`
	// Expansion is set only for a workflow with loops.
	Expansion *Expansion `json:",omitempty"`
	// AutoResumeMax is the maximum number of automatic resumes after usage
	// limits. Absent means automatic resume is off.
	AutoResumeMax int `json:",omitempty"`
	// Test is set only for a single-step test run.
	Test *StepTest `json:",omitempty"`
	// Worktree is set when the run executes in its own Git worktree.
	Worktree *Worktree `json:",omitempty"`
}

// StepTest records the tested step ID and its sample values.
type StepTest struct {
	Step    string
	Samples map[string]string
}
