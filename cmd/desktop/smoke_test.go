//go:build darwin && production && desktop_smoke

package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/minhntothex/vela/frontend"
	management "github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed smoke.js
var smokeJS string

// AppKit can terminate the process before Run returns. Require a DOM
// observation from a separate GUI process, even when it exits successfully.
func TestRenderedDesktopInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	dir, bin, root := t.TempDir(), t.TempDir(), t.TempDir()
	fixture := filepath.Join(bin, "fixture")
	build := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-buildvcs=false", "-o", fixture, "../../testdata/scheduler")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	for _, name := range []string{"claude", "codex", "go", "git"} {
		if err := os.Symlink(fixture, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	trace := filepath.Join(dir, "calls")
	for path, data := range map[string]string{
		trace:                                 "",
		filepath.Join(root, "go.mod"):         "module example.org/sample\n\ngo 1.24\n",
		filepath.Join(root, "sample_test.go"): "package sample\nimport \"testing\"\nfunc TestSynthetic(t *testing.T) {}\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(),
		"PATH="+bin, "VELA_SMOKE_CHILD=1", "VELA_SMOKE_DIR="+dir, "VELA_SMOKE_ROOT="+root,
		"VELA_SCHEDULER_TRACE="+trace, "GOROOT="+runtime.GOROOT(), "GOWORK=off", "GOPROXY=off",
		"GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOFLAGS=-count=1 -buildvcs=false")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native launch: %v\n%s", err, out)
	}
	want := fmt.Sprintf("DOM: Vela | Desktop connected · %s/%s", runtime.GOOS, runtime.GOARCH)
	for line := range strings.Lines(string(out)) {
		if strings.TrimSpace(line) == want {
			data, err := os.ReadFile(trace)
			fields := strings.Fields(string(data))
			if err != nil || len(fields) != 8 || fields[1] != "claude" || fields[3] != "codex" || fields[5] != "go" || fields[7] != "claude" {
				t.Fatal("unexpected fixture dispatch")
			}
			for i := 0; i < len(fields); i += 2 {
				pid, err := strconv.Atoi(fields[i])
				if err != nil || pid <= 1 || syscall.Kill(-pid, 0) != syscall.ESRCH {
					t.Fatal("fixture process group may still be active")
				}
			}
			for name, wantText := range map[string]string{"implement.txt": "Implement the following plan with tests. Do not commit or push.\n\ufeff  Plan π\r\n{{ inputs.task }}\r\n\n", "dispatch": "plan\nimplement\nreview\n"} {
				got, err := os.ReadFile(filepath.Join(root, name))
				if err != nil || string(got) != wantText {
					t.Fatalf("handoff mismatch in %s", name)
				}
			}
			review, err := os.ReadFile(filepath.Join(root, "review.txt"))
			if err != nil || !bytes.Contains(review, []byte("PASS: TestSynthetic")) {
				t.Fatal("test evidence missing from review")
			}
			t.Log("UI sample matched YAML before and after import, exact plan handoff, test output reached review, awaiting approval, no summary dispatch")
			t.Log(want)
			return
		}
	}
	t.Fatalf("missing %q in WebView output:\n%s", want, out)
}

func TestMain(m *testing.M) {
	if os.Getenv("VELA_SMOKE_CHILD") != "1" {
		os.Exit(m.Run())
	}
	runtime.LockOSThread()
	mux := http.NewServeMux()
	mux.Handle("/", desktop.Assets(frontend.Assets()))
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(os.Getenv("VELA_SMOKE_DIR"), "smoke.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	service := management.New(db)
	source, err := os.ReadFile("../../docs/examples/feature.yaml")
	if err != nil {
		log.Fatal(err)
	}
	sample, err := workflow.Parse(bytes.NewReader(source))
	if err != nil {
		log.Fatal(err)
	}
	want, err := workflow.Marshal(sample)
	if err != nil {
		log.Fatal(err)
	}
	project, err := service.SaveProject(ctx, storage.Project{Name: "Synthetic", Root: os.Getenv("VELA_SMOKE_ROOT")})
	if err != nil || service.SelectProject(ctx, project.ID) != nil {
		log.Fatal("cannot select disposable workspace")
	}
	store, err := artifacts.Open(os.Getenv("VELA_SMOKE_DIR"), 1<<20)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	runs := management.NewRuns(service, store, func(_ context.Context, review management.Review, preview management.RunPreview, start bool) bool {
		if !start || review.Project.ID != project.ID || len(preview.Steps) != 5 {
			return false
		}
		for _, step := range preview.Steps {
			if filepath.Dir(step.Executable) != os.Getenv("PATH") {
				return false
			}
		}
		return true
	})
	executions := management.NewExecutions(service, store, nil)
	management.AttachExecutionHub(runs, executions)
	app := newApp(mux, application.NewService(service), application.NewService(runs), application.NewService(executions))
	batches := management.SubscribeAllRuns(executions)
	go func() {
		for batch := range batches.C() {
			app.Event.Emit("vela:execution:batch", batch)
		}
	}()
	mux.HandleFunc("GET /__rendered", func(w http.ResponseWriter, r *http.Request) {
		items, err := service.ListWorkflows(ctx)
		if err != nil || len(items) != 2 || items[1].ID == items[0].ID {
			log.Fatal("expected a separate imported workflow")
		}
		for _, item := range items {
			got, err := service.ExportWorkflow(ctx, item.ID)
			if err != nil || got != string(want) {
				log.Fatal("sample workflow changed in the WebView round trip")
			}
		}
		c, err := db.LoadCheckpoint(ctx, r.URL.Query().Get("id"))
		if err != nil || c.Status != storage.AwaitingApproval || c.WorkflowVersionID != items[1].VersionID || c.NextStep != 4 || len(c.Steps) != 6 || len(c.Steps[5].Attempts) != 0 || len(c.Artifacts) != 3 {
			log.Fatal("unexpected approval checkpoint")
		}
		fmt.Println("DOM:", r.URL.Query().Get("text"))
		w.WriteHeader(http.StatusNoContent)
		go app.Quit()
	})
	options := windowOptions()
	data, err := json.Marshal(sample)
	if err != nil {
		log.Fatal(err)
	}
	mux.HandleFunc("GET /__failed", func(w http.ResponseWriter, r *http.Request) {
		log.Fatal("smoke failed at ", r.URL.Query().Get("phase"))
	})
	options.JS = smokeJS + "\nexercise(" + string(data) + ").catch(error => fetch('/__failed?phase=' + encodeURIComponent(error.message)))"
	app.Window.NewWithOptions(options)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
