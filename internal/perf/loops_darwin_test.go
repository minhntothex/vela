//go:build darwin

package perf_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
)

// overheadWorkflow builds command steps that do nothing. A loop runs all its
// rounds, so every step after round 1 has generated conditions and a recorded
// decision. Only its last step prints a verdict.
func overheadWorkflow(counter string, inLoop, rounds, after int) string {
	var b strings.Builder
	b.WriteString("version: 1\nname: Overhead\nsteps:\n")
	for i := 1; i < inLoop; i++ {
		fmt.Fprintf(&b, "  - {id: loop%d, type: command, executable: /usr/bin/true, timeout: 30s}\n", i)
	}
	if inLoop > 0 {
		fmt.Fprintf(&b, `  - id: verdict
    type: command
    executable: /bin/sh
    args: [-c, 'n=$(($(cat "%[1]s" 2>/dev/null)+1)); echo $n >"%[1]s"; if [ $n -ge %[2]d ]; then echo PASS; else echo CHANGES; fi']
    timeout: 30s
    outputs:
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [PASS, CHANGES]}
`, counter, rounds)
	}
	for i := 1; i <= after; i++ {
		fmt.Fprintf(&b, "  - {id: after%d, type: command, executable: /usr/bin/true, timeout: 30s}\n", i)
	}
	if inLoop > 0 {
		first := "loop1"
		if inLoop == 1 {
			first = "verdict"
		}
		fmt.Fprintf(&b, "loops:\n  - id: rounds\n    first: %s\n    last: verdict\n    until: {output: verdict, equals: PASS}\n    max_rounds: %d\n", first, rounds)
	}
	return b.String()
}

// TestLoopRunOverhead measures what Vela adds around steps that cost nothing.
func TestLoopRunOverhead(t *testing.T) {
	requirePerf(t)

	// What starting the cheapest process costs without Vela.
	var spawns []time.Duration
	for range 50 {
		start := time.Now()
		check(t, exec.Command("/usr/bin/true").Run())
		spawns = append(spawns, time.Since(start))
	}
	logStats(t, "bare_process", summarize(spawns), "")

	for _, shape := range []struct {
		name                       string
		inLoop, rounds, after, all int
	}{
		{"10_steps", 2, 4, 1, 10},
		{"100_steps", 9, 10, 9, 100},
		// The same number of steps without loops, so without generated conditions.
		{"100_steps_no_loop", 0, 0, 100, 100},
	} {
		t.Run(shape.name, func(t *testing.T) {
			measureRun(t, shape.name, overheadWorkflow(filepath.Join(t.TempDir(), "count"), shape.inLoop, shape.rounds, shape.after), shape.rounds, shape.all)
		})
	}
}

