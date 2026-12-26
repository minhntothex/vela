package adapters

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// MaxProjectFile is the maximum size of a project instruction or config file
// that Vela will read into a prompt or private configuration.
const MaxProjectFile = 64 << 10

// ErrProjectFile reports that a workspace file failed link, size, or UTF-8 checks.
var ErrProjectFile = errors.New("unusable project file")

// Access describes how a tool intends to touch a workspace path.
type Access uint8

const (
	// AccessRead reads an existing regular file.
	AccessRead Access = iota + 1
	// AccessReadDir reads an existing regular file or directory.
	AccessReadDir
	// AccessChange modifies an existing regular file with a single hard link.
	AccessChange
	// AccessCreate creates a missing file below real parent directories or
	// overwrites an existing regular file with a single hard link.
	AccessCreate
)

// Target verifies that name resolves inside root without traversing symbolic
// links, parent references, or .git directories, and matches access rules.
func Target(root, name string, access Access) (string, bool) {
	switch access {
	case AccessRead, AccessReadDir, AccessChange, AccessCreate:
	default:
		return "", false
	}
	if !filepath.IsAbs(root) || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
		return "", false
	}
	for _, part := range strings.Split(root+"/"+name, "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", false
		}
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(root, name)
	}
	rel, err := filepath.Rel(root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(root)
	if err != nil || dir != root {
		return "", false
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) && access == AccessCreate {
			return rel, true
		}
		if i == len(parts)-1 {
			if err != nil {
				return "", false
			}
			if info.Mode().IsRegular() {
				if access == AccessChange || access == AccessCreate {
					return rel, SingleLink(info)
				}
				return rel, true
			}
			return rel, info.IsDir() && access == AccessReadDir
		}
		if err != nil || !info.IsDir() {
			return "", false
		}
	}
	return "", false
}

// ProjectFile reads name at the top of workspace. found is false when absent.
// Anything other than a regular single-link UTF-8 file of at most 64 KiB fails.
func ProjectFile(workspace, name string) (data []byte, found bool, err error) {
	path := filepath.Join(workspace, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || !info.Mode().IsRegular() || !SingleLink(info) {
		return nil, false, ErrProjectFile
	}
	file, err := OpenNoFollow(path)
	if err != nil {
		return nil, false, ErrProjectFile
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, false, ErrProjectFile
	}
	data, err = io.ReadAll(io.LimitReader(file, MaxProjectFile+1))
	if err != nil || len(data) > MaxProjectFile || !utf8.Valid(data) {
		return nil, false, ErrProjectFile
	}
	return data, true, nil
}
