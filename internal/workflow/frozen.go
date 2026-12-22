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

// Frozen holds the captured workspace, input values and prompt bytes. Prompts
// are keyed by the ID of the enabled agent step in the reviewed definition, so
// every round of a loop shares one, and have not had substitutions applied.
type Frozen struct {
	Workspace string
	Inputs    NonsecretInputs
	Prompts   map[string][]byte
	// UIStart requires the selected project at initial claim only.
	UIStart bool `json:",omitempty"`
	// Managed distinguishes a reviewed empty context from an unmanaged fixture.
	Managed        bool                        `json:",omitempty"`
	Context        map[string]ContextReference `json:",omitempty"`
	DefaultTimeout time.Duration               `json:",omitempty"`
	// Expansion is set only for a workflow with loops.
	Expansion *Expansion `json:",omitempty"`
}
