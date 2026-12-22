//go:build unix

package claude

import (
	"os"
	"syscall"
)

// singleLink reports that no other name reaches the file.
func singleLink(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
