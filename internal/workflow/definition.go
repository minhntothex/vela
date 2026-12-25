// Package workflow parses and validates Vela workflow definitions.
package workflow

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"time"

	"go.yaml.in/yaml/v3"
)

type Definition struct {
	Version Version `yaml:"version"`
	Name    string  `yaml:"name"`
	// Omitted when empty, so stored versions keep their bytes and review digest.
	Description string           `yaml:"description,omitempty" json:",omitempty"`
	Inputs      map[string]Input `yaml:"inputs,omitempty"`
	Steps       []Step           `yaml:"steps"`
	Loops       []Loop           `yaml:"loops,omitempty" json:",omitempty"`

	expanded   *expansion  // Set only by Expand, so no document can supply it.
	testSource *Definition // Set only by SingleStep, so no document can supply it.
}

// MaxDescriptionRunes is the longest description a workflow may have.
const MaxDescriptionRunes = 500

type Loop struct {
	ID        string `yaml:"id"`
	First     string `yaml:"first"`
	Last      string `yaml:"last"`
	Until     Until  `yaml:"until"`
	MaxRounds int    `yaml:"max_rounds"`
}

type Until struct {
	Output    string  `yaml:"output"`
	Equals    *string `yaml:"equals,omitempty" json:",omitempty"`
	NotEquals *string `yaml:"not_equals,omitempty" json:",omitempty"`
}

// Ends reports whether a captured verdict meets the stop rule. The verdict must
// be one of the output's listed values: with NotEquals, any other text would end
// the loop.
//
// An empty verdict is what a skipped round reads as. Ends returns false for it,
// but that is not a reason to start another round. Check for empty text first,
// and repeat only when verdict != "" && !Ends(verdict).
func (u Until) Ends(verdict string) bool {
	if verdict == "" {
		return false
	}
	if u.Equals != nil {
		return verdict == *u.Equals
	}
	return u.NotEquals != nil && verdict != *u.NotEquals
}

type Version int

func (v *Version) UnmarshalYAML(node *yaml.Node) error {
	if node.ShortTag() != "!!int" {
		return errors.New("workflow version must be an integer")
	}
	var n int
	if err := node.Decode(&n); err != nil {
		return err
	}
	*v = Version(n)
	return nil
}

type Input struct {
	Type     string `yaml:"type"`
	Required bool   `yaml:"required,omitempty"`
}

type StepType string

const (
	Agent    StepType = "agent"
	Command  StepType = "command"
	Approval StepType = "approval"
)

type Step struct {
	ID       string            `yaml:"id"`
	Type     StepType          `yaml:"type"`
	Disabled bool              `yaml:"disabled,omitempty"`
	Timeout  time.Duration     `yaml:"timeout,omitempty"`
	Retry    *Retry            `yaml:"retry,omitempty"`
	Outputs  map[string]Output `yaml:"outputs,omitempty"`
	When     []Condition       `yaml:"when,omitempty" json:",omitempty"`

	Agent      string `yaml:"agent,omitempty"`
	Profile    string `yaml:"profile,omitempty"`
	Continue   string `yaml:"continue,omitempty" json:",omitempty"`
	Questions  bool   `yaml:"questions,omitempty" json:",omitempty"`
	Prompt     string `yaml:"prompt,omitempty"`
	PromptFile string `yaml:"prompt_file,omitempty"`

	Executable        string   `yaml:"executable,omitempty"`
	Args              []string `yaml:"args,omitempty"`
	AcceptedExitCodes []int    `yaml:"accepted_exit_codes,omitempty"`

	Action   string   `yaml:"action,omitempty"`
	Target   string   `yaml:"target,omitempty"`
	Reason   string   `yaml:"reason,omitempty"`
	Evidence []string `yaml:"evidence,omitempty"`
}

type Condition struct {
	Ref   string  `yaml:"ref"`
	Test  string  `yaml:"test"`
	Value *string `yaml:"value,omitempty"`
}

type Retry struct {
	MaxAttempts int `yaml:"max_attempts"`
}

type OutputSource string

const (
	FinalResponse OutputSource = "final_response"
	Stdout        OutputSource = "stdout"
	File          OutputSource = "file"
	FinalLine     OutputSource = "final_line"
)

type Output struct {
	Source   OutputSource `yaml:"source"`
	Filename string       `yaml:"filename"`
	Path     string       `yaml:"path,omitempty"` // Workspace-relative source for file outputs.
	Required bool         `yaml:"required,omitempty"`
	Values   []string     `yaml:"values,omitempty" json:",omitempty"`
}

// Parse reads one V1 YAML document. It does not read referenced files or
// substitute template values.
func Parse(r io.Reader) (Definition, error) {
	var source bytes.Buffer
	decoder := yaml.NewDecoder(io.TeeReader(r, &source))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return Definition{}, fmt.Errorf("decode workflow: %w", err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return Definition{}, fmt.Errorf("decode trailing YAML: %w", err)
		}
		return Definition{}, errors.New("expected one workflow document")
	}
	if err := checkYAMLTypes(document.Content[0]); err != nil {
		return Definition{}, err
	}

	// Node.Decode does not offer KnownFields. Decode the checked source
	// again so unknown fields still fail, including in nested records.
	strict := yaml.NewDecoder(&source)
	strict.KnownFields(true)
	var def Definition
	if err := strict.Decode(&def); err != nil {
		return Definition{}, fmt.Errorf("decode workflow: %w", err)
	}
	if err := def.Validate(); err != nil {
		return Definition{}, err
	}
	return def, nil
}
