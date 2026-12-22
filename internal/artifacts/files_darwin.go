package artifacts

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

var errFileTooLarge = errors.New("artifact exceeds byte limit")

func relativeFile(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00")
}

// Require real directories and files in the app-owned store. Workspace reads
// use os.Root containment and may follow links inside the workspace.
func plainPath(root *os.Root, name string) error {
	prefix := ""
	for part := range strings.SplitSeq(name, "/") {
		if prefix != "" {
			prefix += "/"
		}
		prefix += part
		info, err := root.Lstat(prefix)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("symlink in artifact store")
		}
	}
	return nil
}

func readFile(root *os.Root, name string, limit int64, verify func([]byte, fs.FileInfo) error) ([]byte, error) {
	before, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("artifact source must be a regular file")
	}
	// Nonblocking open prevents a racing replacement with a FIFO from
	// hanging collection before the opened file can be checked.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameFile(before, opened) {
		return nil, errors.New("artifact source changed before read")
	}
	if opened.Size() > limit {
		return nil, errFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("artifact exceeds byte limit")
	}
	after, err := root.Stat(name)
	if err != nil || !sameFile(opened, after) || int64(len(data)) != opened.Size() {
		return nil, errors.New("artifact source changed during read")
	}
	if verify != nil {
		if err := verify(data, opened); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func sameFile(a, b fs.FileInfo) bool {
	return b.Mode().IsRegular() && os.SameFile(a, b) &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}
