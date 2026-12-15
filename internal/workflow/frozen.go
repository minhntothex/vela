package workflow

// NonsecretInputs contains only values cleared for persistence by the caller.
// Credentials are resolved separately and must never be passed here.
type NonsecretInputs map[string]string

// Frozen holds the captured workspace, input values and prompt bytes. Prompts
// are keyed by enabled agent step ID and have not had substitutions applied.
type Frozen struct {
	Workspace string
	Inputs    NonsecretInputs
	Prompts   map[string][]byte
}
