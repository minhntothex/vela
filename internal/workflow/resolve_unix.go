//go:build unix

package workflow

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxInlineBytes bounds the total resolved prompt or command arguments.
const MaxInlineBytes = MaxPromptBytes

type ResolvedStep struct {
	Prompt string
	Args   []string
}

// OutputReference identifies a declared output from a preceding step.
type OutputReference struct {
	StepID string
	Name   string
	Output Output
	Path   bool // True requests a verified absolute filename.
}

type ResolveOptions struct {
	ContextFiles map[string]string // Legacy unmanaged workflows only.
	// ReadOutput must return data verified against the accepted attempt's metadata.
	ReadOutput func(OutputReference) (string, error)
	// AllowPath evaluates the consuming step's access to a verified path.
	// A nil policy denies path references. An expanded step is passed as its
	// source ID, under which policies are kept.
	AllowPath func(stepID, path string) bool
	// Ran reports whether a step completed; see Definition.Producer. A nil
	// function fails a reference from after a loop, which is what a forecast
	// wants while the loop is unfinished.
	Ran func(stepID string) bool
}

var errUnexpanded = errors.New("loop definition must be expanded")

// ResolveConditions uses the same verified sources as template resolution.
func ResolveConditions(d Definition, frozen Frozen, stepID string, options ResolveOptions) (bool, []ConditionResult, error) {
	return withConditionValues(d, frozen, stepID, options, func(resolve func(string) (string, error)) (bool, []ConditionResult, error) {
		return d.EvaluateConditions(stepID, resolve)
	})
}

// ForecastConditions tests conditions of a step without validating d. It serves
// a forecast that has validated d once; a decision uses ResolveConditions, which
// validates before it acts.
func ForecastConditions(d Definition, frozen Frozen, stepID string, options ResolveOptions, conditions []Condition) (bool, error) {
	match, _, err := withConditionValues(d, frozen, stepID, options, func(resolve func(string) (string, error)) (bool, []ConditionResult, error) {
		return matchConditions(conditions, resolve)
	})
	return match, err
}

func withConditionValues(d Definition, frozen Frozen, stepID string, options ResolveOptions, evaluate func(func(string) (string, error)) (bool, []ConditionResult, error)) (bool, []ConditionResult, error) {
	if len(d.Loops) > 0 && d.expanded == nil {
		return false, nil, errUnexpanded
	}
	positions := make(map[string]int, len(d.Steps))
	for i, step := range d.Steps {
		if _, exists := positions[step.ID]; exists {
			return false, nil, errors.New("duplicate step identity")
		}
		positions[step.ID] = i
	}
	i, ok := positions[stepID]
	if !ok || d.Steps[i].Disabled {
		return false, nil, errors.New("unknown or disabled consumer step")
	}
	r := resolver{def: d, frozen: frozen, options: options, positions: positions, consumer: i, values: make(map[valueKey]string)}
	defer func() {
		if r.root != nil {
			r.root.Close()
		}
	}()
	return evaluate(func(expression string) (string, error) {
		ref, err := parseReference(expression, false)
		if err != nil {
			return "", err
		}
		if ref.root == "inputs" && !d.Inputs[ref.name].Required {
			if _, present := frozen.Inputs[ref.name]; !present {
				return "", nil
			}
		}
		value, err := r.lookup(valueKey{ref: ref})
		if err != nil {
			return "", err
		}
		var checked strings.Builder
		if err := appendText(&checked, value, MaxInlineBytes); err != nil {
			return "", err
		}
		return value, nil
	})
}

