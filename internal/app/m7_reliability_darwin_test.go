package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

type resourceSnapshot struct {
	HeapAlloc         uint64
	HeapInuse         uint64
	Sys               uint64
	NumGC             uint32
	Goroutines        int
	Descendants       int
	DescendantDetails []string
	CommittedRuns     int
	CommittedAttempts int
	CommittedEvents   int
}

func (s resourceSnapshot) String() string {
	return fmt.Sprintf(
		"heap_alloc=%.2fMiB heap_inuse=%.2fMiB sys=%.2fMiB gc=%d goroutines=%d descendants=%d committed(runs=%d attempts=%d events=%d)",
		float64(s.HeapAlloc)/(1024*1024),
		float64(s.HeapInuse)/(1024*1024),
		float64(s.Sys)/(1024*1024),
		s.NumGC,
		s.Goroutines,
		s.Descendants,
		s.CommittedRuns,
		s.CommittedAttempts,
		s.CommittedEvents,
	)
}

func buildFakeCLI(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "vela-fakecli")
	cmd := exec.Command("go", "build", "-buildvcs=false", "-mod=readonly", "-o", bin, "../../testdata/fakecli")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakecli fixture: %v\n%s", err, out)
	}
	return bin
}

func countDescendants(t *testing.T) (int, []string) {
	t.Helper()
	cmd := exec.Command("/bin/ps", "-axo", "pid=,ppid=,pgid=,comm=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("inspect process table: %v", err)
	}
	self := os.Getpid()
	psPID := cmd.Process.Pid
	type proc struct {
		pid, ppid, pgid int
		comm            string
	}
	children := make(map[int][]proc)
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		if pid == psPID {
			continue
		}
		children[ppid] = append(children[ppid], proc{
			pid:  pid,
			ppid: ppid,
			pgid: pgid,
			comm: strings.Join(fields[3:], " "),
		})
	}
	var details []string
	queue := []int{self}
	seen := map[int]bool{self: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if seen[ch.pid] {
				continue
			}
			seen[ch.pid] = true
			details = append(details, fmt.Sprintf("pid=%d ppid=%d pgid=%d comm=%s", ch.pid, ch.ppid, ch.pgid, ch.comm))
			queue = append(queue, ch.pid)
		}
	}
	return len(details), details
}

func countCommittedHistory(t *testing.T, ctx context.Context, dbPath string) (runs, attempts, runEvents int) {
	t.Helper()
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return 0, 0, 0
	} else {
		check(t, err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open db for history count: %v", err)
	}
	defer db.Close()
	if err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM workflow_runs),
		(SELECT COUNT(*) FROM step_attempts), (SELECT COUNT(*) FROM run_events)`).Scan(&runs, &attempts, &runEvents); err != nil {
		t.Fatalf("count committed history: %v", err)
	}
	return runs, attempts, runEvents
}

func takeResourceSnapshot(t *testing.T, ctx context.Context, dbPath string) resourceSnapshot {
	t.Helper()
	runtime.GC()
	time.Sleep(25 * time.Millisecond)
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	descCount, descDetails := countDescendants(t)
	runs, attempts, evs := countCommittedHistory(t, ctx, dbPath)
	return resourceSnapshot{
		HeapAlloc:         ms.HeapAlloc,
		HeapInuse:         ms.HeapInuse,
		Sys:               ms.Sys,
		NumGC:             ms.NumGC,
		Goroutines:        runtime.NumGoroutine(),
		Descendants:       descCount,
		DescendantDetails: descDetails,
		CommittedRuns:     runs,
		CommittedAttempts: attempts,
		CommittedEvents:   evs,
	}
}

func assertNoProcessAlive(t *testing.T, pid int, label string) {
	t.Helper()
	if pid <= 1 {
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("%s pid %d still alive after cleanup", label, pid)
}

func TestM71RecoveryHarness(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	fakeCLI := buildFakeCLI(t)
	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "m71-recovery-harness.db")
	ws1, ws2, ws3 := t.TempDir(), t.TempDir(), t.TempDir()
	effectLog := filepath.Join(t.TempDir(), "effects.log")
	t.Setenv("VELA_M71_HARNESS_EFFECTS", effectLog)

	before := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 recovery before] %s", before)

	source := fmt.Sprintf(`version: 1
name: RecoveryHarness
inputs:
  task: {type: string, required: true}
