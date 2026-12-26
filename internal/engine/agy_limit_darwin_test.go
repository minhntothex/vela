package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/agy"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/workflow"
)

type agyLimitTransport struct {
	path       string
	projectDir string
}

func (f *agyLimitTransport) Probe(ctx context.Context, args ...string) (string, []byte, error) {
	cmd := exec.CommandContext(ctx, f.path, args...)
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-limit")
	out, err := cmd.Output()
	return f.path, out, err
}

func (f *agyLimitTransport) Usage(ctx context.Context, cwd string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, f.path, "usage", "--json")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-limit")
	return cmd.Output()
}

func (f *agyLimitTransport) Start(ctx context.Context, req agy.StartRequest) (agy.SessionConn, error) {
	extra := append(slices.Clone(req.ExtraEnv),
		"VELA_FIXTURE_MODE=agy-limit",
		"VELA_FIXTURE_PROJECT="+f.projectDir,
	)
	return process.OpenStdioWithOptions(ctx, f.path, req.Cwd, agy.MaxLineBytes, process.Options{
		InputGrace:       req.InputGrace,
		TermGrace:        req.TermGrace,
		TrackDescendants: true,
		ExtraEnv:         extra,
	}, req.Args...)
}

func TestAGYUsageLimitEndToEnd(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agentcli")
	build := exec.Command("go", "build", "-o", bin, "../../testdata/agentcli")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}

	d := workflow.Definition{
		Version: 1,
		Name:    "agy-limit",
		Inputs:  map[string]workflow.Input{"task": {Type: "string"}},
		Steps: []workflow.Step{
			{ID: "work", Type: workflow.Agent, Agent: "agy", Prompt: "Work on task."},
		},
	}
	r := setupLimit(t, d)
	privDir, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	resolvedRoot, err := filepath.EvalSymlinks(r.root)
	check(t, err)
	tr := &agyLimitTransport{path: bin, projectDir: resolvedRoot}

	r.s.Adapter = func(string, string) executor.Adapter {
		return agy.Adapter{
			Level:      agy.ReadOnly,
			Model:      "gemini-4-hydrogen",
			Effort:     "low",
			PrivateDir: privDir,
			Transport:  tr,
		}
	}

	before := time.Now()
	r.run(t)

	c, detail, summary := r.load(t)
	if c.Status != Paused || c.Uncertain || c.NextStep != 0 || c.Steps[0].Status != Pending {
		t.Fatalf("checkpoint = %+v, want Paused at step 0 Pending", c)
	}
	latest := c.Steps[0].Attempts[len(c.Steps[0].Attempts)-1]
	if latest.Status != Failed || latest.UsageLimit != executor.LimitUsage {
		t.Fatalf("latest attempt = %+v, want Failed with LimitUsage", latest)
	}
	if detail.UsageLimit == nil || detail.UsageLimit.Agent != "agy" || detail.UsageLimit.Kind != executor.LimitUsage || !summary.UsageLimit {
		t.Fatalf("detail.UsageLimit = %+v, summary.UsageLimit = %v", detail.UsageLimit, summary.UsageLimit)
	}
	if detail.UsageLimit.ResetsMS <= before.UnixMilli() {
		t.Fatalf("ResetsMS = %d, want > %d", detail.UsageLimit.ResetsMS, before.UnixMilli())
	}
}
