package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// RunAdapter dispatches one attempt. Publish terminal output only after Run
// confirms the outcome. An adapter error leaves the attempt unresolved.
func RunAdapter(ctx context.Context, adapter Adapter, attempt Attempt, emit func(Event)) error {
	if !validAttemptKey(attempt.Key) {
		return errors.New("invalid attempt key")
	}
	if !filepath.IsAbs(attempt.Workspace) {
		return errors.New("adapter requires an absolute workspace")
	}
	info, err := os.Stat(attempt.Workspace)
	if err != nil || !info.IsDir() {
		return errors.New("adapter workspace must be an existing directory")
	}
	if adapter == nil || emit == nil {
		return errors.New("adapter and event sink required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	completion := NewCompletion(attempt.Key)
	var mu sync.Mutex
	var terminal *Result
	closed := false
	err = adapter.Run(ctx, attempt, func(event Event) {
		mu.Lock()
		defer mu.Unlock()
		if closed || event.Key != attempt.Key {
			return
		}
		if event.Kind != Terminal {
			event.Result = Result{}
			emit(event)
			return
		}
		if result, ok := completion.Accept(event); ok {
			terminal = &result
		}
	})
	mu.Lock()
	closed = true
	mu.Unlock()
	if err != nil {
		return err
	}
	if terminal == nil {
		return errors.New("adapter returned without a matching terminal result")
	}
	emit(Event{Key: attempt.Key, Kind: Terminal, Result: *terminal})
	return nil
}
