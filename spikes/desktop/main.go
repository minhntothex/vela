package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func discover(name string) string {
	_, err := exec.LookPath(name)
	switch {
	case err == nil:
		return "found"
	case errors.Is(err, exec.ErrNotFound):
		return "missing"
	default:
		return "lookup failed"
	}
}

// Finder and Explorer launches have no terminal to capture the result.
func saveReport(line string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" {
		// Write alongside the .app without modifying the bundle.
		dir = filepath.Join(dir, "../../..")
	}
	f, err := os.CreateTemp(dir, "launch-*.txt")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Close())
}

func main() {
	start := time.Now()
	status := fmt.Sprintf("PID %d · codex %s · claude %s", os.Getpid(), discover("codex"), discover("claude"))
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, page, status)
	})
	app := application.New(application.Options{
		Name:   "Vela Probe",
		Assets: application.AssetOptions{Handler: mux},
	})
	ready := sync.OnceValue(func() string {
		elapsed := fmt.Sprintf("%d ms", time.Since(start).Milliseconds())
		if err := saveReport(status + " · ready " + elapsed); err != nil {
			elapsed += " (could not save report)"
		}
		if slices.Contains(os.Args[1:], "--quick") {
			time.AfterFunc(time.Second, app.Quit)
		}
		return elapsed
	})
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, ready())
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "Vela Probe", Width: 520, Height: 260, URL: "/",
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

const page = `<!doctype html>
<meta charset="utf-8">
<title>Vela Probe</title>
<style>body { margin: 2rem; font: 16px system-ui; color: #142c38 }</style>
<h1>Vela desktop probe</h1>
<p>%s</p>
<p id="timing">Waiting for the first frame…</p>
<script>
requestAnimationFrame(() => requestAnimationFrame(async () => {
  const timing = document.getElementById("timing")
  try {
    const response = await fetch("/ready")
    if (!response.ok) throw Error()
    timing.textContent = "Ready in " + await response.text()
  } catch {
    timing.textContent = "Startup measurement failed"
  }
}))
</script>`
