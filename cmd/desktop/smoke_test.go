//go:build darwin && production && desktop_smoke

package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/frontend"
	"github.com/minhntothex/vela/internal/desktop"
)

// AppKit can terminate the process before Run returns. Require a DOM
// observation from a separate GUI process, even when it exits successfully.
func TestRenderedDesktopInfo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), "VELA_SMOKE_CHILD=1")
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
	app := newApp(mux)
	mux.HandleFunc("GET /__rendered", func(w http.ResponseWriter, r *http.Request) {
		fmt.Println("DOM:", r.URL.Query().Get("text"))
		w.WriteHeader(http.StatusNoContent)
		go app.Quit()
	})
	options := windowOptions()
	options.JS = `
		(function check(attempt) {
			const title = document.querySelector('main h1')
			const status = document.querySelector('main [role=status]')
			if (attempt < 100 && (!title?.getClientRects().length || !status?.getClientRects().length ||
				status.innerText.startsWith('Connecting'))) {
				setTimeout(check, 100, attempt + 1)
				return
			}
			const text = title?.getClientRects().length && status?.getClientRects().length
				? title.innerText + ' | ' + status.innerText : 'missing visible desktop content'
			fetch('/__rendered?text=' + encodeURIComponent(text))
		})(0)
	`
	app.Window.NewWithOptions(options)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