// ResolveStep uses the stored definition and frozen data for one enabled
// agent or command step. Inserted values are opaque UTF-8 text.
func ResolveStep(d Definition, frozen Frozen, stepID string, options ResolveOptions) (ResolvedStep, error) {
	if len(d.Loops) > 0 && d.expanded == nil {
		return ResolvedStep{}, errUnexpanded
	}
	positions := make(map[string]int, len(d.Steps))
	for i, step := range d.Steps {
		if _, exists := positions[step.ID]; exists {
			return ResolvedStep{}, errors.New("duplicate step identity")
		}
		positions[step.ID] = i
	}
	i, ok := positions[stepID]
	if !ok || d.Steps[i].Disabled {
		return ResolvedStep{}, errors.New("unknown or disabled consumer step")
	}
	step := d.Steps[i]
	r := resolver{
		def: d, frozen: frozen, options: options, positions: positions, consumer: i,
		values: make(map[valueKey]string),
	}
	defer func() {
		if r.root != nil {
			r.root.Close()
		}
	}()
	switch step.Type {
	case Agent:
		prompt, ok := frozen.Prompts[d.SourceID(stepID)]
		if !ok {
			return ResolvedStep{}, errors.New("missing frozen prompt")
		}
		if len(prompt) > MaxInlineBytes {
			return ResolvedStep{}, errInlineLimit
		}
		text, err := r.expand(string(prompt), MaxInlineBytes)
		if err != nil {
			return ResolvedStep{}, fmt.Errorf("prompt: %w", err)
		}
		if strings.TrimFunc(text, func(r rune) bool { return r == '\uFEFF' || unicode.IsSpace(r) }) == "" {
			return ResolvedStep{}, errors.New("resolved agent prompt is blank")
		}
		return ResolvedStep{Prompt: text}, nil
	case Command:
		if !staticShellPrefix(step) {
			return ResolvedStep{}, errors.New("shell options and script must be static before argument interpolation")
		}
		out := ResolvedStep{Args: make([]string, len(step.Args))}
		remaining := MaxInlineBytes
		for i, arg := range step.Args {
			text, err := r.expand(arg, remaining)
			if err != nil {
				return ResolvedStep{}, fmt.Errorf("argument %d: %w", i+1, err)
			}
			out.Args[i] = text
			remaining -= len(text)
		}
		return out, nil
	default:
		return ResolvedStep{}, errors.New("consumer step does not accept templates")
	}
}

// staticShellPrefix checks direct shell names only. Wrappers, renamed
// executables and what a fixed script does with its data are outside this check.
func staticShellPrefix(step Step) bool {
	for i, arg := range step.Args {
		if !strings.Contains(arg, "{{") {
			continue
		}
		// Only the prefix before the first substitution can establish a
		// fixed script (or script filename) followed by positional data.
		switch strings.ToLower(filepath.Base(step.Executable)) {
		case "sh", "bash", "rbash", "dash", "ash", "ksh", "ksh93", "mksh", "zsh", "rzsh":
			return hasFixedScript(step.Args[:i])
		case "fish", "csh", "tcsh", "nu", "pwsh", "powershell":
			return false
		}
		break
	}
	return true
}

func hasFixedScript(prefix []string) bool {
	for i, arg := range prefix {
		switch {
		case arg == "--":
			return i+1 < len(prefix)
		case strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "+"):
			// Accept only known short flags without operands, including
			// clusters like -ec. Unknown option arity makes the script
			// boundary ambiguous, so reject interpolation in that case.
			if len(arg) == 1 || strings.TrimLeft(arg[1:], "cefilnuvx") != "" {
				return false
			}
		default:
			return true
		}
	}
	return false
}

var errInlineLimit = errors.New("inline content exceeds the byte limit")

type valueKey struct {
	ref  reference
	path bool
}

type resolver struct {
	def       Definition
	frozen    Frozen
	options   ResolveOptions
	positions map[string]int
	consumer  int
	values    map[valueKey]string
	root      *os.Root
}

func (r *resolver) expand(source string, limit int) (string, error) {
	var out strings.Builder
	for {
		literal, rest, found := strings.Cut(source, "{{")
		if err := appendText(&out, literal, limit); err != nil {
			return "", err
		}
		if !found {
			return out.String(), nil
		}
		expression, next, closed := strings.Cut(rest, "}}")
		if !closed {
			return "", errors.New("invalid template reference")
		}
		expression = strings.TrimSpace(expression)
		ref, err := parseReference(expression, false)
		if err != nil {
			return "", errors.New("invalid template reference")
		}
		key := valueKey{ref: ref, path: ref.root == "steps" && strings.HasSuffix(expression, ".path")}
		value, err := r.lookup(key)
		if err != nil {
			return "", err
		}
		if err := appendText(&out, value, limit); err != nil {
			if err == errInlineLimit && ref.root == "steps" && !key.path && r.options.AllowPath != nil {
				return "", fmt.Errorf("%w, use .path if the consumer can read the artifact", err)
			}
			return "", err
		}
		source = next
	}
}

