package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func executionFixture(t *testing.T, source string, cfg events.HubConfig, secrets ...string) (*Runs, *Executions, RunRequest) {
	t.Helper()
	return executionFixtureWith(t, source, cfg, func(db *storage.Store) *Management { return New(db, secrets...) })
}

func executionFixtureWith(t *testing.T, source string, cfg events.HubConfig, newManagement func(*storage.Store) *Management) (*Runs, *Executions, RunRequest) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "exec.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })
	m := newManagement(db)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })

	hub := events.NewHub(cfg)
	execs := NewExecutions(m, store, hub)
	t.Cleanup(func() { ShutdownExecutions(execs) })

	r := NewRuns(m, store, func(context.Context, Review, RunPreview, bool) bool { return true })
	AttachExecutionHub(r, execs)
	t.Cleanup(func() { ShutdownRuns(r) })

	p, err := m.SaveProject(ctx, storage.Project{Name: "MonitorTest", Root: t.TempDir()})
	check(t, err)
	check(t, m.SelectProject(ctx, p.ID))
	w, err := m.ImportWorkflow(ctx, source)
	check(t, err)
	v, err := m.ReviewWorkflow(ctx, p.ID, w.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, p.ID, w.ID, w.VersionID, v.Digest))
	req := RunRequest{
		ProjectID:  p.ID,
		WorkflowID: w.ID,
		VersionID:  w.VersionID,
		Digest:     v.Digest,
		Inputs:     map[string]string{"task": "run-check"},
	}
	return r, execs, req
}

func TestExecutionSlowConsumerDoesNotStallAndRecoversFullHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	const secret = "VELA_SYNTHETIC_SECRET_42"
	t.Setenv("VELA_TEST_SECRET", secret)
	source := `version: 1
name: SlowConsumerFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: flood
    type: command
    executable: /bin/sh
    args: ["-c", "i=1; while [ $i -le 120 ]; do echo \"out-$i $VELA_TEST_SECRET\"; echo \"err-$i\" >&2; i=$((i+1)); done"]
  - id: step2
    type: command
    executable: /usr/bin/true
  - id: step3
    type: command
    executable: /usr/bin/true
  - id: step4
    type: command
    executable: /usr/bin/true
`
	r, execs, req := executionFixture(t, source, events.HubConfig{
		FlushInterval:    5 * time.Millisecond,
		MaxBatchItems:    4,
		MaxPendingEvents: 3,
		MaxPendingLogs:   6,
		ChannelSize:      1,
	}, secret)

	// Slow consumer subscribes to all runs and does NOT read until the run finishes.
	slowSub := SubscribeAllRuns(execs)
	defer slowSub.Close()

	// Fast consumer drains concurrently.
	fastSub := SubscribeAllRuns(execs)
	defer fastSub.Close()
	var fastMu sync.Mutex
	fastSawTerminal := false
	fastDone := make(chan struct{})
	go func() {
		defer close(fastDone)
		for batch := range fastSub.C() {
			for _, ev := range batch.Events {
				if ev.Terminal {
					fastMu.Lock()
					fastSawTerminal = true
					fastMu.Unlock()
					return
				}
			}
		}
	}()

	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	start := time.Now()
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if res.Status != "running" || res.CleanupUncertain {
		t.Fatalf("unexpected run result: %+v", res)
	}
	if detail := waitRunSettled(t, ctx, r, execs, res.ID); detail.Status != storage.Completed || detail.Uncertain {
		t.Fatalf("unexpected final run detail: %+v", detail)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("run stalled behind slow consumer: %v", time.Since(start))
	}

	select {
	case <-fastDone:
	case <-time.After(3 * time.Second):
		t.Fatal("fast consumer did not receive terminal event")
	}
	fastMu.Lock()
	okFast := fastSawTerminal
	fastMu.Unlock()
	if !okFast {
		t.Fatal("fast consumer missed terminal event")
	}

	// Now slow consumer wakes up after completion and reconciles every durable event.
	stream := events.NewOrderedStream(res.ID, 0)
	replayFn := func(ctx context.Context, after int64) ([]events.RunEvent, bool, error) {
		page, err := execs.ReplayRunEvents(ctx, res.ID, after, 3)
		return page.Events, page.HasMore, err
	}
	var reconciled []events.RunEvent
	sawGap := false
	sawLogDrop := false
	sawTerminal := false

	deadline := time.After(3 * time.Second)
