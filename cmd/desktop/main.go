package main

import (
	"log"
	"net/http"

	"github.com/minhntothex/vela/frontend"
	"github.com/minhntothex/vela/internal/desktop"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func newApp(handler http.Handler) *application.App {
	return application.New(application.Options{
		Name:   "Vela",
		Assets: application.AssetOptions{Handler: handler},
		Services: []application.Service{
			application.NewService(&desktop.Service{}),
		},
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
	app := newApp(desktop.Assets(frontend.Assets()))
	app.Window.NewWithOptions(windowOptions())
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
