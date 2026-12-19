package events

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestHubBatchingAndImmediateTerminalFlush(t *testing.T) {
	hub := NewHub(HubConfig{
		FlushInterval: 200 * time.Millisecond,
		MaxBatchItems: 64,
		ChannelSize:   8,
	})
	defer hub.Close()

	sub := hub.Subscribe("run-1")
	defer sub.Close()

	// Publish a small burst that should coalesce into a single batch on FlushInterval
	// OR flush immediately when a terminal event arrives.
	start := time.Now()
	hub.PublishEvent(RunEvent{RunID: "run-1", Sequence: 1, Status: "running"})
	hub.PublishEvent(RunEvent{RunID: "run-1", Sequence: 2, StepID: "s1", Status: "running"})
	hub.PublishEvent(RunEvent{RunID: "run-1", Sequence: 3, Status: "completed"}) // terminal

	select {
	case batch := <-sub.C():
		if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
			t.Fatalf("terminal event waited for flush timer: %v", elapsed)
		}
		if batch.RunID != "run-1" || batch.Gap || batch.LastSequence != 3 {
			t.Fatalf("unexpected batch metadata: %+v", batch)
		}
		if len(batch.Events) != 3 {
			t.Fatalf("expected 3 coalesced events, got %d", len(batch.Events))
		}
		for i, want := range []int64{1, 2, 3} {
			if batch.Events[i].Sequence != want {
				t.Fatalf("event %d seq=%d want %d", i, batch.Events[i].Sequence, want)
			}
		}
		if !batch.Events[2].Terminal {
			t.Fatal("expected terminal flag on completed run event")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for batch")
	}
}

