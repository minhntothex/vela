//go:build darwin && production && desktop_smoke

package main

import (
	"context"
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
	management "github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// AppKit can terminate the process before Run returns. Require a DOM
// observation from a separate GUI process, even when it exits successfully.
func TestRenderedDesktopInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), "VELA_SMOKE_CHILD=1", "VELA_SMOKE_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native launch: %v\n%s", err, out)
	}
	want := fmt.Sprintf("DOM: Vela | Desktop connected · %s/%s", runtime.GOOS, runtime.GOARCH)
	for line := range strings.Lines(string(out)) {
		if strings.TrimSpace(line) == want {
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
	seed, err := service.ImportWorkflow(ctx, string(source))
	if err != nil {
		log.Fatal(err)
	}
	want, err := service.ExportWorkflow(ctx, seed.ID)
	if err != nil {
		log.Fatal(err)
	}
	app := newApp(mux, application.NewService(service))
	mux.HandleFunc("GET /__rendered", func(w http.ResponseWriter, r *http.Request) {
		items, err := service.ListWorkflows(ctx)
		if err != nil || len(items) != 2 || items[1].ID == seed.ID {
			log.Fatal("expected a separate imported workflow")
		}
		got, err := service.ExportWorkflow(ctx, items[1].ID)
		if err != nil || got != want {
			log.Fatal("sample workflow changed in the WebView round trip")
		}
		fmt.Println("DOM:", r.URL.Query().Get("text"))
		w.WriteHeader(http.StatusNoContent)
		go app.Quit()
	})
	options := windowOptions()
	options.JS = `
		(function check(attempt, phase, yaml) {
			const title = document.querySelector('main h1')
			const status = document.querySelector('main [role=status]')
			function visible(el) {
				if (!el) return false
				const rect = el.getBoundingClientRect()
				return rect.width > 0 && rect.height > 0 &&
					el.contains(document.elementFromPoint(rect.x + rect.width/2, rect.y + rect.height/2))
			}
			const button = label => [...document.querySelectorAll('.wf button')].find(el =>
				el.innerText === label || el.getAttribute('aria-label') === label)
			function click(label) {
				const el = button(label)
				if (!visible(el) || el.disabled) return
				el.click()
				phase++
			}
			if (phase === 0) click('Export')
			else if (phase === 1) {
				yaml = document.querySelector('.wf textarea')?.value
				if (yaml) click('Close')
			} else if (phase === 2) click('Import YAML')
			else if (phase === 3) {
				const input = document.querySelector('.wf textarea')
				if (input && !input.readOnly) {
					Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(input, yaml)
					input.dispatchEvent(new Event('input', { bubbles: true }))
					phase++
				}
			} else if (phase === 4) click('Import copy')
			else if (phase === 5) click('Move down')
			else if (phase === 6 && document.querySelector('.wf [role=alert]')?.innerText.includes('before')) click('Move up')
			else if (phase === 7) click('Validate')
			else if (phase === 8 && document.querySelector('.wf header small')?.innerText === 'Valid · Unsaved') click('Save')
			const navigation = [...document.querySelectorAll('main nav button')]
			const ready = phase === 9 && document.querySelector('.wf header small')?.innerText === 'Saved locally' &&
				visible(title) && visible(status) && !status.innerText.startsWith('Connecting') &&
				navigation.length === 6 && navigation.every(visible) &&
				visible(document.querySelector('main [aria-current="step"]')) &&
				visible(document.querySelector('main [aria-label="Step configuration"] h3')) &&
				visible(document.querySelector('main button[aria-controls="output"]'))
			if (attempt < 100 && !ready) {
				setTimeout(check, 100, attempt + 1, phase, yaml)
				return
			}
			const text = ready
				? title.innerText + ' | ' + status.innerText : 'missing visible desktop content'
			fetch('/__rendered?text=' + encodeURIComponent(text))
		})(0, 0, '')
	`
	app.Window.NewWithOptions(options)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
