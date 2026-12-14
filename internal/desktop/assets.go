package desktop

import (
	"io/fs"
	"net/http"
)

func Assets(bundle fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(bundle))
	return mux
}