drainSlow:
	for {
		select {
		case batch, ok := <-slowSub.C():
			if !ok {
				break drainSlow
			}
			if batch.RunID != res.ID {
				continue
			}
			if batch.Gap {
				sawGap = true
			}
			if batch.LogsDropped > 0 {
				sawLogDrop = true
			}
			for _, ev := range batch.Events {
				if ev.Terminal {
					sawTerminal = true
				}
			}
			applied, _, err := stream.ApplyBatch(ctx, batch, replayFn)
			check(t, err)
			reconciled = append(reconciled, applied...)
			if sawTerminal {
				break drainSlow
			}
		case <-deadline:
			t.Fatalf("slow consumer timed out waiting for terminal event (reconciled=%d gap=%v logDrop=%v)", len(reconciled), sawGap, sawLogDrop)
		}
	}
	if !sawTerminal {
		t.Fatal("slow consumer lost terminal event")
	}
	if !sawGap {
		t.Fatal("expected slow consumer to observe durable event gap")
	}
	if !sawLogDrop {
		t.Fatal("expected slow consumer to observe dropped live log chunks")
	}

	// Verify reconciled durable events agree 100% with SQLite in exact monotonic order.
	persisted, err := r.m.db.EventsAfter(ctx, res.ID, 0)
	check(t, err)
	if len(reconciled) != len(persisted) {
		t.Fatalf("reconciled=%d persisted=%d", len(reconciled), len(persisted))
	}
	for i := range persisted {
		if reconciled[i].Sequence != persisted[i].Sequence || reconciled[i].Status != string(persisted[i].Status) {
			t.Fatalf("event %d mismatch: got=%+v want=%+v", i, reconciled[i], persisted[i])
		}
	}

	// Verify bounded log catch-up via ReadAttemptLogs and secret redaction.
	snap, err := execs.GetRunSnapshot(ctx, res.ID)
	check(t, err)
	if snap.Status != storage.Completed || snap.LastSequence != persisted[len(persisted)-1].Sequence {
		t.Fatalf("snapshot mismatch: %+v", snap)
	}
	floodAttemptID := snap.Steps[0].Attempts[0].ID

	var allLogs []artifacts.LogEntry
	cursor := int64(0)
	for {
		page, err := execs.ReadAttemptLogs(ctx, LogReadRequest{
			RunID:     res.ID,
			StepID:    "flood",
			AttemptID: floodAttemptID,
			Cursor:    cursor,
			Limit:     50,
		})
		check(t, err)
		allLogs = append(allLogs, page.Entries...)
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	if len(allLogs) != 240 {
		t.Fatalf("expected 240 stdout+stderr lines, got %d", len(allLogs))
	}
	stdoutCount, stderrCount := 0, 0
	for _, entry := range allLogs {
		if strings.Contains(entry.Text, secret) {
			t.Fatalf("secret leaked in log entry %d: %q", entry.Seq, entry.Text)
		}
		switch entry.Stream {
		case "stdout":
			stdoutCount++
			if !strings.Contains(entry.Text, "[REDACTED]") {
				t.Fatalf("expected redaction marker in stdout line: %q", entry.Text)
			}
		case "stderr":
			stderrCount++
		}
	}
	if stdoutCount != 120 || stderrCount != 120 {
		t.Fatalf("stdout=%d stderr=%d want 120/120", stdoutCount, stderrCount)
	}

	// Verify backward tail pagination matches forward pagination identically.
	tailPage, err := execs.ReadAttemptLogs(ctx, LogReadRequest{
		RunID:     res.ID,
		StepID:    "flood",
		AttemptID: floodAttemptID,
		Cursor:    -1,
		Limit:     25,
		Backward:  true,
	})
	check(t, err)
	if len(tailPage.Entries) != 25 || !tailPage.HasOlder || tailPage.HasMore {
		t.Fatalf("unexpected tail page: len=%d older=%v more=%v", len(tailPage.Entries), tailPage.HasOlder, tailPage.HasMore)
	}
	if !slices.Equal(tailPage.Entries, allLogs[len(allLogs)-25:]) {
		t.Fatal("tail page does not match final 25 forward entries")
	}
}

func TestExecutionReconnectDuringActiveWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "reconnect.db"))
	check(t, err)
	defer db.Close()
	m := New(db)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	defer store.Close()

	hub := events.NewHub(events.HubConfig{
		FlushInterval:    5 * time.Millisecond,
		MaxBatchItems:    4,
		MaxPendingEvents: 16,
		MaxPendingLogs:   32,
		ChannelSize:      4,
	})
	execs := NewExecutions(m, store, hub)
	defer ShutdownExecutions(execs)

	// Build a 12-step workflow so we can drive real concurrent SQLite writes and disk log writes.
	const numSteps = 12
	steps := make([]workflow.Step, numSteps)
	for i := range numSteps {
		steps[i] = workflow.Step{
			ID:         fmt.Sprintf("step-%02d", i+1),
			Type:       workflow.Command,
			Executable: "/usr/bin/true",
		}
	}
	ver := storage.WorkflowVersion{
		ID:         "ver-reconnect",
		WorkflowID: "wf-reconnect",
		Definition: workflow.Definition{Version: 1, Name: "Reconnect Flow", Steps: steps},
	}
	check(t, db.SaveWorkflowVersion(ctx, ver))
	const runID = "run-reconnect"
	check(t, func() error {
		_, err := db.CreateRunSnapshot(ctx, runID, ver.ID, t.TempDir(), nil)
		return err
	}())
	_, err = db.StartRun(ctx, runID)
	check(t, err)

	// Prepare step-01 attempt and open its disk log writer BEFORE starting concurrent writes.
	k1 := executor.AttemptKey{RunID: runID, StepID: "step-01", AttemptID: "att-01"}
	check(t, db.BeginAttempt(ctx, k1))
	logWriter, err := store.OpenLogWriter(k1, artifacts.LogWriterOptions{
		OnEntry: func(entry artifacts.LogEntry) {
			hub.PublishLog(events.LogChunk{
				RunID:     k1.RunID,
				StepID:    k1.StepID,
				AttemptID: k1.AttemptID,
				Seq:       entry.Seq,
				Timestamp: entry.Timestamp,
				Stream:    entry.Stream,
				Text:      entry.Text,
				Offset:    entry.Offset,
				EndOffset: entry.EndOffset,
			})
		},
	})
	check(t, err)

	const totalLogLines = 150
	writerReady := make(chan struct{})
	writerErr := make(chan error, 1)

	// Concurrent writer: streams logs to disk + hub while advancing SQLite transitions across all 12 steps.
	go func() {
		defer close(writerErr)
		for i := 1; i <= totalLogLines; i++ {
			if i == 20 {
				close(writerReady)
			}
			// Write in split chunks to exercise partial-line buffering during concurrent reads.
			if err := logWriter.WriteChunk("stdout", []byte(fmt.Sprintf("chunk-%03d-", i))); err != nil {
				writerErr <- err
				return
			}
			if err := logWriter.WriteChunk("stdout", []byte("done\n")); err != nil {
				writerErr <- err
				return
			}
			if i%15 == 0 {
				time.Sleep(2 * time.Millisecond)
			}
		}
		if err := logWriter.Close(); err != nil {
			writerErr <- err
			return
		}
		if err := db.FinishAttempt(ctx, k1, storage.Completed, nil, nil); err != nil {
			writerErr <- err
			return
		}
		for i := 2; i <= numSteps; i++ {
			key := executor.AttemptKey{
				RunID:     runID,
				StepID:    fmt.Sprintf("step-%02d", i),
				AttemptID: fmt.Sprintf("att-%02d", i),
			}
			if err := db.BeginAttempt(ctx, key); err != nil {
				writerErr <- err
				return
			}
			time.Sleep(2 * time.Millisecond)
			if err := db.FinishAttempt(ctx, key, storage.Completed, nil, nil); err != nil {
				writerErr <- err
				return
			}
		}
	}()

	// Wait until writes are actively in flight.
	<-writerReady

	// Launch 5 clients that reconnect at staggered points DURING active writes.
	const clients = 5
	type clientResult struct {
		snapshotSeq int64
		appliedSeqs []int64
		finalSeq    int64
		logSeqs     []int64
		err         error
	}
	results := make([]clientResult, clients)
	var wg sync.WaitGroup

	for c := range clients {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			time.Sleep(time.Duration(idx*6) * time.Millisecond)

			snap, missed, sub, err := ReconnectRun(ctx, execs, runID)
			if err != nil {
				results[idx].err = err
				return
			}
			defer sub.Close()

			stream := events.NewOrderedStream(runID, snap.LastSequence)
			appliedInitial, err := stream.ApplyReplay(missed)
			if err != nil {
				results[idx].err = err
				return
			}
			var appliedSeqs []int64
			for _, ev := range appliedInitial {
				appliedSeqs = append(appliedSeqs, ev.Sequence)
			}

			// Initial bounded log read mid-write.
			seenLogs := make(map[int64]bool)
			logCursor := int64(0)
			catchupLogs := func() error {
				for {
					page, err := execs.ReadAttemptLogs(ctx, LogReadRequest{
						RunID:     k1.RunID,
						StepID:    k1.StepID,
						AttemptID: k1.AttemptID,
						Cursor:    logCursor,
						Limit:     40,
					})
					if err != nil {
						return err
					}
					for _, e := range page.Entries {
						seenLogs[e.Seq] = true
					}
					logCursor = page.NextCursor
					if !page.HasMore {
						break
					}
				}
				return nil
			}
			if err := catchupLogs(); err != nil {
				results[idx].err = err
				return
			}

			terminalReached := snap.Status == storage.Completed
			for _, ev := range appliedInitial {
				if ev.Terminal {
					terminalReached = true
				}
			}

			replayFn := func(ctx context.Context, after int64) ([]events.RunEvent, bool, error) {
				page, err := execs.ReplayRunEvents(ctx, runID, after, 5)
				return page.Events, page.HasMore, err
			}

			for !terminalReached {
				select {
				case batch, ok := <-sub.C():
					if !ok {
						results[idx].err = errors.New("subscription closed before terminal event")
						return
					}
					got, logsDropped, err := stream.ApplyBatch(ctx, batch, replayFn)
					if err != nil {
						results[idx].err = err
						return
					}
					for _, ev := range got {
						appliedSeqs = append(appliedSeqs, ev.Sequence)
						if ev.Terminal {
							terminalReached = true
						}
					}
					for _, chunk := range batch.Logs {
						if chunk.AttemptID == k1.AttemptID {
							seenLogs[chunk.Seq] = true
							if chunk.EndOffset > logCursor {
								logCursor = chunk.EndOffset
							}
						}
					}
					if logsDropped {
						if err := catchupLogs(); err != nil {
							results[idx].err = err
							return
						}
					}
				case <-ctx.Done():
					results[idx].err = ctx.Err()
					return
				}
			}

			// Final disk catch-up to cover any trailing lines written before step-01 finished.
			logCursor = 0
			if err := catchupLogs(); err != nil {
				results[idx].err = err
				return
			}
			logSeqs := make([]int64, 0, len(seenLogs))
			for seq := range seenLogs {
				logSeqs = append(logSeqs, seq)
			}
			slices.Sort(logSeqs)

			results[idx] = clientResult{
				snapshotSeq: snap.LastSequence,
				appliedSeqs: appliedSeqs,
				finalSeq:    stream.LastSequence(),
				logSeqs:     logSeqs,
			}
		}(c)
	}

	if err := <-writerErr; err != nil {
		t.Fatalf("writer failed: %v", err)
	}
	wg.Wait()

	finalSnap, err := execs.GetRunSnapshot(ctx, runID)
	check(t, err)
	if finalSnap.Status != storage.Completed {
		t.Fatalf("final status=%s want completed", finalSnap.Status)
	}
	persisted, err := db.EventsAfter(ctx, runID, 0)
	check(t, err)
	finalSeq := persisted[len(persisted)-1].Sequence

	for idx, res := range results {
		if res.err != nil {
			t.Fatalf("reconnecting client %d failed: %v", idx, res.err)
		}
		if res.finalSeq != finalSeq {
			t.Fatalf("client %d finalSeq=%d want %d (snapshotSeq=%d)", idx, res.finalSeq, finalSeq, res.snapshotSeq)
		}
		// Every sequence from snapshotSeq+1..finalSeq must appear exactly once, in strict order.
		wantCount := int(finalSeq - res.snapshotSeq)
		if len(res.appliedSeqs) != wantCount {
			t.Fatalf("client %d applied=%v want %d contiguous events after %d", idx, res.appliedSeqs, wantCount, res.snapshotSeq)
		}
		for i, seq := range res.appliedSeqs {
			want := res.snapshotSeq + int64(i) + 1
			if seq != want {
				t.Fatalf("client %d seq[%d]=%d want %d", idx, i, seq, want)
			}
		}
		if len(res.logSeqs) != totalLogLines || res.logSeqs[0] != 1 || res.logSeqs[len(res.logSeqs)-1] != totalLogLines {
			t.Fatalf("client %d incomplete logs: len=%d", idx, len(res.logSeqs))
		}
	}
}

