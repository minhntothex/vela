//go:build darwin && production && desktop_smoke

package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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

// The conditions case leaves ticket empty. intake would be dispatched as claude
// and check is the only step that may run.
const (
	conditionsLiteral = "zq-compared-literal"
	conditionsYAML    = `version: 1
name: Conditional smoke
inputs:
  ticket: {type: string}
steps:
  - id: intake
    type: agent
    agent: claude
    when: [{ref: inputs.ticket, test: present}]
    prompt: "{{ inputs.ticket }}"
  - id: confirm
    type: approval
    action: Check the module
    target: check
    when: [{ref: inputs.ticket, test: equals, value: ` + conditionsLiteral + `}]
  - id: check
    type: command
    executable: go
    args: [test, -v, ./...]
`
)

// AppKit can terminate the process before Run returns. Require a DOM
// observation from a separate GUI process, even when it exits successfully.
func launchSmoke(t *testing.T, mode string) (out []byte, trace, root string) {
	t.Helper()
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
	trace = filepath.Join(dir, "calls")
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
		"PATH="+bin, "VELA_SMOKE_CHILD="+mode, "VELA_SMOKE_DIR="+dir, "VELA_SMOKE_ROOT="+root,
		"VELA_SCHEDULER_TRACE="+trace, "GOROOT="+runtime.GOROOT(), "GOWORK=off", "GOPROXY=off",
		"GOTOOLCHAIN=local", "CGO_ENABLED=0", "GOFLAGS=-count=1 -buildvcs=false")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native launch: %v\n%s", err, out)
	}
	return out, trace, root
}

func TestRenderedConditions(t *testing.T) {
	out, trace, root := launchSmoke(t, "conditions")
	var rendered string
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, "DOM: conditions | ") {
			rendered = strings.TrimSpace(line)
		}
	}
	if rendered == "" {
		t.Fatalf("missing conditions observation in WebView output:\n%s", out)
	}
	data, err := os.ReadFile(trace)
	fields := strings.Fields(string(data))
	if err != nil || len(fields) != 2 || fields[1] != "go" {
		t.Fatalf("a skipped step was dispatched: %q %v", data, err)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil || pid <= 1 || syscall.Kill(-pid, 0) != syscall.ESRCH {
		t.Fatal("fixture process group may still be active")
	}
	if _, err := os.Stat(filepath.Join(root, "dispatch")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an agent ran: %v", err)
	}
	t.Log("preview showed the skip and bypass, start waited for acknowledgement, run completed, monitor showed both reasons, only check was dispatched")
	t.Log(rendered)
}

func TestRenderedDesktopInfo(t *testing.T) {
	out, trace, root := launchSmoke(t, "1")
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
	mode := os.Getenv("VELA_SMOKE_CHILD")
	switch mode {
	case "":
		os.Exit(m.Run())
	case "1", "conditions":
	default:
		log.Fatal("unknown smoke case")
	}
	conditions := mode == "conditions"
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
		if conditions {
			// Only check may carry a command; intake is skipped and unverified.
			return start && review.Project.ID == project.ID && len(preview.Steps) == 2 &&
				preview.Steps[0].ID == "intake" && preview.Steps[0].Executable == "" &&
				preview.Steps[1].ID == "check" && filepath.Dir(preview.Steps[1].Executable) == os.Getenv("PATH") &&
				len(preview.Bypasses) == 1 && preview.Bypasses[0].Certain &&
				preview.Bypasses[0].GateID == "confirm" && preview.Bypasses[0].TargetID == "check" &&
				strings.Contains(confirmMessage(review, preview, start), "Approval confirm will be bypassed for step check")
		}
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
		if conditions {
			c, err := db.LoadCheckpoint(ctx, r.URL.Query().Get("id"))
			if err != nil || c.Status != storage.Completed || len(c.Steps) != 3 ||
				c.Steps[0].Status != storage.Skipped || len(c.Steps[0].Attempts) != 0 ||
				c.Steps[1].Status != storage.Skipped || len(c.Steps[1].Attempts) != 0 ||
				c.Steps[2].Status != storage.Completed || len(c.Steps[2].Attempts) != 1 ||
				c.Conditions["intake"].Outcome != storage.ConditionOwnFalse ||
				c.Conditions["confirm"].Outcome != storage.ConditionOwnFalse {
				log.Fatal("unexpected conditional checkpoint")
			}
			fmt.Println("DOM:", r.URL.Query().Get("text"))
			w.WriteHeader(http.StatusNoContent)
			go app.Quit()
			return
		}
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
	call := "exercise(" + string(data) + ")"
	if conditions {
		yaml, err := json.Marshal(conditionsYAML)
		if err != nil {
			log.Fatal(err)
		}
		literal, err := json.Marshal(conditionsLiteral)
		if err != nil {
			log.Fatal(err)
		}
		options.Width = 640
		call = "exerciseConditions(" + string(yaml) + ", " + string(literal) + ")"
	}
	options.JS = smokeJS + "\n" + call + ".catch(error => fetch('/__failed?phase=' + encodeURIComponent(error.message)))"
	app.Window.NewWithOptions(options)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
