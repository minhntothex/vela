package desktop

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestAssets(t *testing.T) {
	assets := Assets(fstest.MapFS{
		"index.html":    {Data: []byte("<title>Vela</title>")},
		"assets/app.js": {Data: []byte("export {}")},
	})
	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{"GET", "/", http.StatusOK},
		{"GET", "/assets/app.js", http.StatusOK},
		{"GET", "/missing.js", http.StatusNotFound},
		{"POST", "/", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			assets.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if tc.path == "/assets/app.js" && rec.Body.String() != "export {}" {
				t.Error("missing bundled script")
			}
			if tc.method == "GET" && tc.path == "/" {
				if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
					t.Errorf("unexpected content type %q", got)
				}
				if !strings.Contains(rec.Body.String(), "<title>Vela</title>") {
					t.Error("missing Vela page title")
				}
			}
		})
	}
}
