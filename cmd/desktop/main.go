package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/minhntothex/vela/frontend"
	"github.com/minhntothex/vela/internal/app"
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
	host := newApp(desktop.Assets(frontend.Assets()), application.NewService(app.New(db)))
	host.Window.NewWithOptions(windowOptions())
	if err := host.Run(); err != nil {
		log.Fatal(err)
	}
}
