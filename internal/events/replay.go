package events

import (
	"context"
	"errors"
	"slices"
)

// ReplayFunc fetches durable events with sequence strictly greater than after.
// Return hasMore=true when additional pages remain in storage.
type ReplayFunc func(ctx context.Context, after int64) (events []RunEvent, hasMore bool, err error)

// OrderedStream reconciles a snapshot cursor with live batched events and
// storage replay, guaranteeing contiguous sequence order without duplicates.
type OrderedStream struct {
	runID        string
	lastSequence int64
}

func NewOrderedStream(runID string, snapshotSequence int64) *OrderedStream {
	if snapshotSequence < 0 {
		snapshotSequence = 0
	}
	return &OrderedStream{runID: runID, lastSequence: snapshotSequence}
}

// LastSequence returns the highest contiguous durable sequence applied so far.
func (o *OrderedStream) LastSequence() int64 {
	return o.lastSequence
}

// ApplyReplay applies a slice of durable events fetched from storage,
// deduplicating anything already seen and enforcing monotonic sequence order.
func (o *OrderedStream) ApplyReplay(replayed []RunEvent) ([]RunEvent, error) {
	if len(replayed) == 0 {
		return nil, nil
	}
	sorted := slices.Clone(replayed)
	slices.SortFunc(sorted, func(a, b RunEvent) int {
		if a.Sequence < b.Sequence {
			return -1
		}
		if a.Sequence > b.Sequence {
			return 1
		}
		return 0
	})
	var applied []RunEvent
	for _, ev := range sorted {
		if ev.RunID != o.runID {
			continue
		}
		if ev.Sequence <= o.lastSequence {
			continue
		}
		if ev.Sequence != o.lastSequence+1 {
			return applied, errors.New("non-contiguous durable event sequence in replay")
		}
		o.lastSequence = ev.Sequence
		applied = append(applied, ev)
	}
	return applied, nil
}

// ApplyBatch integrates a live batch, invoking replay when a gap or sequence jump
// is detected. Applied events are returned in strict ascending sequence order
// with duplicates removed.
func (o *OrderedStream) ApplyBatch(ctx context.Context, batch Batch, replay ReplayFunc) (applied []RunEvent, logsNeedCatchup bool, err error) {
	if batch.RunID != o.runID {
		return nil, false, nil
	}
	logsNeedCatchup = batch.LogsDropped > 0

	needsReplay := batch.Gap
	if !needsReplay {
		expected := o.lastSequence + 1
		for _, ev := range batch.Events {
			if ev.RunID != o.runID || ev.Sequence <= o.lastSequence {
				continue
			}
			if ev.Sequence > expected {
				needsReplay = true
				break
			}
			expected = ev.Sequence + 1
		}
		if !needsReplay && batch.LastSequence >= expected {
			needsReplay = true
		}
	}

	if needsReplay {
		if replay == nil {
			return nil, logsNeedCatchup, errors.New("replay required to recover event gap")
		}
		for {
			before := o.lastSequence
			page, hasMore, replayErr := replay(ctx, o.lastSequence)
			if replayErr != nil {
				return applied, logsNeedCatchup, replayErr
			}
			got, applyErr := o.ApplyReplay(page)
			applied = append(applied, got...)
			if applyErr != nil {
				return applied, logsNeedCatchup, applyErr
			}
			if !hasMore || o.lastSequence == before {
				break
			}
		}
	}

	for _, ev := range batch.Events {
		if ev.RunID != o.runID || ev.Sequence <= o.lastSequence {
			continue
		}
		if ev.Sequence != o.lastSequence+1 {
			if replay == nil {
				return applied, logsNeedCatchup, errors.New("replay required to recover event gap")
			}
			for {
				before := o.lastSequence
				page, hasMore, replayErr := replay(ctx, o.lastSequence)
				if replayErr != nil {
					return applied, logsNeedCatchup, replayErr
				}
				got, applyErr := o.ApplyReplay(page)
				applied = append(applied, got...)
				if applyErr != nil {
					return applied, logsNeedCatchup, applyErr
				}
				if !hasMore || o.lastSequence == before {
					break
				}
			}
			break
		}
		o.lastSequence = ev.Sequence
		applied = append(applied, ev)
	}
	return applied, logsNeedCatchup, nil
}
