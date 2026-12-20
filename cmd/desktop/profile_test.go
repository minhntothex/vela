//go:build darwin && production && desktop_profile && !desktop_smoke

package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/frontend"
	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed profile_test.js
var profileJS string

func TestNativeProfile(t *testing.T) {
	if os.Getenv("VELA_PERF") != "1" {
		t.Skip("set VELA_PERF=1 to launch the native profile")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "profile-child")
	cmd.Dir = dir
	cmd.Env = []string{"VELA_PERF=1", "HOME=" + dir, "PATH=" + dir, "TMPDIR=" + dir}
	cmd.Env = append(cmd.Env, fmt.Sprintf("VELA_START_MS=%d", time.Now().UnixMilli()))
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "M7.2 complete {") {
		t.Fatalf("incomplete native profile (%v, %v)\n%s", err, ctx.Err(), out)
	}
	t.Logf("\n%s", out)
}

func TestMain(m *testing.M) {
	if len(os.Args) != 2 || os.Args[1] != "profile-child" || os.Getenv("VELA_PERF") != "1" {
		os.Exit(m.Run())
	}
	runtime.LockOSThread()
	ctx := context.Background()
	dir := os.Getenv("HOME")
	db, err := storage.Open(ctx, filepath.Join(dir, "profile.db"))
	requireProfile(err)
	defer db.Close()
	store, err := artifacts.Open(dir, 1<<20)
	requireProfile(err)
	defer store.Close()
	service := app.New(db)
	hub := events.NewHub(events.HubConfig{})
	defer hub.Close()
	executions := app.NewExecutions(service, store, hub)
	mux := http.NewServeMux()
	mux.Handle("/", desktop.Assets(frontend.Assets()))
	host := newApp(mux, application.NewService(service), application.NewService(executions))
	key := executor.AttemptKey{RunID: "profile", StepID: "build", AttemptID: "attempt"}
	sub := hub.Subscribe(key.RunID)
	go func() {
		for batch := range sub.C() {
			host.Event.Emit("vela:execution:batch", batch)
		}
	}()
	writer, err := store.OpenLogWriter(key, artifacts.LogWriterOptions{
		OnEntry: func(e artifacts.LogEntry) {
			if e.Seq > 99800 {
				hub.PublishLog(events.LogChunk{
					RunID: key.RunID, StepID: key.StepID, AttemptID: key.AttemptID,
					Seq: e.Seq, Timestamp: e.Timestamp, Stream: e.Stream, Text: e.Text,
					Offset: e.Offset, EndOffset: e.EndOffset, Truncated: e.Truncated,
				})
			}
		},
	})
	requireProfile(err)
	defer writer.Close()
	mux.HandleFunc("GET /__seed", func(w http.ResponseWriter, r *http.Request) {
		_, err := db.PutProject(ctx, storage.Project{Name: "Synthetic", Root: dir, WorkingDirectory: "."})
		requireProfile(err)
		def := workflow.Definition{Version: 1, Name: "Profile", Steps: []workflow.Step{
			{ID: key.StepID, Type: workflow.Command, Executable: "fixture"},
		}}
		requireProfile(db.SaveWorkflowVersion(ctx, storage.WorkflowVersion{ID: "v1", WorkflowID: "wf", Definition: def}))
		_, err = db.CreateRunSnapshot(ctx, key.RunID, "v1", dir, nil)
		requireProfile(err)
		_, err = db.StartRun(ctx, key.RunID)
		requireProfile(err)
		requireProfile(db.BeginAttempt(ctx, key))
		for i := 1; i <= 99800; i++ {
			requireProfile(writer.WriteEntry("stdout", fmt.Sprintf("line=%06d status=ok payload=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", i)))
		}
		requireProfile(writer.Flush())
		fmt.Fprint(w, os.Getenv("VELA_START_MS"))
	})
	mux.HandleFunc("GET /__stream", func(w http.ResponseWriter, r *http.Request) {
		for i := 1; i <= 200; i++ {
			line := fmt.Sprintf("T_EMIT=%d seq=%d\n", time.Now().UnixMilli(), i)
			requireProfile(writer.WriteChunk("stdout", []byte(line)))
			time.Sleep(50 * time.Millisecond)
		}
		requireProfile(writer.Close())
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /__result", func(w http.ResponseWriter, r *http.Request) {
		fmt.Println("M7.2", r.URL.Query().Get("report"))
		w.WriteHeader(http.StatusNoContent)
		go host.Quit()
	})
	options := windowOptions()
	options.JS = profileJS
	host.Window.NewWithOptions(options)
	requireProfile(host.Run())
}

func requireProfile(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
