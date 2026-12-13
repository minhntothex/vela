package main

import (
	"log"

	"github.com/minhntothex/vela/internal/desktop"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func main() {
	app := application.New(application.Options{
		Name:   "Vela",
		Assets: application.AssetOptions{Handler: desktop.Assets()},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "Vela",
		Width:  1200,
		Height: 800,
		URL:    "/",
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
