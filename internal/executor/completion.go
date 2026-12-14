package executor

import (
	"strings"
	"sync/atomic"
)

// Completion accepts a single terminal outcome for one dispatched attempt.
// Create a new instance for each attempt and share it across event sources.
type Completion struct {
	key  AttemptKey
	done atomic.Bool
}

func NewCompletion(key AttemptKey) *Completion {
	return &Completion{key: key}
}

// Accept returns the result only to the caller that wins the terminal transition.
// Invalid, unrelated and nonterminal events leave the attempt open.
func (c *Completion) Accept(event Event) (Result, bool) {
	if event.Kind != Terminal || event.Key != c.key ||
		strings.TrimSpace(c.key.RunID) == "" || strings.TrimSpace(c.key.StepID) == "" ||
		strings.TrimSpace(c.key.AttemptID) == "" {
		return Result{}, false
	}

	result := event.Result
	switch result.Status {
	case Completed:
	case Failed, Cancelled, Interrupted:
		result.FinalResponse = ""
	default:
		return Result{}, false
	}
	if !c.done.CompareAndSwap(false, true) {
		return Result{}, false
	}
	return result, true
}
