package desktop

import (
	"io"
	"net/http"
)

// Assets serves the startup page until the frontend bundle is available.
func Assets() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Vela</title></head>
<body><main><h1>Vela</h1></main></body>
</html>`)
	})
	return mux
}