func TestExecutionsServiceHistoryAndGuards(t *testing.T) {
	ctx := t.Context()
	r, execs, req := executionFixture(t, markWorkflow, events.HubConfig{})
	p, err := r.PreviewRun(ctx, req)
	check(t, err)
	res, err := r.StartRun(ctx, p.Token)
	check(t, err)
	if detail := waitRunSettled(t, ctx, r, execs, res.ID); detail.Status != storage.Completed {
		t.Fatalf("expected completed run, got %+v", detail)
	}

	page, err := execs.ListRuns(ctx, storage.HistoryFilter{
		ProjectID: req.ProjectID,
		Statuses:  []storage.Status{storage.Completed},
		Limit:     10,
	})
	check(t, err)
	if len(page.Items) != 1 || page.Items[0].RunID != res.ID || page.HasMore {
		t.Fatalf("unexpected history page: %+v", page)
	}

	// Reject unknown attempt log reads and malformed cursors without leaking paths.
	if _, err := execs.ReadAttemptLogs(ctx, LogReadRequest{
		RunID: res.ID, StepID: "mark", AttemptID: "nonexistent",
	}); !errors.Is(err, errStore) {
		t.Fatalf("expected errStore for unknown attempt, got %v", err)
	}
	if _, err := execs.ListRuns(ctx, storage.HistoryFilter{Cursor: "corrupt"}); !errors.Is(err, errInvalid) {
		t.Fatalf("expected errInvalid for corrupt cursor, got %v", err)
	}
	if _, err := execs.ReplayRunEvents(ctx, res.ID, -1, 10); !errors.Is(err, errInvalid) {
		t.Fatalf("expected errInvalid for negative sequence, got %v", err)
	}
}

