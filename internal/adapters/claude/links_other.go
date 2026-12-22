//go:build !unix

package claude

import "os"

// The link count is unavailable here, so no existing file may be changed.
func singleLink(os.FileInfo) bool { return false }