func measureRun(t *testing.T, name, source string, rounds, all int) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	state, root := t.TempDir(), t.TempDir()
	for i := range 20 {
		check(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("file%02d.txt", i)), []byte("content\n"), 0600))
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=Perf", "-c", "user.email=perf@example.invalid", "commit", "-qm", "base"}} {
		cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	dbPath := filepath.Join(state, "vela.db")
	db, err := storage.Open(ctx, dbPath)
	check(t, err)
	store, err := artifacts.Open(state, 1<<20)
	check(t, err)
	m := app.NewDesktop(db)
	runs := app.NewRuns(m, store, func(context.Context, app.Review, app.RunPreview, bool) bool { return true })
	project, err := m.SaveProject(ctx, storage.Project{Name: "Perf", Root: root})
	check(t, err)
	check(t, m.SelectProject(ctx, project.ID))
	w, err := m.ImportWorkflow(ctx, source)
	check(t, err)
	review, err := m.ReviewWorkflow(ctx, project.ID, w.ID)
	check(t, err)
	check(t, m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, review.Digest))
	planning := time.Now()
	preview, err := runs.PreviewRun(ctx, app.RunRequest{ProjectID: project.ID, WorkflowID: w.ID, VersionID: w.VersionID, Digest: review.Digest})
	check(t, err)
	planned := time.Since(planning)

	// Each event arrives right after its transaction commits.
	var mu sync.Mutex
	started, ended := map[string]time.Time{}, map[string]time.Time{}
	var order []string
	done := make(chan storage.Status, 1)
	db.SetEventHook(func(events []storage.RunEvent) {
		now := time.Now()
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			step := e.Key.StepID
			switch {
			case step == "" && (e.Status == storage.Completed || e.Status == storage.Failed || e.Status == storage.Paused):
				done <- e.Status
			case step != "" && e.Status == storage.Running && started[step].IsZero():
				started[step], order = now, append(order, step)
			case step != "" && e.Status == storage.Completed:
				ended[step] = now
			}
		}
	})

	runtime.GC()
	heap := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	var peak uint64
	stop, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		for tick := time.NewTicker(2 * time.Millisecond); ; {
			metrics.Read(heap)
			peak = max(peak, heap[0].Value.Uint64())
			select {
			case <-stop:
				tick.Stop()
				return
			case <-tick.C:
			}
		}
	}()

	begin := time.Now()
	result, err := runs.StartRun(ctx, preview.Token)
	check(t, err)
	var status storage.Status
	select {
	case status = <-done:
	case <-ctx.Done():
		t.Fatal("run did not finish")
	}
	wall := time.Since(begin)
	launch := started[order[0]].Sub(begin)
	close(stop)
	<-sampled
	if status != storage.Completed {
		t.Fatalf("run %s", status)
	}

	// A gap belongs to the step it starts. With loops, only rounds after the
	// first have conditions, and the steps after the loop have none.
	var gaps, lastRound, afterLoop, inside []time.Duration
	for i, step := range order {
		inside = append(inside, ended[step].Sub(started[step]))
		if i > 0 {
			gap := started[step].Sub(ended[order[i-1]])
			gaps = append(gaps, gap)
			if strings.HasSuffix(step, fmt.Sprintf("-r%d", rounds)) {
				lastRound = append(lastRound, gap)
			} else if rounds > 0 && strings.HasPrefix(step, "after") {
				afterLoop = append(afterLoop, gap)
			}
		}
	}
	executions := app.NewExecutions(m, store, nil)
	var opens []time.Duration
	var detail storage.RunDetail
	for range 20 {
		start := time.Now()
		detail, err = executions.GetRunSnapshot(ctx, result.ID)
		check(t, err)
		opens = append(opens, time.Since(start))
	}
	// The scheduler loads this between steps.
	var loads []time.Duration
	for range 20 {
		start := time.Now()
		_, err = db.LoadCheckpoint(ctx, result.ID)
		check(t, err)
		loads = append(loads, time.Since(start))
	}
	decisions := 0
	for _, step := range detail.Steps {
		if step.ConditionDecision != nil {
			decisions++
		}
	}
	if len(detail.Steps) != all {
		t.Fatalf("%d steps, want %d", len(detail.Steps), all)
	}
	app.ShutdownRuns(runs)
	app.ShutdownExecutions(executions)
	check(t, store.Close())
	check(t, db.Close())
	var size int64
	for _, suffix := range []string{"", "-wal"} {
		if info, err := os.Stat(dbPath + suffix); err == nil {
			size += info.Size()
		}
	}

	edge := min(10, len(gaps)/2)
	logStats(t, name+"_gap_all", summarize(gaps), "")
	logStats(t, name+"_gap_early", summarize(gaps[:edge]), "")
	logStats(t, name+"_gap_late", summarize(gaps[len(gaps)-edge:]), "")
	if rounds > 0 {
		logStats(t, name+"_gap_last_round", summarize(lastRound), "")
		logStats(t, name+"_gap_after_loop", summarize(afterLoop), "")
	}
	logStats(t, name+"_inside_attempt", summarize(inside), "")
	logStats(t, name+"_open_detail", summarize(opens), "")
	logStats(t, name+"_load_checkpoint", summarize(loads), "")
	// Start plans the run again, so launch is left out of the cost of a step.
	t.Logf("PERF %s records=%d dispatched=%d decisions=%d preview=%s start_to_first_step=%s wall=%s per_step=%s peak_heap=%.1fMiB database=%.0fKiB",
		name, len(detail.Steps), len(order), decisions, fmtMS(planned), fmtMS(launch), fmtMS(wall), fmtMS((wall-launch)/time.Duration(len(order))),
		float64(peak)/(1<<20), float64(size)/1024)
}
