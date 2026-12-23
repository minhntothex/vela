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
	"sync/atomic"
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

// The loops case runs one workflow twice. mode "stuck" never passes, so the run
// pauses at its limit; any other mode passes in round 2.
const (
	loopsYAML = `version: 1
name: Loop smoke
inputs:
  mode: {type: string, required: true}
steps:
  - id: fix
    type: agent
    agent: claude
    profile: Writer
    prompt: "Fix it. {{ previous.review.outputs.report.content }}"
    timeout: 30s
  - id: review
    type: command
    executable: verdict
    args: ["{{ inputs.mode }}"]
    timeout: 10s
    outputs:
      report: {source: stdout, filename: report.txt, required: true}
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [CHANGES, PASS]}
  - id: after
    type: command
    executable: verdict
    args: [after]
    timeout: 10s
loops:
  - {id: rounds, first: fix, last: review, until: {output: verdict, equals: PASS}, max_rounds: 3}
`
	verdictScript = `#!/bin/sh
if [ "$1" = stuck ]; then
  echo "Findings remain"; echo CHANGES
elif [ -e seen ]; then
  echo "No findings"; echo PASS
else
  : > seen
  echo "Findings remain"; echo CHANGES
fi
`
)

// The question case starts from a profile with sonnet and low, which the run
// dialog changes.
const questionYAML = `version: 1
name: Question smoke
steps:
  - id: build
    type: agent
    agent: claude
    profile: Runner
    prompt: "Build it."
    timeout: 60s
`

