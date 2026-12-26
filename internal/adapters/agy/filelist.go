package agy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/gitrepo"
)

const (
	maxFileListNames = 2000
	maxFileListBytes = 64 << 10
	// What is collected before sorting. A project with more names is cut unsorted.
	maxCollectedBytes = 4 << 20
	fileListTimeout   = 10 * time.Second
)

var errFileList = errors.New("Vela could not list the project files for Antigravity")

type nameList struct {
	names []string
	bytes int
	cut   bool
}

func (l *nameList) add(name string) {
	if !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return
	}
	if l.bytes += len(name) + 1; l.bytes > maxCollectedBytes {
		l.cut = true
		return
	}
	l.names = append(l.names, name)
}

// projectFileList is the part of the prompt that names the project files, since
// AGY gives a limited agent no tool that lists or searches.
func projectFileList(ctx context.Context, workspace string) (text string, shown int, err error) {
	listCtx, cancel := context.WithTimeout(ctx, fileListTimeout)
	defer cancel()
	var list nameList
	err = gitrepo.Files(listCtx, workspace, list.add)
	// A damaged repository must not end in a list that holds ignored files.
	if errors.Is(err, gitrepo.ErrNotRepository) && !hasGitMarker(workspace) {
		err = list.walk(listCtx, workspace)
	}
	switch {
	case errors.Is(err, executor.ErrCleanup):
		return "", 0, executor.ErrCleanup
	case ctx.Err() != nil:
		return "", 0, ctx.Err()
	case err != nil:
		return "", 0, errFileList
	}

	slices.Sort(list.names)
	var b strings.Builder
	b.WriteString("Project files:")
	for _, name := range slices.Compact(list.names) {
		if _, err := os.Lstat(filepath.Join(workspace, name)); err != nil {
			continue
		}
		if shown == maxFileListNames || b.Len()+1+len(name) > maxFileListBytes {
			list.cut = true
			break
		}
		b.WriteString("\n" + name)
		shown++
	}
	if list.cut {
		fmt.Fprintf(&b, "\nThis list is cut. It shows %d files and the project has more.", shown)
	} else if shown == 0 {
		b.WriteString(" none")
	}
	return b.String(), shown, nil
}

func hasGitMarker(folder string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(folder, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return false
		}
		folder = parent
	}
}

// walk adds the regular files under root. It follows no link and passes over
// folders that cannot be read.
func (l *nameList) walk(ctx context.Context, root string) error {
	found := 0
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil && path == root:
			return err
		case err != nil:
			return nil
		case entry.Name() == ".git" && path != root:
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		case !entry.Type().IsRegular():
			return nil
		}
		if found++; found > maxFileListNames {
			l.cut = true
			return fs.SkipAll
		}
		name, err := filepath.Rel(root, path)
		if err == nil {
			l.add(name)
		}
		return err
	})
}
