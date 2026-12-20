//go:build darwin

package perf_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

type stats struct {
	Samples int
	Min     time.Duration
	Median  time.Duration
	P95     time.Duration
	Max     time.Duration
}

func summarize(samples []time.Duration) stats {
	if len(samples) == 0 {
		return stats{}
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	n := len(sorted)
	var median time.Duration
	if n%2 == 0 {
		median = (sorted[n/2-1] + sorted[n/2]) / 2
	} else {
		median = sorted[n/2]
	}
	p95Idx := int(math.Ceil(0.95*float64(n))) - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	if p95Idx >= n {
		p95Idx = n - 1
	}
	return stats{
		Samples: n,
		Min:     sorted[0],
		Median:  median,
		P95:     sorted[p95Idx],
		Max:     sorted[n-1],
	}
}

func fmtMS(d time.Duration) string {
	return fmt.Sprintf("%.3f ms", float64(d)/float64(time.Millisecond))
}

func logStats(t *testing.T, name string, st stats, extra string) {
	t.Helper()
	line := fmt.Sprintf("PERF %-34s samples=%-4d min=%-10s median=%-10s p95=%-10s max=%-10s",
		name, st.Samples, fmtMS(st.Min), fmtMS(st.Median), fmtMS(st.P95), fmtMS(st.Max))
	if extra != "" {
		line += " " + extra
	}
	t.Log(line)
}

func requirePerf(t *testing.T) {
	t.Helper()
	if os.Getenv("VELA_PERF") != "1" {
		t.Skip("set VELA_PERF=1 to run M7.2 headless performance measurements")
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestM72LogReceivedToPublishLatency(t *testing.T) {
	requirePerf(t)

	const (
		steadySamples = 200
		burstLines    = 10_000
	)
	secrets := []string{"sk-perf-synthetic-alpha-0001", "ghp_perf_synthetic_beta_0002"}

	// 1. Steady streaming: paced single-line writes through LogWriter -> Hub (default 25ms flush) -> Subscription.
	t.Run("steady_stream", func(t *testing.T) {
		store, err := artifacts.Open(t.TempDir(), 1<<20)
		check(t, err)
		defer store.Close()

		hub := events.NewHub(events.HubConfig{}) // production defaults: 25ms flush, 64 items
		defer hub.Close()

		key := executor.AttemptKey{RunID: "perf-log-steady", StepID: "build", AttemptID: "att-1"}
		sub := hub.Subscribe(key.RunID)
		defer sub.Close()

		writer, err := store.OpenLogWriter(key, artifacts.LogWriterOptions{
			Secrets: secrets,
			OnEntry: func(entry artifacts.LogEntry) {
				hub.PublishLog(events.LogChunk{
					RunID:     key.RunID,
					StepID:    key.StepID,
					AttemptID: key.AttemptID,
					Seq:       entry.Seq,
					Timestamp: entry.Timestamp,
					Stream:    entry.Stream,
					Text:      entry.Text,
					Offset:    entry.Offset,
					EndOffset: entry.EndOffset,
					Truncated: entry.Truncated,
				})
			},
		})
		check(t, err)
		defer writer.Close()

		var mu sync.Mutex
		sentAt := make(map[int64]time.Time, steadySamples)
		latencies := make([]time.Duration, 0, steadySamples)
		dropped := 0
		done := make(chan struct{})

		go func() {
			defer close(done)
			received := 0
			for batch := range sub.C() {
				now := time.Now()
				dropped += batch.LogsDropped
				mu.Lock()
				for _, chunk := range batch.Logs {
					if t0, ok := sentAt[chunk.Seq]; ok {
						latencies = append(latencies, now.Sub(t0))
						received++
					}
				}
				mu.Unlock()
				if received >= steadySamples {
					return
				}
			}
		}()

		padding := strings.Repeat("x", 72)
		for i := 1; i <= steadySamples; i++ {
			stream := "stdout"
			if i%10 == 0 {
				stream = "stderr"
			}
			line := fmt.Sprintf("steady line=%05d step=build status=ok payload=%s\n", i, padding)
			mu.Lock()
			sentAt[int64(i)] = time.Now()
			mu.Unlock()
			check(t, writer.WriteChunk(stream, []byte(line)))
			time.Sleep(10 * time.Millisecond)
		}

		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for steady log chunks: received=%d/%d", len(latencies), steadySamples)
		}
		if dropped != 0 {
			t.Fatalf("unexpected dropped chunks in steady stream: %d", dropped)
		}
		logStats(t, "log_received_to_publish_steady", summarize(latencies), fmt.Sprintf("line_bytes=%d dropped=%d flush=25ms", len(padding)+47, dropped))
	})

	// 2. Burst streaming: 10,000 lines written back-to-back into LogWriter -> Hub -> Subscription.
	t.Run("burst_10k_lines", func(t *testing.T) {
		store, err := artifacts.Open(t.TempDir(), 1<<20)
		check(t, err)
		defer store.Close()

		hub := events.NewHub(events.HubConfig{})
		defer hub.Close()

		key := executor.AttemptKey{RunID: "perf-log-burst", StepID: "build", AttemptID: "att-1"}
		sub := hub.Subscribe(key.RunID)
		defer sub.Close()

		var mu sync.Mutex
		sentAt := make([]time.Time, burstLines+1)
		writer, err := store.OpenLogWriter(key, artifacts.LogWriterOptions{
			Secrets: secrets,
			OnEntry: func(entry artifacts.LogEntry) {
				hub.PublishLog(events.LogChunk{
					RunID:     key.RunID,
					StepID:    key.StepID,
					AttemptID: key.AttemptID,
					Seq:       entry.Seq,
					Timestamp: entry.Timestamp,
					Stream:    entry.Stream,
					Text:      entry.Text,
					Offset:    entry.Offset,
					EndOffset: entry.EndOffset,
					Truncated: entry.Truncated,
				})
			},
		})
		check(t, err)
		defer writer.Close()

		var batchLatencies []time.Duration
		received := 0
		dropped := 0
		done := make(chan struct{})
		go func() {
			defer close(done)
			for batch := range sub.C() {
				now := time.Now()
				dropped += batch.LogsDropped
				if len(batch.Logs) > 0 {
					oldestSeq := batch.Logs[0].Seq
					mu.Lock()
					t0 := sentAt[oldestSeq]
					mu.Unlock()
					if !t0.IsZero() {
						batchLatencies = append(batchLatencies, now.Sub(t0))
					}
					received += len(batch.Logs)
				}
				if received+dropped >= burstLines {
					return
				}
			}
		}()

		padding := strings.Repeat("y", 72)
		start := time.Now()
		for i := 1; i <= burstLines; i++ {
			line := fmt.Sprintf("burst line=%05d step=build status=ok payload=%s\n", i, padding)
			mu.Lock()
			sentAt[i] = time.Now()
			mu.Unlock()
			check(t, writer.WriteChunk("stdout", []byte(line)))
		}
		writeElapsed := time.Since(start)

		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatalf("timed out draining burst stream: received=%d dropped=%d", received, dropped)
		}
		totalElapsed := time.Since(start)
		logStats(t, "log_received_to_publish_burst", summarize(batchLatencies),
			fmt.Sprintf("lines=%d received=%d dropped=%d write=%s total=%s throughput=%.0f_lines/s",
				burstLines, received, dropped, fmtMS(writeElapsed), fmtMS(totalElapsed), float64(burstLines)/totalElapsed.Seconds()))
	})
}

func TestM72PaginatedHistory10kRuns(t *testing.T) {
	requirePerf(t)

	const (
		totalRuns       = 10_000
		pendingGateRuns = 20
		samples         = 50
		warmup          = 5
	)
	ctx := t.Context()
	baseDir := t.TempDir()
	dbPath := filepath.Join(baseDir, "history10k.db")

	store, err := storage.Open(ctx, dbPath)
	check(t, err)

	wsA, wsB := filepath.Join(baseDir, "ws-a"), filepath.Join(baseDir, "ws-b")
	check(t, os.MkdirAll(wsA, 0700))
	check(t, os.MkdirAll(wsB, 0700))
	projA, err := store.PutProject(ctx, storage.Project{Name: "Alpha Project", Root: wsA, WorkingDirectory: "."})
	check(t, err)
	projB, err := store.PutProject(ctx, storage.Project{Name: "Beta Project", Root: wsB, WorkingDirectory: "."})
	check(t, err)

	defA := workflow.Definition{
		Version: 1,
		Name:    "Deploy Pipeline",
		Steps: []workflow.Step{
			{ID: "build", Type: workflow.Command, Executable: "/usr/bin/true"},
			{ID: "approve", Type: workflow.Approval, Action: "ship", Target: "release"},
			{ID: "release", Type: workflow.Command, Executable: "/usr/bin/true"},
		},
	}
	defB := workflow.Definition{
		Version: 1,
		Name:    "Nightly Audit",
		Steps: []workflow.Step{
			{ID: "scan", Type: workflow.Command, Executable: "/usr/bin/true"},
		},
	}
	verA := storage.WorkflowVersion{ID: "ver-a", WorkflowID: "wf-a", Definition: defA}
	verB := storage.WorkflowVersion{ID: "ver-b", WorkflowID: "wf-b", Definition: defB}
	check(t, store.SaveWorkflowVersion(ctx, verA))
	check(t, store.SaveWorkflowVersion(ctx, verB))

	// Create 1 template run per workflow via storage APIs to capture exact serialized frozen_json/outputs.
	_, err = store.CreateRunSnapshot(ctx, "run-00001", verA.ID, wsA, nil)
	check(t, err)
	_, err = store.StartRun(ctx, "run-00001")
	check(t, err)
	kA := executor.AttemptKey{RunID: "run-00001", StepID: "build", AttemptID: "att-00001"}
	check(t, store.BeginAttempt(ctx, kA))
	check(t, store.FinishAttempt(ctx, kA, storage.Completed, nil, nil))

	_, err = store.CreateRunSnapshot(ctx, "run-00002", verB.ID, wsB, nil)
	check(t, err)
	_, err = store.StartRun(ctx, "run-00002")
	check(t, err)
	kB := executor.AttemptKey{RunID: "run-00002", StepID: "scan", AttemptID: "att-00002"}
	check(t, store.BeginAttempt(ctx, kB))
	check(t, store.FinishAttempt(ctx, kB, storage.Completed, nil, nil))

	check(t, store.Close())

	// Bulk-seed remaining runs in one SQLite transaction with foreign keys enabled.
	seedStart := time.Now()
	rawDB, err := sql.Open("sqlite", dbPath)
	check(t, err)
	_, err = rawDB.ExecContext(ctx, "PRAGMA foreign_keys = ON")
	check(t, err)

	var frozenA, frozenB []byte
	var outputsEmpty []byte
	var wsHash []byte
	check(t, rawDB.QueryRowContext(ctx, "SELECT frozen_json FROM run_snapshots WHERE run_id='run-00001'").Scan(&frozenA))
	check(t, rawDB.QueryRowContext(ctx, "SELECT frozen_json FROM run_snapshots WHERE run_id='run-00002'").Scan(&frozenB))
	check(t, rawDB.QueryRowContext(ctx, "SELECT outputs FROM step_runs WHERE run_id='run-00001' AND step_id='build'").Scan(&outputsEmpty))
	check(t, rawDB.QueryRowContext(ctx, "SELECT workspace_hash FROM workflow_runs WHERE run_id='run-00001'").Scan(&wsHash))

	tx, err := rawDB.BeginTx(ctx, nil)
	check(t, err)
	_, err = tx.ExecContext(ctx, "UPDATE run_snapshots SET project_id=? WHERE run_id='run-00001'", projA.ID)
	check(t, err)
	_, err = tx.ExecContext(ctx, "UPDATE run_snapshots SET project_id=? WHERE run_id='run-00002'", projB.ID)
	check(t, err)

	stmtSnap, err := tx.PrepareContext(ctx, `INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json,project_id) VALUES(?,?,?,?)`)
	check(t, err)
	stmtRun, err := tx.PrepareContext(ctx, `INSERT INTO workflow_runs(run_id,status,next_step,last_sequence,session,workspace_hash) VALUES(?,?,?,3,'seed',?)`)
	check(t, err)
	stmtStep, err := tx.PrepareContext(ctx, `INSERT INTO step_runs(run_id,step_id,position,kind,disabled,outputs,status) VALUES(?,?,?,?,0,?,?)`)
	check(t, err)
	stmtAtt, err := tx.PrepareContext(ctx, `INSERT INTO step_attempts(run_id,step_id,attempt_id,status,reason,uncertain) VALUES(?,?,?,?,?,0)`)
	check(t, err)
	stmtEv, err := tx.PrepareContext(ctx, `INSERT INTO run_events(run_id,sequence,step_id,attempt_id,status,recorded_at) VALUES(?,?,?,?,?,?)`)
	check(t, err)

	bulkLimit := totalRuns - pendingGateRuns
	baseTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 3; i <= bulkLimit; i++ {
		runID := fmt.Sprintf("run-%05d", i)
		tsStart := baseTime.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z")
		tsEnd := baseTime.Add(time.Duration(i)*time.Second + 12*time.Second).Format("2006-01-02T15:04:05.000Z")

		status := "completed"
		reason := ""
		switch {
		case i%20 == 0:
			status = "paused"
		case i%13 == 0:
			status = "cancelled"
		case i%7 == 0:
			status = "failed"
			reason = "exit status 1"
		}

		isA := i%2 == 1
		if isA {
			_, err = stmtSnap.ExecContext(ctx, runID, verA.ID, frozenA, projA.ID)
			check(t, err)
			nextStep := 3
			step0Status, step1Status, step2Status := "completed", "completed", "completed"
			switch status {
			case "failed":
				nextStep = 0
				step0Status, step1Status, step2Status = "failed", "pending", "pending"
			case "paused":
				nextStep = 1
				step0Status, step1Status, step2Status = "completed", "pending", "pending"
			case "cancelled":
				nextStep = 1
				step0Status, step1Status, step2Status = "completed", "cancelled", "pending"
			}
			_, err = stmtRun.ExecContext(ctx, runID, status, nextStep, wsHash)
			check(t, err)
			_, err = stmtStep.ExecContext(ctx, runID, "build", 0, "command", outputsEmpty, step0Status)
			check(t, err)
			_, err = stmtStep.ExecContext(ctx, runID, "approve", 1, "approval", outputsEmpty, step1Status)
			check(t, err)
			_, err = stmtStep.ExecContext(ctx, runID, "release", 2, "command", outputsEmpty, step2Status)
			check(t, err)
			attID := fmt.Sprintf("att-%05d", i)
			_, err = stmtAtt.ExecContext(ctx, runID, "build", attID, step0Status, reason)
			check(t, err)
			_, err = stmtEv.ExecContext(ctx, runID, 1, nil, nil, "running", tsStart)
			check(t, err)
			_, err = stmtEv.ExecContext(ctx, runID, 2, "build", attID, step0Status, tsEnd)
			check(t, err)
			_, err = stmtEv.ExecContext(ctx, runID, 3, nil, nil, status, tsEnd)
			check(t, err)
		} else {
			_, err = stmtSnap.ExecContext(ctx, runID, verB.ID, frozenB, projB.ID)
			check(t, err)
			nextStep := 1
			step0Status := status
			if status == "paused" {
				nextStep = 0
				step0Status = "pending"
			}
			_, err = stmtRun.ExecContext(ctx, runID, status, nextStep, wsHash)
			check(t, err)
			_, err = stmtStep.ExecContext(ctx, runID, "scan", 0, "command", outputsEmpty, step0Status)
			check(t, err)
			attID := fmt.Sprintf("att-%05d", i)
			if status != "paused" {
				_, err = stmtAtt.ExecContext(ctx, runID, "scan", attID, step0Status, reason)
				check(t, err)
			}
			_, err = stmtEv.ExecContext(ctx, runID, 1, nil, nil, "running", tsStart)
			check(t, err)
			if status != "paused" {
				_, err = stmtEv.ExecContext(ctx, runID, 2, "scan", attID, step0Status, tsEnd)
				check(t, err)
			} else {
				_, err = stmtEv.ExecContext(ctx, runID, 2, nil, nil, "pause_requested", tsEnd)
				check(t, err)
			}
			_, err = stmtEv.ExecContext(ctx, runID, 3, nil, nil, status, tsEnd)
			check(t, err)
		}
	}
	check(t, stmtSnap.Close())
	check(t, stmtRun.Close())
	check(t, stmtStep.Close())
	check(t, stmtAtt.Close())
	check(t, stmtEv.Close())
	check(t, tx.Commit())
	check(t, rawDB.Close())

	// Reopen via storage.Open and create the final 20 awaiting_approval runs with real open gates.
	store, err = storage.Open(ctx, dbPath)
	check(t, err)
	defer store.Close()

	fpA, err := workspace.Capture(ctx, wsA)
	check(t, err)
	for i := bulkLimit + 1; i <= totalRuns; i++ {
		runID := fmt.Sprintf("run-%05d", i)
		_, err = store.CreateRunSnapshot(ctx, runID, verA.ID, wsA, nil)
		check(t, err)
		_, err = store.StartRun(ctx, runID)
		check(t, err)
		k := executor.AttemptKey{RunID: runID, StepID: "build", AttemptID: fmt.Sprintf("att-%05d", i)}
		check(t, store.BeginAttempt(ctx, k))
		check(t, store.FinishAttempt(ctx, k, storage.Completed, nil, nil))
		check(t, store.FinishPending(ctx, runID, "approve", storage.AwaitingApproval))
		cp, err := store.LoadCheckpoint(ctx, runID)
		check(t, err)
		scope := storage.GateScope{
			RunID: runID, StepID: "approve", Action: "ship", Target: "release",
			VersionID: verA.ID, Workspace: fpA,
		}
		_, err = store.CreateGate(ctx, scope, cp.LastSequence, time.Now().Add(time.Hour))
		check(t, err)
	}
	// Tag the 20 approval runs with projA as well.
	rawDB2, err := sql.Open("sqlite", dbPath)
	check(t, err)
	_, err = rawDB2.ExecContext(ctx, "UPDATE run_snapshots SET project_id=? WHERE project_id IS NULL", projA.ID)
	check(t, err)
	var rowCount int
	check(t, rawDB2.QueryRowContext(ctx, "SELECT count(*) FROM workflow_runs").Scan(&rowCount))
	check(t, rawDB2.Close())
	if rowCount != totalRuns {
		t.Fatalf("expected %d seeded runs, got %d", totalRuns, rowCount)
	}

	dbInfo, err := os.Stat(dbPath)
	check(t, err)
	walBytes := int64(0)
	if walInfo, err := os.Stat(dbPath + "-wal"); err == nil {
		walBytes = walInfo.Size()
	}
	t.Logf("PERF fixture_10k_runs                   runs=%d db_bytes=%d wal_bytes=%d seed_time=%s",
		rowCount, dbInfo.Size(), walBytes, fmtMS(time.Since(seedStart)))

	artDir := filepath.Join(baseDir, "artifacts")
	check(t, os.MkdirAll(artDir, 0700))
	artStore, err := artifacts.Open(artDir, 1<<20)
	check(t, err)
	defer artStore.Close()
	mgmt := app.New(store)
	execs := app.NewExecutions(mgmt, artStore, nil)
	defer app.ShutdownExecutions(execs)

	measureList := func(name string, filter storage.HistoryFilter, minItems int) {
		t.Helper()
		for i := 0; i < warmup; i++ {
			_, err := execs.ListRuns(ctx, filter)
			check(t, err)
		}
		durs := make([]time.Duration, 0, samples)
		gotItems := 0
		for i := 0; i < samples; i++ {
			t0 := time.Now()
			page, err := execs.ListRuns(ctx, filter)
			d := time.Since(t0)
			check(t, err)
			if len(page.Items) < minItems {
				t.Fatalf("%s: expected >= %d items, got %d", name, minItems, len(page.Items))
			}
			gotItems = len(page.Items)
			durs = append(durs, d)
		}
		logStats(t, name, summarize(durs), fmt.Sprintf("items=%d", gotItems))
	}

	measureList("history_10k_first_page", storage.HistoryFilter{Limit: 50}, 50)
	measureList("history_10k_proj_and_failed", storage.HistoryFilter{ProjectID: projA.ID, Statuses: []storage.Status{storage.Failed}, Limit: 50}, 50)
	measureList("history_10k_query_exact_id", storage.HistoryFilter{Query: "run-05000", Limit: 50}, 1)
	measureList("history_10k_query_workflow", storage.HistoryFilter{Query: "Deploy Pipeline", Limit: 50}, 50)
	measureList("history_10k_pending_decisions", storage.HistoryFilter{PendingDecisionOnly: true, Limit: 50}, pendingGateRuns)

	// Sequential keyset pagination: 50 pages x 50 items = 2,500 runs deep.
	seen := make(map[string]struct{}, samples*50)
	cursor := ""
	deepDurs := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		t0 := time.Now()
		page, err := execs.ListRuns(ctx, storage.HistoryFilter{Limit: 50, Cursor: cursor})
		d := time.Since(t0)
		check(t, err)
		if len(page.Items) != 50 || !page.HasMore || page.NextCursor == "" {
			t.Fatalf("deep pagination page %d unexpected: len=%d hasMore=%v cursor=%q", i, len(page.Items), page.HasMore, page.NextCursor)
		}
		for _, item := range page.Items {
			if _, dup := seen[item.RunID]; dup {
				t.Fatalf("duplicate run %s at page %d", item.RunID, i)
			}
			seen[item.RunID] = struct{}{}
		}
		deepDurs = append(deepDurs, d)
		cursor = page.NextCursor
	}
	logStats(t, "history_10k_keyset_50_pages_deep", summarize(deepDurs), fmt.Sprintf("unique_runs=%d", len(seen)))
}

