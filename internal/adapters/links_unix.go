//go:build unix

package adapters

import (
	"os"
	"syscall"
)

// SingleLink reports that no other hard link reaches the file.
func SingleLink(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}

// OpenNoFollow opens path without following a trailing symbolic link and
// without blocking on a FIFO.
func OpenNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
