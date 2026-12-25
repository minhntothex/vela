package workflow

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
)

// expansionVersion changes when Expand starts to give other steps or origins
// for the same definition.
const expansionVersion = 1

// ErrExpansionMismatch makes a stored run unavailable. Its text is fixed: it
// never quotes the workflow or the stored data.
var ErrExpansionMismatch = errors.New("The stored loop rounds do not match the reviewed workflow.")

// ErrTestMismatch makes a stored step test unavailable. Its text is fixed: it
// never quotes the workflow or the stored data.
var ErrTestMismatch = errors.New("The stored step test does not match the reviewed workflow.")

// Expansion records how a run's loops were expanded when the run was frozen.
type Expansion struct {
	Version int
	Origins []Origin
	Digest  [32]byte // SHA-256 of the expanded steps.
}

// expansion describes an expanded definition. It is nil for any other one.
func (d Definition) expansion() (*Expansion, error) {
	if d.expanded == nil {
		return nil, nil
	}
	data, err := json.Marshal(d.Steps)
	if err != nil {
		return nil, err
	}
	return &Expansion{Version: expansionVersion, Origins: d.Origins(), Digest: sha256.Sum256(data)}, nil
}

// Restore returns the steps of a stored run: d is its reviewed definition and
// frozen is what the run froze. A plain definition comes back as is.
func Restore(d Definition, frozen Frozen) (Definition, error) {
	if frozen.Test != nil {
		if frozen.Expansion != nil {
			return Definition{}, ErrTestMismatch
		}
		return restoreTest(d, frozen)
	}
	stored := frozen.Expansion
	if len(d.Loops) == 0 && stored == nil {
		return d, nil
	}
	if len(d.Loops) == 0 || stored == nil {
		return Definition{}, ErrExpansionMismatch
	}
	out, err := Expand(d)
	if err != nil {
		return Definition{}, ErrExpansionMismatch
	}
	want, err := out.expansion()
	if err != nil || stored.Version != want.Version || stored.Digest != want.Digest || !slices.Equal(stored.Origins, want.Origins) {
		return Definition{}, ErrExpansionMismatch
	}
	return out, nil
}

// LoopLimit reports the type of the record that a run pauses on when no round
// ended its loop.
func (t StepType) LoopLimit() bool { return t == loopLimit }

// LimitRecord returns the stop rule and the verdict steps, one for each round,
// of the loop that stepID is the limit record of.
func (d Definition) LimitRecord(stepID string) (until Until, verdicts []string, ok bool) {
	if d.expanded == nil {
		return Until{}, nil, false
	}
	o, found := d.expanded.origin(stepID)
	if !found || !o.Limit {
		return Until{}, nil, false
	}
	loop := d.expanded.loop(o.Loop)
	for round := 1; round <= loop.MaxRounds; round++ {
		verdicts = append(verdicts, roundID(loop.Last, round))
	}
	return loop.Until, verdicts, true
}
