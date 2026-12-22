package claude

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// AutoEdit lets Edit and Write run without a question.
type AutoEdit struct {
	// Protected lists the workspace-relative files that still ask.
	Protected []string
}

var instructionFiles = []string{"AGENTS.md", "CLAUDE.md", "AGENTS.override.md", "CLAUDE.local.md"}

// mustAsk reports whether a change to rel, a path that target accepted under
// root, needs an answer. Any doubt asks, and a nil policy always asks.
func (p *AutoEdit) mustAsk(root, rel string) bool {
	if p == nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	parts := strings.Split(rel, "/")
	for _, part := range parts {
		// Some volumes ignore unprintable characters, so such a name can open
		// a file that is spelled differently.
		if strings.HasPrefix(part, ".") || strings.ContainsFunc(part, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return true
		}
	}
	for _, name := range instructionFiles {
		if strings.EqualFold(parts[len(parts)-1], name) {
			return true
		}
	}
	// Text cannot show that two spellings, or a link, name one file, so compare
	// the files themselves too.
	file := filepath.Join(root, rel)
	info, err := os.Stat(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	// An instruction file here or above may be a link to this file.
	for dir := filepath.Dir(file); ; dir = filepath.Dir(dir) {
		for _, name := range instructionFiles {
			if same, _, err := names(filepath.Join(dir, name), info); same || err != nil {
				return true
			}
		}
		if dir == root || dir == filepath.Dir(dir) {
			break
		}
	}
	for _, name := range p.Protected {
		if !filepath.IsLocal(name) || strings.EqualFold(filepath.ToSlash(filepath.Clean(name)), rel) {
			return true
		}
		same, missing, err := names(filepath.Join(root, name), info)
		if same || err != nil {
			return true
		}
		// A protected file that is gone cannot be compared, so a new file may
		// be it under another spelling or through a linked folder.
		if missing && info == nil {
			return true
		}
	}
	return false
}

// names reports whether path is the file in info, which is nil for a file that
// does not exist yet. A link to nothing is an error.
func names(path string, info os.FileInfo) (same, missing bool, err error) {
	other, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, linkErr := os.Lstat(path); !errors.Is(linkErr, fs.ErrNotExist) {
			return false, false, err
		}
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	return info != nil && os.SameFile(info, other), false, nil
}
