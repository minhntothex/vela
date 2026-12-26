package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/minhntothex/vela/internal/adapters/agy"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

type agyScriptedTransport struct {
	path       string
	projectDir string
	mu         sync.Mutex
	modes      []string
	call       int
}

func (f *agyScriptedTransport) nextMode() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := "success"
	if f.call < len(f.modes) {
		m = f.modes[f.call]
	}
	f.call++
	return m
}

func (f *agyScriptedTransport) Probe(ctx context.Context, args ...string) (string, []byte, error) {
	cmd := exec.CommandContext(ctx, f.path, args...)
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-success")
	out, err := cmd.Output()
	return f.path, out, err
}

func (f *agyScriptedTransport) Usage(ctx context.Context, cwd string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, f.path, "usage", "--json")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-success")
	return cmd.Output()
}

func (f *agyScriptedTransport) Start(ctx context.Context, req agy.StartRequest) (agy.SessionConn, error) {
	mode := f.nextMode()
	extra := append(slices.Clone(req.ExtraEnv),
		"VELA_FIXTURE_MODE=agy-"+mode,
		"VELA_FIXTURE_PROJECT="+f.projectDir,
	)
	return process.OpenStdioWithOptions(ctx, f.path, req.Cwd, agy.MaxLineBytes, process.Options{
		InputGrace:       req.InputGrace,
		TermGrace:        req.TermGrace,
		TrackDescendants: true,
		ExtraEnv:         extra,
	}, req.Args...)
}

func TestAGYEngineSessionContinuityAndRetry(t *testing.T) {
	ctx := t.Context()
	bin := filepath.Join(t.TempDir(), "agentcli")
	build := exec.Command("go", "build", "-o", bin, "../../testdata/agentcli")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}

	runFlow := func(t *testing.T, retry bool, modes []string) (storage.RunDetail, string) {
		t.Helper()
		ws, err := filepath.EvalSymlinks(t.TempDir())
		check(t, err)
		check(t, os.WriteFile(filepath.Join(ws, "note.txt"), []byte("NOTE\n"), 0o600))
		privDir, err := filepath.EvalSymlinks(t.TempDir())
		check(t, err)
		artStore, err := artifacts.Open(t.TempDir(), 1<<20)
		check(t, err)
		store, err := storage.Open(ctx, filepath.Join(t.TempDir(), "vela.db"))
		check(t, err)
		defer store.Close()

		second := workflow.Step{ID: "second", Type: workflow.Agent, Agent: "agy", Continue: "first", Prompt: "Continue work."}
		if retry {
			second.Retry = &workflow.Retry{MaxAttempts: 2}
		}
		def := workflow.Definition{
			Version: 1,
			Name:    "AGY Session Continuity",
			Steps: []workflow.Step{
				{ID: "first", Type: workflow.Agent, Agent: "agy", Prompt: "Start work."},
				second,
			},
		}
		ver := storage.WorkflowVersion{ID: "v1", WorkflowID: "wf-agy", Definition: def}
		check(t, store.SaveWorkflowVersion(ctx, ver))
		_, err = store.CreateRunSnapshot(ctx, "run-agy", ver.ID, ws, nil)
		check(t, err)

		tr := &agyScriptedTransport{path: bin, projectDir: ws, modes: modes}
		sched := &Scheduler{
			Snapshots:      store,
			Artifacts:      artStore,
			CheckSurvivors: noSurvivors,
			Repeatable:     func(string, string) bool { return true },
			Adapter: func(string, string) executor.Adapter {
				return agy.Adapter{
					Level:      agy.ReadOnly,
					Model:      "gemini-4-hydrogen",
					Effort:     "low",
					PrivateDir: privDir,
					Transport:  tr,
				}
			},
		}
		out, err := sched.Run(ctx, "run-agy")
		check(t, err)
		if out.Status != Completed {
			t.Fatalf("status = %s, want Completed", out.Status)
		}
		detail, err := store.LoadRunDetail(ctx, "run-agy")
		check(t, err)
		return detail, privDir
	}

	// 1. Two AGY steps where the second continues the first.
	t.Run("continue", func(t *testing.T) {
		detail, privDir := runFlow(t, false, []string{"success", "success"})
		firstAtt := detail.Steps[0].Attempts[0]
		secondAtt := detail.Steps[1].Attempts[0]
		if firstAtt.SessionID != firstAtt.ID {
			t.Fatalf("first SessionID = %q, want attempt ID %q", firstAtt.SessionID, firstAtt.ID)
		}
		if secondAtt.ContinuedFrom == nil || secondAtt.ContinuedFrom.StepID != "first" || secondAtt.SessionID != "" {
			t.Fatalf("second attempt = %+v", secondAtt)
		}
		if _, err := os.Stat(filepath.Join(privDir, firstAtt.ID, "vela-session.json")); err != nil {
			t.Fatalf("first attempt kept folder missing vela-session.json: %v", err)
		}
		if _, err := os.Stat(filepath.Join(privDir, secondAtt.ID)); !os.IsNotExist(err) {
			t.Fatalf("second attempt folder should be removed: %v", err)
		}
	})

	// 2. Retry of the second step succeeds from the same unchanged first folder.
	t.Run("retry", func(t *testing.T) {
		detail, privDir := runFlow(t, true, []string{"success", "prompt-error", "success"})
		if len(detail.Steps[1].Attempts) != 2 {
			t.Fatalf("second attempts = %d, want 2", len(detail.Steps[1].Attempts))
		}
		if detail.Steps[1].Attempts[0].Status != Failed || detail.Steps[1].Attempts[1].Status != Completed {
			t.Fatalf("second attempt statuses = %+v", detail.Steps[1].Attempts)
		}
		if detail.Steps[1].Attempts[1].ContinuedFrom == nil || detail.Steps[1].Attempts[1].ContinuedFrom.StepID != "first" {
			t.Fatalf("retried attempt ContinuedFrom = %+v", detail.Steps[1].Attempts[1].ContinuedFrom)
		}
		if _, err := os.Stat(filepath.Join(privDir, detail.Steps[0].Attempts[0].ID, "vela-session.json")); err != nil {
			t.Fatalf("first kept folder missing after retry: %v", err)
		}
	})
}