func TestM72SnapshotAndLogRead100kLines(t *testing.T) {
	requirePerf(t)

	const (
		totalLines = 100_000
		samples    = 50
		warmup     = 5
	)
	ctx := t.Context()
	baseDir := t.TempDir()
	dbPath := filepath.Join(baseDir, "logs100k.db")

	store, err := storage.Open(ctx, dbPath)
	check(t, err)
	defer store.Close()

	artDir := filepath.Join(baseDir, "artifacts")
	check(t, os.MkdirAll(artDir, 0700))
	artStore, err := artifacts.Open(artDir, 1<<20)
	check(t, err)
	defer artStore.Close()

	ws := filepath.Join(baseDir, "ws")
	check(t, os.MkdirAll(ws, 0700))
	proj, err := store.PutProject(ctx, storage.Project{Name: "Perf Project", Root: ws, WorkingDirectory: "."})
	check(t, err)

	def := workflow.Definition{
		Version: 1,
		Name:    "Large Log Workflow",
		Steps: []workflow.Step{
			{
				ID:         "plan",
				Type:       workflow.Command,
				Executable: "/usr/bin/true",
				Outputs: map[string]workflow.Output{
					"plan": {Source: workflow.Stdout, Filename: "plan.md", Required: true},
				},
			},
			{
				ID:         "build",
				Type:       workflow.Command,
				Executable: "/usr/bin/true",
				Outputs: map[string]workflow.Output{
					"summary": {Source: workflow.Stdout, Filename: "build.txt", Required: true},
				},
			},
			{
				ID:         "verify",
				Type:       workflow.Command,
				Executable: "/usr/bin/true",
				Outputs: map[string]workflow.Output{
					"report": {Source: workflow.Stdout, Filename: "verify.txt", Required: true},
				},
			},
		},
	}
	ver := storage.WorkflowVersion{ID: "ver-log", WorkflowID: "wf-log", Definition: def}
	check(t, store.SaveWorkflowVersion(ctx, ver))

	runID := "run-100k-logs"
	_, err = store.CreateRunSnapshot(ctx, runID, ver.ID, ws, nil)
	check(t, err)
	_, err = store.StartRun(ctx, runID)
	check(t, err)

	publishArtifact := func(key executor.AttemptKey, name, filename, content string) []artifacts.Metadata {
		t.Helper()
		cap, err := artStore.Begin(executor.Attempt{Key: key, Workspace: ws}, map[string]workflow.Output{
			name: {Source: workflow.Stdout, Filename: filename, Required: true},
		})
		check(t, err)
		defer cap.Close()
		meta, err := cap.Publish(artifacts.Input{Stdout: artifacts.Text{Value: content}})
		check(t, err)
		return meta
	}

	kPlan := executor.AttemptKey{RunID: runID, StepID: "plan", AttemptID: "att-plan-1"}
	check(t, store.BeginAttempt(ctx, kPlan))
	planMeta := publishArtifact(kPlan, "plan", "plan.md", strings.Repeat("Plan details\n", 100))
	check(t, store.FinishAttempt(ctx, kPlan, storage.Completed, nil, planMeta))

	kBuild := executor.AttemptKey{RunID: runID, StepID: "build", AttemptID: "att-build-1"}
	check(t, store.BeginAttempt(ctx, kBuild))

	// Write 100,000 realistic log lines (~120 bytes/line) using production LogWriter.
	writeStart := time.Now()
	var midOffset int64
	writer, err := artStore.OpenLogWriter(kBuild, artifacts.LogWriterOptions{
		Secrets: []string{"sk-perf-secret-1", "ghp_perf_secret_2"},
		OnEntry: func(entry artifacts.LogEntry) {
			if entry.Seq == 50_000 {
				midOffset = entry.Offset
			}
		},
	})
	check(t, err)
	padding := strings.Repeat("a", 64)
	var batch strings.Builder
	batch.Grow(64 * 1024)
	for i := 1; i <= totalLines; i++ {
		tag := "info"
		stream := "stdout"
		if i%25 == 0 {
			stream = "stderr"
			tag = "warn"
		}
		if i == 50_000 {
			tag = "needle-50000"
		} else if i == 99_500 {
			tag = "needle-99500"
		}
		fmt.Fprintf(&batch, "line=%06d level=%s component=compiler payload=%s\n", i, tag, padding)
		if i%256 == 0 || i == totalLines || stream == "stderr" {
			check(t, writer.WriteChunk(stream, []byte(batch.String())))
			batch.Reset()
		}
	}
	check(t, writer.Close())
	writeDur := time.Since(writeStart)

	buildMeta := publishArtifact(kBuild, "summary", "build.txt", "Build completed across 100k log lines\n")
	check(t, store.FinishAttempt(ctx, kBuild, storage.Completed, nil, buildMeta))

	kVerify := executor.AttemptKey{RunID: runID, StepID: "verify", AttemptID: "att-verify-1"}
	check(t, store.BeginAttempt(ctx, kVerify))
	verifyMeta := publishArtifact(kVerify, "report", "verify.txt", "All checks passed\n")
	check(t, store.FinishAttempt(ctx, kVerify, storage.Completed, nil, verifyMeta))

	// Tag project ID on run snapshot.
	rawDB, err := sql.Open("sqlite", dbPath)
	check(t, err)
	_, err = rawDB.ExecContext(ctx, "UPDATE run_snapshots SET project_id=? WHERE run_id=?", proj.ID, runID)
	check(t, err)
	check(t, rawDB.Close())

	// Locate events.jsonl file size on disk.
	idHash := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	logFilePath := filepath.Join(artDir, "runs", idHash(kBuild.RunID), "steps", idHash(kBuild.StepID), idHash(kBuild.AttemptID), "events.jsonl")
	logInfo, err := os.Stat(logFilePath)
	check(t, err)
	if midOffset <= 0 {
		t.Fatalf("failed to capture record-aligned midpoint offset at line 50,000")
	}
	t.Logf("PERF fixture_100k_logs                  lines=%d file_bytes=%d (%.2f MiB) write_time=%s",
		totalLines, logInfo.Size(), float64(logInfo.Size())/(1024*1024), fmtMS(writeDur))

	mgmt := app.New(store)
	execs := app.NewExecutions(mgmt, artStore, nil)
	defer app.ShutdownExecutions(execs)

	// 1. GetRunSnapshot
	for i := 0; i < warmup; i++ {
		_, err := execs.GetRunSnapshot(ctx, runID)
		check(t, err)
	}
	snapDurs := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		t0 := time.Now()
		snap, err := execs.GetRunSnapshot(ctx, runID)
		d := time.Since(t0)
		check(t, err)
		if len(snap.Steps) != 3 {
			t.Fatalf("expected 3 steps in snapshot, got %d", len(snap.Steps))
		}
		snapDurs = append(snapDurs, d)
	}
	logStats(t, "get_run_snapshot_with_100k_log", summarize(snapDurs), "steps=3 artifacts=3")

	// 2. ReadAttemptLogs tail page (exact LiveMonitor initial load: cursor=-1, limit=200, maxBytes=256KiB, backward=true).
	tailReq := app.LogReadRequest{
		RunID:     kBuild.RunID,
		StepID:    kBuild.StepID,
		AttemptID: kBuild.AttemptID,
		Cursor:    -1,
		Limit:     200,
		MaxBytes:  256 * 1024,
		Backward:  true,
	}
	for i := 0; i < warmup; i++ {
		_, err := execs.ReadAttemptLogs(ctx, tailReq)
		check(t, err)
	}
	tailDurs := make([]time.Duration, 0, samples)
	var tailPage artifacts.LogPage
	for i := 0; i < samples; i++ {
		t0 := time.Now()
		page, err := execs.ReadAttemptLogs(ctx, tailReq)
		d := time.Since(t0)
		check(t, err)
		if len(page.Entries) != 200 || !page.HasOlder {
			t.Fatalf("unexpected tail page: entries=%d hasOlder=%v", len(page.Entries), page.HasOlder)
		}
		tailPage = page
		tailDurs = append(tailDurs, d)
	}
	logStats(t, "read_logs_100k_tail_200", summarize(tailDurs), fmt.Sprintf("entries=%d total_bytes=%d", len(tailPage.Entries), tailPage.TotalBytes))

	// 3. Backward "Load older" pagination (50 consecutive pages walking upward from tail).
	olderDurs := make([]time.Duration, 0, samples)
	cursor := tailPage.NextCursor
	for i := 0; i < samples; i++ {
		req := tailReq
		req.Cursor = cursor
		t0 := time.Now()
		page, err := execs.ReadAttemptLogs(ctx, req)
		d := time.Since(t0)
		check(t, err)
		if len(page.Entries) != 200 {
			t.Fatalf("load older page %d: expected 200 entries, got %d", i, len(page.Entries))
		}
		olderDurs = append(olderDurs, d)
		cursor = page.NextCursor
	}
	logStats(t, "read_logs_100k_load_older_50pg", summarize(olderDurs), "entries_per_page=200")

	// 4. Forward catch-up read from midpoint (exact LiveMonitor catchUpLogs params: limit=500, maxBytes=512KiB).
	fwdReq := app.LogReadRequest{
		RunID:     kBuild.RunID,
		StepID:    kBuild.StepID,
		AttemptID: kBuild.AttemptID,
		Cursor:    midOffset,
		Limit:     500,
		MaxBytes:  512 * 1024,
		Backward:  false,
	}
	for i := 0; i < warmup; i++ {
		_, err := execs.ReadAttemptLogs(ctx, fwdReq)
		check(t, err)
	}
	fwdDurs := make([]time.Duration, 0, samples)
	var fwdEntries int
	for i := 0; i < samples; i++ {
		t0 := time.Now()
		page, err := execs.ReadAttemptLogs(ctx, fwdReq)
		d := time.Since(t0)
		check(t, err)
		if len(page.Entries) == 0 {
			t.Fatal("expected forward catch-up entries")
		}
		fwdEntries = len(page.Entries)
		fwdDurs = append(fwdDurs, d)
	}
	logStats(t, "read_logs_100k_forward_500", summarize(fwdDurs), fmt.Sprintf("entries=%d", fwdEntries))

	// 5. Filtered search hitting near tail (line 99,500).
	hitReq := tailReq
	hitReq.Query = "needle-99500"
	for i := 0; i < warmup; i++ {
		_, err := execs.ReadAttemptLogs(ctx, hitReq)
		check(t, err)
	}
	hitDurs := make([]time.Duration, 0, samples)
	var hitCount int
	var hitTruncated bool
	for i := 0; i < samples; i++ {
		t0 := time.Now()
		page, err := execs.ReadAttemptLogs(ctx, hitReq)
		d := time.Since(t0)
		check(t, err)
		if len(page.Entries) != 1 {
			t.Fatalf("expected 1 needle match, got %d", len(page.Entries))
		}
		hitCount = len(page.Entries)
		hitTruncated = page.Truncated
		hitDurs = append(hitDurs, d)
	}
	logStats(t, "read_logs_100k_search_tail_hit", summarize(hitDurs), fmt.Sprintf("matches=%d truncated=%v", hitCount, hitTruncated))

	// 6. Filtered search miss (exercises the 4 MiB backward scan cap on ~18 MiB file).
	missReq := tailReq
	missReq.Query = "nonexistent-needle-xyz"
	for i := 0; i < warmup; i++ {
		_, err := execs.ReadAttemptLogs(ctx, missReq)
		check(t, err)
	}
	missDurs := make([]time.Duration, 0, samples)
	var missTruncated bool
	for i := 0; i < samples; i++ {
		t0 := time.Now()
		page, err := execs.ReadAttemptLogs(ctx, missReq)
		d := time.Since(t0)
		check(t, err)
		if len(page.Entries) != 0 {
			t.Fatalf("expected 0 matches, got %d", len(page.Entries))
		}
		missTruncated = page.Truncated
		missDurs = append(missDurs, d)
	}
	logStats(t, "read_logs_100k_search_miss_cap", summarize(missDurs), fmt.Sprintf("matches=0 truncated=%v scan_cap=4MiB", missTruncated))
}