steps:
  - id: prepare
    type: command
    executable: %q
    args: ["success"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: "Apply"
    target: apply
    reason: "Approve apply"
    evidence: [steps.prepare.outputs.plan]
  - id: apply
    type: command
    executable: /bin/sh
    args: ["-c", "echo applied >> \"$VELA_M71_HARNESS_EFFECTS\""]
`, fakeCLI)

	// Session 1:
	// - ws1: quiescent run reaching awaiting_approval
	// - ws2: crashed mid-attempt (BeginAttempt without CommitOutcome)
	// - ws3: crashed before BeginAttempt (StartRun only)
	m1, r1, execs1, close1 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	wf, err := m1.ImportWorkflow(ctx, source)
	check(t, err)

	setupProject := func(name, root string) (storage.Project, RunRequest) {
		p, err := m1.SaveProject(ctx, storage.Project{Name: name, Root: root})
		check(t, err)
		check(t, m1.SelectProject(ctx, p.ID))
		rev, err := m1.ReviewWorkflow(ctx, p.ID, wf.ID)
		check(t, err)
		check(t, m1.ConfirmWorkflow(ctx, p.ID, wf.ID, wf.VersionID, rev.Digest))
		return p, RunRequest{
			ProjectID: p.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
			Inputs: map[string]string{"task": name},
		}
	}

	p1, req1 := setupProject("WS1", ws1)
	prev1, err := r1.PreviewRun(ctx, req1)
	check(t, err)
	res1, err := r1.StartRun(ctx, prev1.Token)
	check(t, err)
	snap1 := waitRunSettled(t, ctx, r1, execs1, res1.ID)
	if snap1.Status != storage.AwaitingApproval || snap1.PendingApproval == nil {
		t.Fatalf("expected ws1 awaiting_approval, got %+v", snap1)
	}

	p2, req2 := setupProject("WS2", ws2)
	plan2, err := r1.plan(ctx, req2)
	check(t, err)
	const crashMidID = "harness-crash-mid"
	check(t, m1.db.SaveReviewedSnapshot(ctx, plan2.key, crashMidID, plan2.frozen))
	_, err = m1.db.StartRun(ctx, crashMidID)
	check(t, err)
	check(t, m1.db.BeginAttempt(ctx, executor.AttemptKey{RunID: crashMidID, StepID: "prepare", AttemptID: "att-mid"}))

	p3, req3 := setupProject("WS3", ws3)
	plan3, err := r1.plan(ctx, req3)
	check(t, err)
	const crashPreID = "harness-crash-pre"
	check(t, m1.db.SaveReviewedSnapshot(ctx, plan3.key, crashPreID, plan3.frozen))
	_, err = m1.db.StartRun(ctx, crashPreID)
	check(t, err)

	// Second concurrent live instance must skip recovery without disturbing Session 1.
	_, rLive2, _, closeLive2 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	shared, err := RecoverAbandonedRuns(ctx, rLive2)
	check(t, err)
	if !shared.SharedStore {
		t.Fatalf("expected SharedStore when Session 1 is still open, got %+v", shared)
	}
	closeLive2()
	close1()

	// Session 2: sole restart recovers ws2 (Interrupted, uncertain) and ws3 (Paused),
	// leaves ws1 quiescent and approvable, blocks ws2, and completes ws1 & ws3 cleanly.
	m2, r2, execs2, close2 := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	summary, err := RecoverAbandonedRuns(ctx, r2)
	check(t, err)
	if summary.SharedStore || len(summary.Interrupted) != 1 || summary.Interrupted[0] != crashMidID ||
		len(summary.Paused) != 1 || summary.Paused[0] != crashPreID {
		t.Fatalf("unexpected recovery summary: %+v", summary)
	}

	// ws2 keeps a survivor warning, covered by TestM71CrossRunWorkspaceSurvivorWarnsOnce.
	check(t, m2.SelectProject(ctx, p2.ID))
	if ids, err := r2.survivorRuns(ctx, ws2, ""); err != nil || len(ids) != 1 {
		t.Fatalf("expected one survivor run in ws2, got %v %v", ids, err)
	}
	_ = req2

	// Approve ws1 after restart.
	check(t, m2.SelectProject(ctx, p1.ID))
	_, err = r2.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           res1.ID,
		StepID:          "approve",
		ApprovalID:      snap1.PendingApproval.ID,
		EvidenceVersion: snap1.PendingApproval.EvidenceVersion,
		Decision:        storage.Approved,
	})
	check(t, err)
	done1 := waitRunSettled(t, ctx, r2, execs2, res1.ID)
	if done1.Status != storage.Completed {
		t.Fatalf("expected ws1 completed after reopened approval, got %+v", done1)
	}

	// Resume ws3 (recovered to Paused) and approve it to completion.
	check(t, m2.SelectProject(ctx, p3.ID))
	_, err = r2.ResumeRun(ctx, crashPreID)
	check(t, err)
	await3 := waitRunSettled(t, ctx, r2, execs2, crashPreID)
	if await3.Status != storage.AwaitingApproval || await3.PendingApproval == nil {
		t.Fatalf("expected ws3 awaiting_approval after resume, got %+v", await3)
	}
	_, err = r2.DecideApproval(ctx, ApprovalDecisionRequest{
		RunID:           crashPreID,
		StepID:          "approve",
		ApprovalID:      await3.PendingApproval.ID,
		EvidenceVersion: await3.PendingApproval.EvidenceVersion,
		Decision:        storage.Approved,
	})
	check(t, err)
	done3 := waitRunSettled(t, ctx, r2, execs2, crashPreID)
	if done3.Status != storage.Completed {
		t.Fatalf("expected ws3 completed, got %+v", done3)
	}

	// Exactly 2 apply side effects (ws1 + ws3), zero for ws2, zero Running runs left.
	rawEffects, err := os.ReadFile(effectLog)
	check(t, err)
	if strings.Count(string(rawEffects), "applied") != 2 {
		t.Fatalf("expected 2 apply executions, got %q", string(rawEffects))
	}
	runningPage, err := execs2.ListRuns(ctx, storage.HistoryFilter{Statuses: []storage.Status{storage.Running}, Limit: 10})
	check(t, err)
	if len(runningPage.Items) != 0 {
		t.Fatalf("expected 0 Running runs, got %+v", runningPage.Items)
	}
	close2()

	after := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 recovery after]  %s", after)
	if after.Descendants != 0 {
		t.Fatalf("orphaned descendants after recovery harness: %v", after.DescendantDetails)
	}
	if after.CommittedRuns != 3 {
		t.Fatalf("expected 3 committed runs, got %d", after.CommittedRuns)
	}
}

func TestM71ConcurrencyHarness(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	fakeCLI := buildFakeCLI(t)
	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "m71-concurrency.db")
	before := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 concurrency before] %s", before)

	db, err := storage.Open(ctx, dbPath)
	check(t, err)
	m := New(db)
	store, err := artifacts.Open(stateDir, 1<<20)
	check(t, err)
	hub := events.NewHub(events.HubConfig{FlushInterval: 5 * time.Millisecond})
	execs := NewExecutions(m, store, hub)
	defer func() {
		ShutdownExecutions(execs)
		_ = store.Close()
		_ = db.Close()
	}()

	// Register a 2-step workflow version directly for multi-workspace concurrent schedulers.
	def := workflow.Definition{
		Version: 1,
		Name:    "ConcurrentFlow",
		Steps: []workflow.Step{
			{
				ID:         "emit",
				Type:       workflow.Command,
				Executable: fakeCLI,
				Args:       []string{"success"},
				Outputs: map[string]workflow.Output{
					"out": {Source: workflow.Stdout, Filename: "out.json", Required: true},
				},
			},
			{
				ID:         "check",
				Type:       workflow.Command,
				Executable: fakeCLI,
				Args:       []string{"stderr-flood"},
			},
		},
	}
	check(t, def.Validate())
	const versionID = "ver-concurrent"
	check(t, db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{
		ID:         versionID,
		WorkflowID: "wf-concurrent",
		Definition: def,
	}))

	// Attach 2 live subscribers + a concurrent API reader goroutine.
	subA := SubscribeAllRuns(execs)
	subB := SubscribeAllRuns(execs)
	var batchesA, batchesB atomic.Int64
	var subWG sync.WaitGroup
	drain := func(sub *events.Subscription, counter *atomic.Int64) {
		defer subWG.Done()
		for range sub.C() {
			counter.Add(1)
		}
	}
	subWG.Add(2)
	go drain(subA, &batchesA)
	go drain(subB, &batchesB)

	readStop := make(chan struct{})
	var readErrors atomic.Int64
	var readWG sync.WaitGroup
	readWG.Add(1)
	go func() {
		defer readWG.Done()
		for {
			select {
			case <-readStop:
				return
			default:
				page, err := execs.ListRuns(ctx, storage.HistoryFilter{Limit: 20})
				if err != nil {
					readErrors.Add(1)
					continue
				}
				for _, item := range page.Items {
					if _, err := execs.GetRunSnapshot(ctx, item.RunID); err != nil {
						readErrors.Add(1)
					}
					if _, err := execs.ReplayRunEvents(ctx, item.RunID, 0, 50); err != nil {
						readErrors.Add(1)
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()

	// 1) Launch 6 concurrent runs in 6 isolated workspaces.
	const isolatedCount = 6
	startGate := make(chan struct{})
	var runWG sync.WaitGroup
	runErrs := make([]error, isolatedCount)
	for i := range isolatedCount {
		ws := t.TempDir()
		runID := fmt.Sprintf("conc-iso-%d", i)
		_, err := db.CreateRunSnapshot(ctx, runID, versionID, ws, nil)
		check(t, err)
		runWG.Add(1)
		go func(idx int, id, dir string) {
			defer runWG.Done()
			<-startGate
			lease, lErr := workspace.Acquire(dir, id, def.Steps, nil)
			if lErr != nil {
				runErrs[idx] = lErr
				return
			}
			s := &engine.Scheduler{
				Snapshots: db,
				Artifacts: store,
				OnLog: func(key executor.AttemptKey, entry artifacts.LogEntry) {
					hub.PublishLog(events.LogChunk{
						RunID: key.RunID, StepID: key.StepID, AttemptID: key.AttemptID,
						Seq: entry.Seq, Timestamp: entry.Timestamp, Stream: entry.Stream,
						Text: entry.Text, Offset: entry.Offset, EndOffset: entry.EndOffset, Truncated: entry.Truncated,
					})
				},
			}
			out, rErr := s.Run(ctx, id)
			_ = lease.Release(!errors.Is(rErr, executor.ErrCleanup))
			if rErr != nil {
				runErrs[idx] = rErr
				return
			}
			if out.Status != engine.Completed {
				runErrs[idx] = fmt.Errorf("run %s status %s", id, out.Status)
			}
		}(i, runID, ws)
	}

	// 2) Simultaneously race 4 contenders on ONE shared workspace (2 canonical + 2 symlink aliases).
	sharedWS := t.TempDir()
	aliasWS := filepath.Join(t.TempDir(), "shared-alias")
	check(t, os.Symlink(sharedWS, aliasWS))
	const contenders = 4
	var winners atomic.Int32
	var busyRejections atomic.Int32
	var otherContendErrs atomic.Int32
	var contendWG sync.WaitGroup
	for i := range contenders {
		targetPath := sharedWS
		if i%2 == 1 {
			targetPath = aliasWS
		}
		contendWG.Add(1)
		go func(idx int, path string) {
			defer contendWG.Done()
			<-startGate
			id := fmt.Sprintf("contend-%d", idx)
			lease, lErr := workspace.Acquire(path, id, def.Steps, nil)
			if errors.Is(lErr, workspace.ErrBusy) {
				busyRejections.Add(1)
				return
			}
			if lErr != nil {
				otherContendErrs.Add(1)
				return
			}
			winners.Add(1)
			// Hold briefly so all racing contenders observe exclusion.
			time.Sleep(80 * time.Millisecond)
			_ = lease.Release(true)
		}(i, targetPath)
	}

	close(startGate)
	runWG.Wait()
	contendWG.Wait()
	close(readStop)
	readWG.Wait()
	subA.Close()
	subB.Close()
	subWG.Wait()

	for i, e := range runErrs {
		if e != nil {
			t.Fatalf("isolated concurrent run %d failed: %v", i, e)
		}
	}
	if readErrors.Load() != 0 {
		t.Fatalf("concurrent reader saw %d errors", readErrors.Load())
	}
	if winners.Load() != 1 || busyRejections.Load() != contenders-1 || otherContendErrs.Load() != 0 {
		t.Fatalf("shared workspace race broken: winners=%d busy=%d other=%d", winners.Load(), busyRejections.Load(), otherContendErrs.Load())
	}
	if batchesA.Load() == 0 || batchesB.Load() == 0 {
		t.Fatalf("live subscribers missed batches: A=%d B=%d", batchesA.Load(), batchesB.Load())
	}

	ShutdownExecutions(execs)
	_ = store.Close()
	_ = db.Close()

	after := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 concurrency after]  %s (batchesA=%d batchesB=%d)", after, batchesA.Load(), batchesB.Load())
	if after.Descendants != 0 {
		t.Fatalf("orphaned descendants after concurrency harness: %v", after.DescendantDetails)
	}
	if after.CommittedRuns != isolatedCount {
		t.Fatalf("expected %d committed runs, got %d", isolatedCount, after.CommittedRuns)
	}
}

func TestM71ProcessStress10Children(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	fakeCLI := buildFakeCLI(t)
	stateDir := t.TempDir()
	dbPath := filepath.Join(stateDir, "m71-stress10.db")
	before := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 stress-10 before] %s", before)

	db, err := storage.Open(ctx, dbPath)
	check(t, err)
	m := New(db)
	store, err := artifacts.Open(stateDir, 1<<20)
	check(t, err)
	hub := events.NewHub(events.HubConfig{FlushInterval: 5 * time.Millisecond})
	execs := NewExecutions(m, store, hub)
	defer func() {
		ShutdownExecutions(execs)
		_ = store.Close()
		_ = db.Close()
	}()

	type scenario struct {
		mode       string
		timeout    time.Duration
		wantStatus storage.Status
		checkReady bool
	}
	scenarios := []scenario{
		{mode: "success", timeout: 5 * time.Second, wantStatus: storage.Completed},
		{mode: "success", timeout: 5 * time.Second, wantStatus: storage.Completed},
		{mode: "stderr-flood", timeout: 10 * time.Second, wantStatus: storage.Completed},
		{mode: "stderr-flood", timeout: 10 * time.Second, wantStatus: storage.Completed},
		{mode: "malformed", timeout: 5 * time.Second, wantStatus: storage.Completed},
		{mode: "malformed", timeout: 5 * time.Second, wantStatus: storage.Completed},
		{mode: "timeout", timeout: 2 * time.Second, wantStatus: storage.Failed, checkReady: true},
		{mode: "timeout", timeout: 2 * time.Second, wantStatus: storage.Failed, checkReady: true},
		{mode: "grandchild", timeout: 2 * time.Second, wantStatus: storage.Failed, checkReady: true},
		{mode: "grandchild", timeout: 2 * time.Second, wantStatus: storage.Failed, checkReady: true},
	}

	var trackedMu sync.Mutex
	trackedPIDs := make([][]int, len(scenarios))
	startGate := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, len(scenarios))

	for i, sc := range scenarios {
		ws := t.TempDir()
		verID := fmt.Sprintf("stress-ver-%d", i)
		runID := fmt.Sprintf("stress-run-%d", i)
		def := workflow.Definition{
			Version: 1,
			Name:    fmt.Sprintf("Stress-%d-%s", i, sc.mode),
			Steps: []workflow.Step{{
				ID:         "run",
				Type:       workflow.Command,
				Executable: fakeCLI,
				Args:       []string{sc.mode},
				Timeout:    sc.timeout,
			}},
		}
		check(t, def.Validate())
		check(t, db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{
			ID:         verID,
			WorkflowID: fmt.Sprintf("stress-wf-%d", i),
			Definition: def,
		}))
		_, err := db.CreateRunSnapshot(ctx, runID, verID, ws, nil)
		check(t, err)

		wg.Add(1)
		go func(idx int, id, dir string, sc scenario) {
			defer wg.Done()
			<-startGate
			lease, lErr := workspace.Acquire(dir, id, def.Steps, nil)
			if lErr != nil {
				errs[idx] = fmt.Errorf("acquire %s: %w", id, lErr)
				return
			}
			s := &engine.Scheduler{
				Snapshots: db,
				Artifacts: store,
				OnLog: func(key executor.AttemptKey, entry artifacts.LogEntry) {
					hub.PublishLog(events.LogChunk{
						RunID: key.RunID, StepID: key.StepID, AttemptID: key.AttemptID,
						Seq: entry.Seq, Timestamp: entry.Timestamp, Stream: entry.Stream,
						Text: entry.Text, Offset: entry.Offset, EndOffset: entry.EndOffset, Truncated: entry.Truncated,
					})
					if sc.checkReady && strings.Contains(entry.Text, `"ready"`) {
						var ready struct {
							PID  int `json:"pid"`
							PPID int `json:"ppid"`
						}
						if json.Unmarshal([]byte(strings.TrimSpace(entry.Text)), &ready) == nil {
							trackedMu.Lock()
							if ready.PID > 1 {
								trackedPIDs[idx] = append(trackedPIDs[idx], ready.PID)
							}
							if sc.mode == "grandchild" && ready.PPID > 1 && ready.PPID != ready.PID && ready.PPID != os.Getpid() {
								trackedPIDs[idx] = append(trackedPIDs[idx], ready.PPID)
							}
							trackedMu.Unlock()
						}
					}
				},
			}
			_, rErr := s.Run(ctx, id)
			cleanupOK := !errors.Is(rErr, executor.ErrCleanup)
			if relErr := lease.Release(cleanupOK); relErr != nil {
				errs[idx] = fmt.Errorf("lease release %s (%s): %w (runErr=%v)", id, sc.mode, relErr, rErr)
				return
			}
			if !cleanupOK {
				errs[idx] = fmt.Errorf("cleanup failed for %s (%s): %v", id, sc.mode, rErr)
				return
			}
			cp, cpErr := db.LoadCheckpoint(ctx, id)
			if cpErr != nil {
				errs[idx] = cpErr
				return
			}
			if cp.Status != sc.wantStatus {
				errs[idx] = fmt.Errorf("run %s (%s): status=%s want=%s", id, sc.mode, cp.Status, sc.wantStatus)
				return
			}
			if sc.wantStatus == storage.Failed && (len(cp.Steps[0].Attempts) != 1 || cp.Steps[0].Attempts[0].Reason != "timeout") {
				errs[idx] = fmt.Errorf("run %s (%s): unexpected attempts %+v", id, sc.mode, cp.Steps[0].Attempts)
			}
		}(i, runID, ws, sc)
	}

	close(startGate)
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("stress child %d failed: %v", i, e)
		}
	}

	// Verify every recorded timeout/grandchild PID is genuinely gone.
	trackedMu.Lock()
	var pids []int
	for i, sc := range scenarios {
		if !sc.checkReady {
			continue
		}
		want := 1
		if sc.mode == "grandchild" {
			want = 2
		}
		if len(trackedPIDs[i]) != want {
			trackedMu.Unlock()
			t.Fatalf("%s scenario %d: expected %d ready PIDs, got %v", sc.mode, i, want, trackedPIDs[i])
		}
		pids = append(pids, trackedPIDs[i]...)
	}
	trackedMu.Unlock()
	for _, pid := range pids {
		assertNoProcessAlive(t, pid, "stress fixture")
	}

	ShutdownExecutions(execs)
	_ = store.Close()
	_ = db.Close()

	after := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 stress-10 after]  %s (verified_dead_pids=%d)", after, len(pids))
	if after.Descendants != 0 {
		t.Fatalf("orphaned descendants after 10-child stress: %v", after.DescendantDetails)
	}
	if after.CommittedRuns != len(scenarios) {
		t.Fatalf("expected %d committed runs, got %d", len(scenarios), after.CommittedRuns)
	}
	if after.Goroutines > before.Goroutines+8 {
		t.Fatalf("goroutine growth after 10-child stress: before=%d after=%d", before.Goroutines, after.Goroutines)
	}
}

func soakFreeSpace(t *testing.T, dir string) uint64 {
	t.Helper()
	var stat syscall.Statfs_t
	check(t, syscall.Statfs(dir, &stat))
	free := stat.Bavail * uint64(stat.Bsize)
	if free < 2<<30 {
		t.Fatalf("soak requires 2 GiB free, have %d MiB", free>>20)
	}
	return free
}

func checkSoakDisk(t *testing.T, dir string) {
	t.Helper()
	var used int64
	check(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		used += max(info.Size(), info.Sys().(*syscall.Stat_t).Blocks*512)
		if used > 4<<30 {
			return fmt.Errorf("soak state exceeded 4 GiB at %s", filepath.Base(path))
		}
		return nil
	}))
	t.Logf("[M7.1 soak disk] state=%d KiB free=%d MiB", used>>10, soakFreeSpace(t, dir)>>20)
}

// TestM71Soak runs repeated approval, linked-rerun, flood and timeout cycles
// for VELA_SOAK_DURATION (skipped by default).
//
// Example short soak:
//
//	VELA_SOAK_DURATION=30s go test -v -count=1 -run '^TestM71Soak$' ./internal/app
//
// Example 24-hour soak:
//
//	VELA_SOAK_DURATION=24h go test -v -count=1 -timeout 0 -run '^TestM71Soak$' ./internal/app
func TestM71Soak(t *testing.T) {
	rawDur := strings.TrimSpace(os.Getenv("VELA_SOAK_DURATION"))
	if rawDur == "" {
		t.Skip("set VELA_SOAK_DURATION (e.g. 30s or 24h) to run the M7.1 soak test")
	}
	duration, err := time.ParseDuration(rawDur)
	if err != nil || duration <= 0 {
		t.Fatalf("invalid VELA_SOAK_DURATION %q: %v", rawDur, err)
	}

	ctx := t.Context()
	stateDir := t.TempDir()
	checkSoakDisk(t, stateDir)
	fakeCLI := buildFakeCLI(t)
	dbPath := filepath.Join(stateDir, "m71-soak.db")
	ws := t.TempDir()
	root, err := os.OpenRoot(stateDir)
	check(t, err)
	defer root.Close()

	before := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 soak before]   duration=%s %s", duration, before)

	m, r, execs, closeApp := openPersistentControlsApp(t, ctx, stateDir, dbPath)
	proj, err := m.SaveProject(ctx, storage.Project{Name: "SoakProj", Root: ws})
	check(t, err)
	check(t, m.SelectProject(ctx, proj.ID))

	happySrc := fmt.Sprintf(`version: 1
name: SoakHappy
inputs:
  task: {type: string, required: true}
steps:
  - id: plan
    type: command
    executable: %q
    args: ["success"]
    outputs:
      plan: {source: stdout, filename: plan.txt, required: true}
  - id: approve
    type: approval
    action: "Apply soak"
    target: apply
    reason: "Approve soak cycle"
    evidence: [steps.plan.outputs.plan]
  - id: apply
    type: command
    executable: %q
    args: ["success"]
`, fakeCLI, fakeCLI)

	floodSrc := fmt.Sprintf(`version: 1
name: SoakFlood
inputs:
  task: {type: string, required: true}
steps:
  - id: flood
    type: command
    executable: %q
    args: ["stderr-flood"]
`, fakeCLI)

	grandchildSrc := fmt.Sprintf(`version: 1
name: SoakGrandchild
inputs:
  task: {type: string, required: true}
steps:
  - id: hang
    type: command
    executable: %q
    args: ["grandchild"]
    timeout: 2s
`, fakeCLI)

	importAndTrust := func(src string) RunRequest {
		wf, err := m.ImportWorkflow(ctx, src)
		check(t, err)
		rev, err := m.ReviewWorkflow(ctx, proj.ID, wf.ID)
		check(t, err)
		check(t, m.ConfirmWorkflow(ctx, proj.ID, wf.ID, wf.VersionID, rev.Digest))
		return RunRequest{
			ProjectID: proj.ID, WorkflowID: wf.ID, VersionID: wf.VersionID, Digest: rev.Digest,
			Inputs: map[string]string{"task": "soak"},
		}
	}
	happyReq := importAndTrust(happySrc)
	floodReq := importAndTrust(floodSrc)
	grandchildReq := importAndTrust(grandchildSrc)

	// Continuous live subscriber verifying monotonic per-run event sequence ordering.
	sub := SubscribeAllRuns(execs)
	var subWG sync.WaitGroup
	var subBatches atomic.Int64
	var seqOutOfOrder atomic.Int64
	subWG.Add(1)
	go func() {
		defer subWG.Done()
		lastSeq := make(map[string]int64)
		for batch := range sub.C() {
			subBatches.Add(1)
			for _, ev := range batch.Events {
				if prev := lastSeq[ev.RunID]; ev.Sequence < prev {
					seqOutOfOrder.Add(1)
				}
				if ev.Sequence > lastSeq[ev.RunID] {
					lastSeq[ev.RunID] = ev.Sequence
				}
				if ev.Terminal {
					delete(lastSeq, ev.RunID)
				}
				// A slow subscriber can miss terminal events. Bound stale cursors.
				if len(lastSeq) > 64 {
					clear(lastSeq)
					lastSeq[ev.RunID] = ev.Sequence
				}
			}
		}
	}()

	var expectedRuns, expectedAttempts, expectedEvents int
	record := func(s storage.RunDetail, attempts int) {
		if s.LastSequence <= 0 {
			t.Fatalf("missing events for %s", s.RunID)
		}
		expectedRuns++
		expectedAttempts += attempts
		expectedEvents += int(s.LastSequence)
	}
	verifyHistory := func(s resourceSnapshot) {
		if s.CommittedRuns != expectedRuns || s.CommittedAttempts != expectedAttempts || s.CommittedEvents != expectedEvents {
			t.Fatalf("want runs=%d attempts=%d events=%d, got %s", expectedRuns, expectedAttempts, expectedEvents, s)
		}
	}
	runOneCycle := func(cycle int) {
		soakFreeSpace(t, stateDir)
		// 1. Happy multi-step run with approval gate + snapshot/log/history reads.
		req := happyReq
		req.Inputs = map[string]string{"task": fmt.Sprintf("cycle-%d", cycle)}
		prev, err := r.PreviewRun(ctx, req)
		check(t, err)
		started, err := r.StartRun(ctx, prev.Token)
		check(t, err)
		awaitSnap := waitRunSettled(t, ctx, r, execs, started.ID)
		if awaitSnap.Status != storage.AwaitingApproval || awaitSnap.PendingApproval == nil {
			t.Fatalf("cycle %d: expected awaiting_approval, got %+v", cycle, awaitSnap)
		}
		_, err = r.DecideApproval(ctx, ApprovalDecisionRequest{
			RunID:           started.ID,
			StepID:          "approve",
			ApprovalID:      awaitSnap.PendingApproval.ID,
			EvidenceVersion: awaitSnap.PendingApproval.EvidenceVersion,
			Decision:        storage.Approved,
		})
		check(t, err)
		doneSnap := waitRunSettled(t, ctx, r, execs, started.ID)
		if doneSnap.Status != storage.Completed {
			t.Fatalf("cycle %d: expected completed, got %+v", cycle, doneSnap)
		}
		record(doneSnap, 2)
		if len(doneSnap.Steps[0].Attempts) > 0 {
			_, err = execs.ReadAttemptLogs(ctx, LogReadRequest{
				RunID: started.ID, StepID: "plan", AttemptID: doneSnap.Steps[0].Attempts[0].ID, Limit: 20,
			})
			check(t, err)
		}
		page, err := execs.ListRuns(ctx, storage.HistoryFilter{ProjectID: proj.ID, Limit: 10})
		check(t, err)
		if len(page.Items) == 0 {
			t.Fatalf("cycle %d: empty history page", cycle)
		}

		// 2. Every 5th cycle: SIGTERM-ignoring grandchild timeout + descendant check.
		if cycle%5 == 0 {
			gp, err := r.PreviewRun(ctx, grandchildReq)
			check(t, err)
			gs, err := r.StartRun(ctx, gp.Token)
			check(t, err)
			gSnap := waitRunSettled(t, ctx, r, execs, gs.ID)
			record(gSnap, 1)
			if gSnap.Status != storage.Failed || len(gSnap.Steps[0].Attempts) != 1 || gSnap.Steps[0].Attempts[0].Reason != "timeout" {
				t.Fatalf("cycle %d: unexpected grandchild result: %+v", cycle, gSnap)
			}
			logs, err := execs.ReadAttemptLogs(ctx, LogReadRequest{RunID: gs.ID, StepID: "hang", AttemptID: gSnap.Steps[0].Attempts[0].ID, Limit: 20, Stream: "stdout"})
			check(t, err)
			var ready struct {
				Type string `json:"type"`
				PID  int    `json:"pid"`
				PPID int    `json:"ppid"`
			}
			for _, entry := range logs.Entries {
				if json.Unmarshal([]byte(entry.Text), &ready) == nil && ready.Type == "ready" {
					break
				}
			}
			if ready.Type != "ready" || ready.PID <= 1 || ready.PPID <= 1 || ready.PID == ready.PPID || ready.PPID == os.Getpid() {
				t.Fatalf("cycle %d: grandchild readiness missing or invalid", cycle)
			}
			assertNoProcessAlive(t, ready.PID, "soak grandchild")
			assertNoProcessAlive(t, ready.PPID, "soak parent")
			if desc, details := countDescendants(t); desc != 0 {
				t.Fatalf("cycle %d: leaked descendants after grandchild cleanup: %v", cycle, details)
			}
		}

		// 3. Every 10th cycle: 1 MiB stderr flood + linked rerun + reconnect replay check.
		if cycle%10 == 0 {
			fp, err := r.PreviewRun(ctx, floodReq)
			check(t, err)
			fs, err := r.StartRun(ctx, fp.Token)
			check(t, err)
			fSnap := waitRunSettled(t, ctx, r, execs, fs.ID)
			if fSnap.Status != storage.Completed || len(fSnap.Steps) != 1 || fSnap.Steps[0].StepID != "flood" || len(fSnap.Steps[0].Attempts) != 1 {
				t.Fatalf("cycle %d: flood run failed: %+v", cycle, fSnap)
			}
			record(fSnap, 1)
			// Mirror artifacts.attemptLogFile only for this settled, output-free fixture.
			attempt := fSnap.Steps[0].Attempts[0].ID
			logs, err := execs.ReadAttemptLogs(ctx, LogReadRequest{
				RunID: fs.ID, StepID: "flood", AttemptID: attempt, Limit: 1, Stream: "stderr",
			})
			check(t, err)
			id := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
			name := filepath.Join("runs", id(fs.ID), "steps", id("flood"), id(attempt), "events.jsonl")
			info, err := root.Lstat(name)
			check(t, err)
			if !info.Mode().IsRegular() || info.Size() != logs.TotalBytes || logs.TotalBytes < 1<<20 ||
				len(logs.Entries) != 1 || logs.Entries[0].Text != strings.Repeat("x", 1023) {
				t.Fatalf("cycle %d: refusing to remove unverified flood log", cycle)
			}
			check(t, root.Remove(name))

			child, err := r.RerunFromStep(ctx, LinkedRerunRequest{
				ParentRunID: started.ID,
				StepID:      "plan",
				Sequence:    doneSnap.LastSequence,
			})
			check(t, err)
			childAwait := waitRunSettled(t, ctx, r, execs, child.ID)
			if childAwait.Status != storage.AwaitingApproval || childAwait.PendingApproval == nil {
				t.Fatalf("cycle %d: linked rerun did not reach approval: %+v", cycle, childAwait)
			}
			_, err = r.DecideApproval(ctx, ApprovalDecisionRequest{
				RunID:           child.ID,
				StepID:          "approve",
				ApprovalID:      childAwait.PendingApproval.ID,
				EvidenceVersion: childAwait.PendingApproval.EvidenceVersion,
				Decision:        storage.Approved,
			})
			check(t, err)
			childDone := waitRunSettled(t, ctx, r, execs, child.ID)
			if childDone.Status != storage.Completed {
				t.Fatalf("cycle %d: linked rerun did not complete: %+v", cycle, childDone)
			}

			record(childDone, 2)
			_, _, reconSub, err := ReconnectRun(ctx, execs, child.ID)
			check(t, err)
			reconSub.Close()
		}
	}

	// Run 2 warmup cycles before recording baseline so one-time pools/caches settle.
	runOneCycle(1)
	runOneCycle(2)
	baseline := takeResourceSnapshot(t, ctx, dbPath)
	verifyHistory(baseline)
	t.Logf("[M7.1 soak baseline] cycles=2 %s", baseline)

	startTime := time.Now()
	deadline := startTime.Add(duration)
	lastReport := startTime
	lastDisk := startTime
	cycles := 2
	for time.Now().Before(deadline) {
		// Exercise all fixtures promptly, then retain at most ~14,410 cycles per day.
		if cycles >= 10 {
			time.Sleep(min(6*time.Second, time.Until(deadline)))
			if !time.Now().Before(deadline) {
				break
			}
		}
		cycles++
		runOneCycle(cycles)
		// Avoid walking the entire growing history on every cycle.
		if cycles == 10 || time.Since(lastDisk) >= 15*time.Minute {
			checkSoakDisk(t, stateDir)
			lastDisk = time.Now()
		}
		if cycles == 10 || time.Since(lastReport) >= time.Minute {
			snap := takeResourceSnapshot(t, ctx, dbPath)
			verifyHistory(snap)
			t.Logf("[M7.1 soak sample]   elapsed=%s cycles=%d %s", time.Since(startTime).Truncate(time.Second), cycles, snap)
			lastReport = time.Now()
		}
	}

	sub.Close()
	subWG.Wait()
	closeApp()
	checkSoakDisk(t, stateDir)

	after := takeResourceSnapshot(t, ctx, dbPath)
	t.Logf("[M7.1 soak after]    elapsed=%s cycles=%d batches=%d %s", time.Since(startTime).Truncate(time.Millisecond), cycles, subBatches.Load(), after)

	if seqOutOfOrder.Load() != 0 {
		t.Fatalf("observed %d out-of-order live events during soak", seqOutOfOrder.Load())
	}
	if after.Descendants != 0 {
		t.Fatalf("orphaned descendants after soak: %v", after.DescendantDetails)
	}
	verifyHistory(after)
	if after.Goroutines > baseline.Goroutines+10 {
		t.Fatalf("sustained goroutine growth after soak cooldown: baseline=%d after=%d", baseline.Goroutines, after.Goroutines)
	}
	const minHeapBudget = 64 << 20 // 64 MiB growth headroom over post-warmup baseline
	maxHeap := baseline.HeapAlloc + minHeapBudget
	if baseline.HeapAlloc*4 > maxHeap {
		maxHeap = baseline.HeapAlloc * 4
	}
	if after.HeapAlloc > maxHeap {
		t.Fatalf("sustained heap growth after soak cooldown: baseline=%.2fMiB after=%.2fMiB",
			float64(baseline.HeapAlloc)/(1024*1024), float64(after.HeapAlloc)/(1024*1024))
	}
}
