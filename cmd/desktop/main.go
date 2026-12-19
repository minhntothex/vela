package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/minhntothex/vela/frontend"
	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func newApp(handler http.Handler, services ...application.Service) *application.App {
	return application.New(application.Options{
		Name:   "Vela",
		Assets: application.AssetOptions{Handler: handler},
		Services: append([]application.Service{
			application.NewService(desktop.NewService(func() (string, error) {
				return application.Get().Dialog.OpenFile().CanChooseFiles(false).CanChooseDirectories(true).PromptForSingleSelection()
			})),
		}, services...),
	})
}

func windowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Title:  "Vela",
		Width:  1200,
		Height: 800,
		URL:    "/",
	}
}

func confirmProbe(ctx context.Context, agent, path string) bool {
	response := make(chan bool, 1)
	args := "--version"
	if agent == "claude" {
		args += " and auth status --json"
	}
	dialog := application.Get().Dialog.Question().SetTitle("Check " + agent + " installation?").SetMessage("Only continue if you trust this executable. Vela will run " + args + " using:\n\n" + path)
	dialog.AddButton("Check").OnClick(func() { response <- true })
	dialog.AddButton("Cancel").SetAsCancel().SetAsDefault().OnClick(func() { response <- false })
	dialog.Show()
	select {
	case ok := <-response:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Minute):
		return false
	}
}

func confirmRun(ctx context.Context, review app.Review, preview app.RunPreview, start bool) bool {
	title, action := "Show reviewed files?", "Show preview"
	lines := []string{review.Workflow.Definition.Name, review.Workspace}
	if start {
		title, action = "Start this workflow?", "Start"
		lines = append(lines, "Commands can change files. Agents may send prompts to their provider.")
		for _, step := range preview.Steps {
			argv, _ := json.Marshal(append([]string{step.Executable}, step.Args...))
			lines = append(lines, step.ID+" · "+step.Policy+" "+string(argv))
		}
	} else {
		for _, path := range review.Project.ContextFiles {
			lines = append(lines, "Context · "+path)
		}
		for _, step := range review.Workflow.Definition.Steps {
			if !step.Disabled && step.PromptFile != "" {
				lines = append(lines, "Prompt · "+step.PromptFile)
			}
		}
	}
	message := strings.Join(lines, "\n")
	if len(message) > 8192 {
		return false
	}
	response := make(chan bool, 1)
	dialog := application.Get().Dialog.Question().SetTitle(title).SetMessage(message)
	dialog.AddButton(action).OnClick(func() { response <- true })
	dialog.AddButton("Cancel").SetAsCancel().SetAsDefault().OnClick(func() { response <- false })
	dialog.Show()
	select {
	case ok := <-response:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Minute):
		return false
	}
}

func main() {
	base, err := os.UserConfigDir()
	if err != nil {
		log.Fatal("cannot locate application data")
	}
	db, err := storage.Open(context.Background(), filepath.Join(base, "Vela", "vela.db"))
	if err != nil {
		log.Fatal("cannot open application data")
	}
	defer db.Close()
	management := app.New(db)
	store, err := artifacts.Open(filepath.Join(base, "Vela"), 1<<20)
	if err != nil {
		log.Fatal("cannot open artifact store")
	}
	defer store.Close()
	runs := app.NewRuns(management, store, confirmRun)
	executions := app.NewExecutions(management, store, nil)
	app.AttachExecutionHub(runs, executions)
	host := newApp(desktop.Assets(frontend.Assets()), application.NewService(management), application.NewService(app.NewLocal(management, confirmProbe)), application.NewService(runs), application.NewService(executions))
	eventsSub := app.SubscribeAllRuns(executions)
	go func() {
		for batch := range eventsSub.C() {
			host.Event.Emit("vela:execution:batch", batch)
		}
	}()
	host.OnShutdown(func() {
		app.ShutdownRuns(runs)
		app.ShutdownExecutions(executions)
	})
	host.Window.NewWithOptions(windowOptions())
	if err := host.Run(); err != nil {
		log.Fatal(err)
	}
}
