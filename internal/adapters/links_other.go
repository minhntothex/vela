//go:build !unix

package adapters

import "os"

// SingleLink reports false where link counts are unavailable, refusing edits
// to existing files.
func SingleLink(os.FileInfo) bool { return false }

// OpenNoFollow falls back to os.Open on platforms without O_NOFOLLOW.
func OpenNoFollow(path string) (*os.File, error) { return os.Open(path) }
