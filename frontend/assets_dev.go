//go:build !production

package frontend

import (
	"io/fs"
	"os"
)

// Development runs from the repository root and reads the last Vite build.
func Assets() fs.FS {
	return os.DirFS("frontend/dist")
}