type fakeClaudeTransport struct {
	lines []string
}

func (f fakeClaudeTransport) Probe(_ context.Context, _ ...string) (string, []byte, error) {
	return "/tools/claude", []byte("2.1.346 (Claude Code)\n"), nil
}

func (f fakeClaudeTransport) Run(_ context.Context, _ claude.Request, consume func([]byte) bool) (*int, process.StderrSummary, error) {
	for _, line := range f.lines {
		if !consume([]byte(line)) {
			break
		}
	}
	code := 0
	return &code, process.StderrSummary{}, nil
}

func TestClaudeDeltasFollowedByFullBlockPersistWholeLinesOnceAndRedactSplitSecret(t *testing.T) {
	ctx := t.Context()
	const secret = "VELA_CLAUDE_SPLIT_SECRET_77"
	dir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dir, "claude-logs.db"))
	check(t, err)
	defer db.Close()
	m := New(db, secret)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	defer store.Close()

	execs := NewExecutions(m, store, nil)
	defer ShutdownExecutions(execs)

	def := workflow.Definition{
		Version: 1,
		Name:    "Claude Stream",
		Steps: []workflow.Step{
			{ID: "plan", Type: workflow.Agent, Agent: "claude", Prompt: "write plan"},
		},
	}
	ver := storage.WorkflowVersion{ID: "v-claude", WorkflowID: "wf-claude", Definition: def}
	check(t, db.SaveWorkflowVersion(ctx, ver))
	const runID = "run-claude-deltas"
	_, err = db.CreateRunSnapshot(ctx, runID, ver.ID, t.TempDir(), nil)
	check(t, err)

	// Feed streaming text deltas (including a secret split across two deltas)
	// followed by the full assistant text block and final result.
	transport := fakeClaudeTransport{lines: []string{
		`{"type":"system","subtype":"init","session_id":"s1","tools":[],"mcp_servers":[],"skills":[]}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Line 1 token=VELA_CLAUDE_"}}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"SPLIT_SECRET_77 ok\nLine "}}}`,
		`{"type":"stream_event","session_id":"s1","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"2 final"}}}`,
		`{"type":"assistant","session_id":"s1","message":{"content":[{"type":"text","text":"Line 1 token=VELA_CLAUDE_SPLIT_SECRET_77 ok\nLine 2 final"}]}}`,
		`{"type":"result","session_id":"s1","subtype":"success","is_error":false,"stop_reason":"end_turn","result":"done"}`,
	}}

	var liveEntries []artifacts.LogEntry
	sched := &engine.Scheduler{
		Snapshots:  db,
		Artifacts:  store,
		LogSecrets: []string{secret},
		OnLog: func(_ executor.AttemptKey, entry artifacts.LogEntry) {
			liveEntries = append(liveEntries, entry)
		},
		Adapter: func(_, _ string) executor.Adapter {
			return claude.Adapter{Transport: transport}
		},
	}
	out, err := sched.Run(ctx, runID)
	check(t, err)
	if out.Status != engine.Completed || len(out.Steps[0].Attempts) != 1 {
		t.Fatalf("unexpected execution outcome: %+v", out)
	}
	attemptID := out.Steps[0].Attempts[0].ID

	page, err := execs.ReadAttemptLogs(ctx, LogReadRequest{
		RunID:     runID,
		StepID:    "plan",
		AttemptID: attemptID,
		Limit:     50,
	})
	check(t, err)

	want := []string{
		"Line 1 token=[REDACTED] ok",
		"Line 2 final",
	}
	got := make([]string, len(page.Entries))
	for i, entry := range page.Entries {
		if strings.Contains(entry.Text, secret) {
			t.Fatalf("split secret leaked in persisted log %d: %q", i, entry.Text)
		}
		got[i] = entry.Text
	}
	if !slices.Equal(got, want) {
		t.Fatalf("persisted lines = %q, want %q", got, want)
	}
	if len(liveEntries) != len(want) {
		t.Fatalf("live log entries = %d, want %d (%+v)", len(liveEntries), len(want), liveEntries)
	}
	for i, entry := range liveEntries {
		if entry.Text != want[i] || strings.Contains(entry.Text, secret) {
			t.Fatalf("live log entry %d = %q, want %q", i, entry.Text, want[i])
		}
	}
}