func appendText(out *strings.Builder, text string, limit int) error {
	if len(text) > limit-out.Len() {
		return errInlineLimit
	}
	if !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return errors.New("inline content must be UTF-8 without NUL")
	}
	out.WriteString(text)
	return nil
}

func (r *resolver) lookup(key valueKey) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	value, err := r.load(key)
	if err != nil {
		return "", err
	}
	r.values[key] = value
	return value, nil
}

func (r *resolver) load(key valueKey) (string, error) {
	ref := key.ref
	switch ref.root {
	case "inputs":
		input, declared := r.def.Inputs[ref.name]
		value, present := r.frozen.Inputs[ref.name]
		if !declared || !present || input.Required && strings.TrimSpace(value) == "" {
			return "", errors.New("missing template input")
		}
		return value, nil
	case "project":
		return r.context(ref.name)
	case "steps", "previous":
		if r.def.testSource != nil {
			if key.path {
				return "", errors.New("consumer has no artifact path access")
			}
			if r.def.validateProducer(ref, r.consumer, r.positions) != nil || r.frozen.Test == nil {
				return "", errors.New("unavailable producer output")
			}
			expr := ref.root + "." + ref.producer + ".outputs." + ref.name + ".content"
			value, ok := r.frozen.Test.Samples[expr]
			if !ok {
				return "", errors.New("missing test sample")
			}
			return value, nil
		}
		if r.def.validateProducer(ref, r.consumer, r.positions) != nil || r.options.ReadOutput == nil {
			return "", errors.New("unavailable producer output")
		}
		if key.path && r.options.AllowPath == nil {
			return "", errors.New("consumer has no artifact path access")
		}
		consumer := r.def.Steps[r.consumer].ID
		id, err := r.def.Producer(consumer, ref.producer, ref.root == "previous", r.options.Ran)
		if err != nil {
			return "", errors.New("unavailable producer output")
		}
		if id == "" {
			return "", nil
		}
		producer := r.def.Steps[r.positions[id]]
		value, err := r.options.ReadOutput(OutputReference{
			StepID: producer.ID, Name: ref.name, Output: producer.Outputs[ref.name], Path: key.path,
		})
		if err != nil {
			return "", errors.New("could not verify accepted producer output")
		}
		if key.path {
			if !filepath.IsAbs(value) || strings.IndexByte(value, 0) >= 0 ||
				!r.options.AllowPath(r.def.SourceID(consumer), value) {
				return "", errors.New("consumer has no artifact path access")
			}
		}
		return value, nil
	default:
		return "", errors.New("invalid template reference")
	}
}

func (r *resolver) context(name string) (string, error) {
	file, exists := r.options.ContextFiles[name]
	ref, reviewed := r.frozen.Context[name]
	if r.frozen.Managed || r.frozen.Context != nil {
		file, exists = ref.Path, reviewed
	}
	if !exists || !relativeFile(file) || !filepath.IsAbs(r.frozen.Workspace) {
		return "", errors.New("unavailable configured project context")
	}
	if r.root == nil {
		root, err := os.OpenRoot(r.frozen.Workspace)
		if err != nil {
			return "", errors.New("could not open project context workspace")
		}
		r.root = root
	}
	data, err := readPrompt(r.root, file)
	if err != nil {
		return "", errors.New("could not read project context within the byte limit")
	}
	// Consume the same buffer that was hashed. Never reopen after verification.
	if reviewed && sha256.Sum256(data) != ref.SHA256 {
		return "", errors.New("project context has changed since review")
	}
	return string(data), nil
}