// questionCommand makes a question of 4096 bytes, the most Vela asks about, that
// writes one file before many blank lines and another after them.
func questionCommand() string {
	head := "echo before > before.txt\n" + strings.Repeat("\n", 80) + "# "
	tail := "\necho after > after.txt"
	return head + strings.Repeat("x", 4096-len("Run command:\n")-len(head)-len(tail)) + tail
}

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
		if mode == "question" && name == "claude" {
			continue
		}
		if err := os.Symlink(fixture, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "question" {
		build := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-buildvcs=false", "-o", filepath.Join(bin, "claude"), "./testdata/asker")
		build.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("fixture: %v %s", err, out)
		}
		for name, data := range map[string]string{"CLAUDE.md": "Synthetic instructions.\n", "command.txt": questionCommand()} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if mode == "loops" {
		if err := os.WriteFile(filepath.Join(bin, "verdict"), []byte(verdictScript), 0700); err != nil {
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

func TestRenderedLoops(t *testing.T) {
	out, trace, _ := launchSmoke(t, "loops")
	var rendered string
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, "DOM: loops | ") {
			rendered = strings.TrimSpace(line)
		}
	}
	if rendered == "" {
		t.Fatalf("missing loops observation in WebView output:\n%s", out)
	}
	// Two rounds before the pass and three up to the limit, one agent turn each.
	data, err := os.ReadFile(trace)
	fields := strings.Fields(string(data))
	if err != nil || len(fields) != 10 {
		t.Fatalf("unexpected fixture dispatch: %q %v", data, err)
	}
	for i := 0; i < len(fields); i += 2 {
		pid, err := strconv.Atoi(fields[i])
		if fields[i+1] != "claude" || err != nil || pid <= 1 || syscall.Kill(-pid, 0) != syscall.ESRCH {
			t.Fatalf("unexpected or active fixture process: %q", data)
		}
	}
	t.Log("loop editor and preview rendered, one run passed in round 2, one paused at its limit and was continued")
	t.Log(rendered)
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

func TestRenderedQuestion(t *testing.T) {
	// Outside the test's own folders, so that the pictures can be looked at.
	pictures := filepath.Join(os.TempDir(), "vela-smoke-pictures")
	if err := os.RemoveAll(pictures); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pictures, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VELA_SMOKE_PICTURES", pictures)
	out, _, root := launchSmoke(t, "question")
	var rendered string
	for line := range strings.Lines(string(out)) {
		if strings.HasPrefix(line, "DOM: question | ") {
			rendered = strings.TrimSpace(line)
		}
		if strings.HasPrefix(line, "MEASURE: ") {
			t.Log(strings.TrimSpace(line))
		}
	}
	if rendered == "" {
		t.Fatalf("missing question observation in WebView output:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(root, "arguments.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\n--model\nopus\n", "\n--effort\nmax\n", "\n--append-system-prompt-file\n",
		"\n--settings\n", "\n--tools\nRead,Edit,Write,Glob,Grep,Bash\n"} {
		if !strings.Contains("\n"+string(data), want) {
			t.Fatalf("claude was not started with %q:\n%s", want, data)
		}
	}
	// Both sides of the blank lines ran once the user allowed the command.
	for _, name := range []string{"before", "after"} {
		if got, err := os.ReadFile(filepath.Join(root, name+".txt")); err != nil || string(got) != name+"\n" {
			t.Fatalf("the allowed command did not run: %s %v", name, err)
		}
	}
	files, err := filepath.Glob(filepath.Join(pictures, "*.png"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		t.Log("picture " + file)
	}
	t.Log("a model chosen in the dialog was previewed and started, the command was allowed and the run completed")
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
	case "1", "conditions", "loops", "question":
	default:
		log.Fatal("unknown smoke case")
	}
	conditions, loops, question := mode == "conditions", mode == "loops", mode == "question"
	// Set by the test-only confirmation when the limit is continued.
	var continued atomic.Bool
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
	if loops {
		if _, err := service.SaveProfile(ctx, storage.Profile{Name: "Writer", Agent: "claude", Permission: "workspace-write", EditWithoutAsking: true}); err != nil {
			log.Fatal(err)
		}
	}
	if question {
		if _, err := service.SaveProfile(ctx, storage.Profile{Name: "Runner", Agent: "claude", Permission: "run-commands",
			ProjectInstructions: true, Model: "sonnet", Effort: "low"}); err != nil {
			log.Fatal(err)
		}
	}
	runs := management.NewRuns(service, store, func(confirmCtx context.Context, review management.Review, preview management.RunPreview, start bool) bool {
		if question {
			if !start || review.Project.ID != project.ID || len(preview.Steps) != 1 {
				return false
			}
			c := preview.Steps[0].Capabilities
			return c != nil && c.Level == "run-commands" && c.ProjectInstructions && c.Model == "opus" && c.Effort == "max" &&
				c.ChangedForRun && filepath.Dir(preview.Steps[0].Executable) == os.Getenv("PATH") &&
				strings.Contains(confirmMessage(review, preview, start), "chosen for this run")
		}
		if loops {
			// Three rounds of two steps, the limit record and the step after it.
			if !start || review.Project.ID != project.ID || len(preview.Loops) != 1 || len(preview.Steps) != 8 {
				return false
			}
			for _, step := range preview.Steps {
				limit := step.Loop != "" && step.SourceID == ""
				if limit && step.Executable != "" || !limit && filepath.Dir(step.Executable) != os.Getenv("PATH") {
					return false
				}
			}
			if management.ConfirmActionFromContext(confirmCtx).Kind == "continue_limit" {
				continued.Store(true)
			}
			return true
		}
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
		if question {
			id := r.URL.Query().Get("id")
			c, err := db.LoadCheckpoint(ctx, id)
			if err != nil || c.Status != storage.Completed || len(c.Steps) != 1 || c.Steps[0].Status != storage.Completed {
				log.Fatal("unexpected checkpoint of the question run")
			}
			snap, err := db.LoadRunSnapshot(ctx, id)
			record := snap.Frozen.Agents["build"]
			if err != nil || record.Level != "run-commands" || !record.ProjectInstructions ||
				record.Model != "opus" || record.Effort != "max" || !record.Chosen {
				log.Fatal("unexpected record of the question run")
			}
			fmt.Println("DOM:", r.URL.Query().Get("text"))
			w.WriteHeader(http.StatusNoContent)
			go app.Quit()
			return
		}
		if loops {
			passed, err := db.LoadCheckpoint(ctx, r.URL.Query().Get("passed"))
			if err != nil || passed.Status != storage.Completed || len(passed.Steps) != 8 ||
				passed.Steps[2].Status != storage.Completed || passed.Steps[4].Status != storage.Skipped ||
				len(passed.Steps[4].Attempts) != 0 || passed.Steps[6].Status != storage.Skipped ||
				passed.Steps[7].Status != storage.Completed {
				log.Fatal("unexpected checkpoint of the passed loop")
			}
			limit, err := db.LoadCheckpoint(ctx, r.URL.Query().Get("limit"))
			if err != nil || !continued.Load() || limit.Status != storage.Completed || len(limit.Steps) != 8 ||
				limit.Steps[5].Status != storage.Completed || limit.Steps[6].Status != storage.Completed ||
				limit.Steps[7].Status != storage.Completed {
				log.Fatal("unexpected checkpoint of the continued loop")
			}
			fmt.Println("DOM:", r.URL.Query().Get("text"))
			w.WriteHeader(http.StatusNoContent)
			go app.Quit()
			return
		}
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
	mux.HandleFunc("GET /__pause", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	})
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
	if loops {
		yaml, err := json.Marshal(loopsYAML)
		if err != nil {
			log.Fatal(err)
		}
		call = "exerciseLoops(" + string(yaml) + ")"
	}
	if question {
		yaml, err := json.Marshal(questionYAML)
		if err != nil {
			log.Fatal(err)
		}
		call = "exerciseQuestion(" + string(yaml) + ")"
	}
	options.JS = smokeJS + "\n" + call + ".catch(error => fetch('/__failed?phase=' + encodeURIComponent(error.message)))"
	window := app.Window.NewWithOptions(options)
	mux.HandleFunc("GET /__size", func(w http.ResponseWriter, r *http.Request) {
		width, _ := strconv.Atoi(r.URL.Query().Get("width"))
		height, _ := strconv.Atoi(r.URL.Query().Get("height"))
		window.SetSize(width, height)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /__minimum", func(w http.ResponseWriter, r *http.Request) {
		width, height := minimumSize(window.NativeWindow())
		fmt.Printf("MEASURE: the window cannot be dragged below %dx%d\n", width, height)
		if width != 640 || height != 520 {
			log.Fatal("unexpected minimum window size")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /__picture", func(w http.ResponseWriter, r *http.Request) {
		path := filepath.Join(os.Getenv("VELA_SMOKE_PICTURES"), filepath.Base(r.URL.Query().Get("name"))+".png")
		if !takePicture(window.NativeWindow(), path) {
			log.Fatal("no picture of the page")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /__measured", func(w http.ResponseWriter, r *http.Request) {
		fmt.Println("MEASURE:", r.URL.Query().Get("data"))
		w.WriteHeader(http.StatusNoContent)
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