func TestSlowConsumerDoesNotStallProducerOrLoseTerminalEvent(t *testing.T) {
	beforeGoroutines := runtime.NumGoroutine()

	hub := NewHub(HubConfig{
		FlushInterval:    5 * time.Millisecond,
		MaxBatchItems:    8,
		MaxPendingEvents: 8,
		MaxPendingLogs:   16,
		ChannelSize:      1,
	})

	slow := hub.Subscribe("run-slow")
	fast := hub.Subscribe("run-slow")

	var fastEvents []RunEvent
	var fastLogs int
	var fastDone sync.WaitGroup
	fastDone.Add(1)
	go func() {
		defer fastDone.Done()
		for batch := range fast.C() {
			fastEvents = append(fastEvents, batch.Events...)
			fastLogs += len(batch.Logs)
			for _, ev := range batch.Events {
				if ev.Terminal {
					return
				}
			}
		}
	}()

	const totalEvents = 500
	const totalLogs = 2000

	// Producer publishes rapidly while slow consumer does NOT read at all.
	start := time.Now()
	for i := 1; i <= totalLogs; i++ {
		hub.PublishLog(LogChunk{
			RunID: "run-slow", StepID: "step-1", AttemptID: "att-1",
			Seq: int64(i), Stream: "stdout", Text: "line",
		})
	}
	for i := 1; i <= totalEvents; i++ {
		status := "running"
		stepID := "step-1"
		if i == totalEvents {
			status = "completed"
			stepID = ""
		}
		hub.PublishEvent(RunEvent{
			RunID: "run-slow", Sequence: int64(i), StepID: stepID, Status: status,
		})
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("producer stalled behind slow consumer: %v", elapsed)
	}

	// Fast sibling should have received the terminal event promptly.
	fastWait := make(chan struct{})
	go func() {
		fastDone.Wait()
		close(fastWait)
	}()
	select {
	case <-fastWait:
	case <-time.After(3 * time.Second):
		t.Fatal("fast subscriber stalled behind slow consumer")
	}
	fast.Close()

	// Now slow consumer wakes up and drains its channel.
	var sawGap bool
	var sawTerminal bool
	var droppedLogs int
	var maxSeq int64
	deadline := time.After(3 * time.Second)
drain:
	for {
		select {
		case batch, ok := <-slow.C():
			if !ok {
				break drain
			}
			if batch.Gap {
				sawGap = true
			}
			droppedLogs += batch.LogsDropped
			if batch.LastSequence > maxSeq {
				maxSeq = batch.LastSequence
			}
			for _, ev := range batch.Events {
				if ev.Terminal && ev.Sequence == totalEvents && ev.Status == "completed" {
					sawTerminal = true
				}
			}
			if sawTerminal {
				break drain
			}
		case <-deadline:
			t.Fatalf("slow consumer did not receive terminal event (sawGap=%v droppedLogs=%d maxSeq=%d)", sawGap, droppedLogs, maxSeq)
		}
	}
	if !sawGap {
		t.Fatal("expected slow consumer to observe durable event gap")
	}
	if droppedLogs == 0 {
		t.Fatal("expected slow consumer to report dropped log chunks")
	}
	if maxSeq != totalEvents {
		t.Fatalf("maxSeq=%d want %d", maxSeq, totalEvents)
	}

	slow.Close()
	hub.Close()

	// Verify no goroutines leaked from closed hub/subscriptions.
	for range 20 {
		if runtime.NumGoroutine() <= beforeGoroutines+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: before=%d after=%d", beforeGoroutines, runtime.NumGoroutine())
}

func TestOrderedStreamDeduplicatesAndRecoversGaps(t *testing.T) {
	ctx := t.Context()
	// Persisted truth: sequences 1..10.
	persisted := make([]RunEvent, 10)
	for i := range 10 {
		seq := int64(i + 1)
		status := "running"
		stepID := "s1"
		if seq == 10 {
			status = "completed"
			stepID = ""
		}
		persisted[i] = RunEvent{
			RunID: "r1", Sequence: seq, StepID: stepID, Status: status,
			Terminal: IsTerminalRunEvent(stepID, status),
		}
	}

	replayCalls := 0
	replayFn := func(_ context.Context, after int64) ([]RunEvent, bool, error) {
		replayCalls++
		var page []RunEvent
		for _, ev := range persisted {
			if ev.Sequence > after {
				page = append(page, ev)
				if len(page) == 3 {
					break
				}
			}
		}
		hasMore := len(page) > 0 && page[len(page)-1].Sequence < 10
		return page, hasMore, nil
	}

	// Snapshot loaded at sequence 3.
	stream := NewOrderedStream("r1", 3)
	var applied []int64

	// Batch 1: overlaps seq 2,3 and advances seq 4.
	got, logsGap, err := stream.ApplyBatch(ctx, Batch{
		RunID:        "r1",
		Events:       []RunEvent{persisted[1], persisted[2], persisted[3]},
		LastSequence: 4,
	}, replayFn)
	if err != nil || logsGap {
		t.Fatalf("batch 1: err=%v logsGap=%v", err, logsGap)
	}
	for _, ev := range got {
		applied = append(applied, ev.Sequence)
	}
	if replayCalls != 0 {
		t.Fatalf("unexpected replay on contiguous batch: %d", replayCalls)
	}

	// Batch 2: slow consumer gap — jumps straight to seq 10 (terminal) with Gap=true and dropped logs.
	got, logsGap, err = stream.ApplyBatch(ctx, Batch{
		RunID:        "r1",
		Events:       []RunEvent{persisted[9]},
		Gap:          true,
		LogsDropped:  42,
		LastSequence: 10,
	}, replayFn)
	if err != nil || !logsGap {
		t.Fatalf("batch 2: err=%v logsGap=%v", err, logsGap)
	}
	for _, ev := range got {
		applied = append(applied, ev.Sequence)
	}

	// Batch 3: stale duplicate redelivery of seq 7..10 must yield zero events.
	got, _, err = stream.ApplyBatch(ctx, Batch{
		RunID:        "r1",
		Events:       persisted[6:10],
		LastSequence: 10,
	}, replayFn)
	if err != nil || len(got) != 0 {
		t.Fatalf("expected duplicate batch to be ignored, got %d err=%v", len(got), err)
	}

	// Verify exact contiguous 4..10 with zero duplicates.
	want := []int64{4, 5, 6, 7, 8, 9, 10}
	if len(applied) != len(want) {
		t.Fatalf("applied=%v want=%v", applied, want)
	}
	for i := range want {
		if applied[i] != want[i] {
			t.Fatalf("applied=%v want=%v", applied, want)
		}
	}
	if stream.LastSequence() != 10 {
		t.Fatalf("lastSequence=%d want 10", stream.LastSequence())
	}
}
