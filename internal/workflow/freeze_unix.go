//go:build unix

package workflow

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// MaxPromptBytes bounds capture of each prompt before template resolution.
const MaxPromptBytes = 1 << 20

var ErrLoopsUnavailable = errors.New("loops must be expanded before a run is frozen")

// Freeze reads prompts relative to the approved workspace directory. The
// caller owns the workspace and provides only nonsecret inputs and prompts.
// A definition with loops is accepted only after Expand.
func Freeze(d Definition, workspace string, inputs NonsecretInputs) (Frozen, error) {
	if len(d.Loops) > 0 && d.expanded == nil {
		return Frozen{}, ErrLoopsUnavailable
	}
	if err := d.Validate(); err != nil {
		return Frozen{}, err
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if _, ok := d.Inputs[name]; !ok {
			return Frozen{}, fmt.Errorf("unknown input %q", name)
		}
		if !utf8.ValidString(inputs[name]) {
			return Frozen{}, fmt.Errorf("input %q must be UTF-8", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Inputs)) {
		if d.Inputs[name].Required && strings.TrimSpace(inputs[name]) == "" {
			return Frozen{}, fmt.Errorf("required input %q is missing or blank", name)
		}
	}
	if !filepath.IsAbs(workspace) {
		return Frozen{}, errors.New("workspace must be an absolute directory")
	}
	canonical, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return Frozen{}, fmt.Errorf("resolve workspace: %w", err)
	}
	if !utf8.ValidString(canonical) {
		return Frozen{}, errors.New("workspace path must be UTF-8")
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return Frozen{}, fmt.Errorf("open workspace: %w", err)
	}
	defer root.Close()

	// Prompts come from the reviewed steps, so every round reads the same bytes.
	source := d
	if d.expanded != nil {
		source = d.expanded.source
	}
	positions := make(map[string]int, len(source.Steps))
	for i, step := range source.Steps {
		positions[step.ID] = i
	}
	frozen := Frozen{Workspace: canonical, Inputs: maps.Clone(inputs), Prompts: make(map[string][]byte)}
	if frozen.Expansion, err = d.expansion(); err != nil {
		return Frozen{}, err
	}
	for i, step := range source.Steps {
		if step.Disabled || step.Type != Agent {
			continue
		}
		var prompt []byte
		if step.PromptFile != "" {
			prompt, err = readPrompt(root, step.PromptFile)
			if err != nil {
				return Frozen{}, fmt.Errorf("step %q prompt file: %w", step.ID, err)
			}
			if !utf8.Valid(prompt) || bytes.IndexByte(prompt, 0) >= 0 {
				return Frozen{}, fmt.Errorf("step %q prompt file must be UTF-8 text without NUL", step.ID)
			}
			text := string(prompt)
			if strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF")) == "" {
				return Frozen{}, fmt.Errorf("step %q prompt file is blank", step.ID)
			}
			if err := source.validateText(text, i, positions); err != nil {
				// Reference errors can quote source text. Keep it out of diagnostics.
				return Frozen{}, fmt.Errorf("step %q prompt file has an invalid reference", step.ID)
			}
		} else {
			if len(step.Prompt) > MaxPromptBytes {
				return Frozen{}, fmt.Errorf("step %q prompt exceeds %d bytes", step.ID, MaxPromptBytes)
			}
			prompt = []byte(step.Prompt)
		}
		frozen.Prompts[step.ID] = prompt
	}
	return frozen, nil
}

func readPrompt(root *os.Root, name string) ([]byte, error) {
	info, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("prompt must be a regular file")
	}
	// A replacement FIFO must not block the open between Stat and f.Stat.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("prompt must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxPromptBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPromptBytes {
		return nil, fmt.Errorf("prompt exceeds %d bytes", MaxPromptBytes)
	}
	return data, nil
}
