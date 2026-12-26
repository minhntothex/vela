package agy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
)

const (
	sessionMetaFile     = "vela-session.json"
	maxSessionMetaBytes = 16 << 10
	maxCopyFiles        = 20000
	maxCopyBytes        = 512 << 20
	copyChunkBytes      = 32 << 10
)

var (
	errCopyTooLarge = errors.New("The earlier Antigravity session folder is too large to copy")
	errSaveSession  = errors.New("Vela could not save the Antigravity session")
)

type savedSession struct {
	Session string `json:"session"`
	Version string `json:"version"`
}

func readSavedSession(baseDir, fromID string) (string, error) {
	baseRoot, err := os.OpenRoot(baseDir)
	if err != nil {
		return "", executor.ErrSessionUnavailable
	}
	defer baseRoot.Close()

	info, err := baseRoot.Lstat(fromID)
	if err != nil || !info.IsDir() {
		return "", executor.ErrSessionUnavailable
	}
	srcRoot, err := baseRoot.OpenRoot(fromID)
	if err != nil {
		return "", executor.ErrSessionUnavailable
	}
	defer srcRoot.Close()

	metaInfo, err := srcRoot.Lstat(sessionMetaFile)
	if err != nil || !metaInfo.Mode().IsRegular() || metaInfo.Size() > maxSessionMetaBytes {
		return "", executor.ErrSessionUnavailable
	}
	f, err := srcRoot.Open(sessionMetaFile)
	if err != nil {
		return "", executor.ErrSessionUnavailable
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxSessionMetaBytes+1))
	if err != nil || len(raw) > maxSessionMetaBytes {
		return "", executor.ErrSessionUnavailable
	}
	var meta savedSession
	if json.Unmarshal(raw, &meta) != nil {
		return "", executor.ErrSessionUnavailable
	}
	if strings.TrimSpace(meta.Session) == "" || meta.Version != TestedVersion {
		return "", executor.ErrSessionUnavailable
	}
	return meta.Session, nil
}

func saveKeptSession(privateDir, cwd, sessionID string) error {
	if err := os.RemoveAll(filepath.Join(privateDir, "tmp")); err != nil {
		return errSaveSession
	}
	if err := os.RemoveAll(cwd); err != nil {
		return errSaveSession
	}
	raw, err := json.Marshal(savedSession{
		Session: sessionID,
		Version: TestedVersion,
	})
	if err != nil {
		return errSaveSession
	}
	root, err := os.OpenRoot(privateDir)
	if err != nil {
		return errSaveSession
	}
	defer root.Close()

	f, err := root.OpenFile(sessionMetaFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return errSaveSession
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return errSaveSession
	}
	if err := f.Close(); err != nil {
		return errSaveSession
	}
	return nil
}

func skipContinuedPath(rel string) bool {
	switch rel {
	case "config", "cwd", "tmp", sessionMetaFile, "antigravity-cli/settings.json":
		return true
	}
	return false
}

// prepareContinuedPrivateDir validates the earlier attempt folder, copies its
// session state (excluding config, settings.json, cwd, tmp, vela-session.json,
// and any non-regular/non-dir entries) through os.Root into a new attempt
// folder, and writes the new step's settings and agent definition.
func prepareContinuedPrivateDir(
	ctx context.Context,
	baseDir, fromID, attemptID, workspace string,
	level Level,
	allowQuestions bool,
) (dir, cwd, fromSession string, err error) {
	if baseDir == "" || !filepath.IsAbs(baseDir) {
		return "", "", "", errors.New("AGY requires an explicit private directory")
	}
	if !validAttemptDirName(attemptID) {
		return "", "", "", errors.New("AGY requires a plain attempt ID")
	}
	fromSession, err = readSavedSession(baseDir, fromID)
	if err != nil {
		return "", "", "", err
	}

	targetDir, err := createPrivateDir(baseDir, attemptID)
	if err != nil {
		return "", "", "", err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(targetDir)
		}
	}()

	baseRoot, err := os.OpenRoot(baseDir)
	if err != nil {
		return "", "", "", executor.ErrSessionUnavailable
	}
	defer baseRoot.Close()

	srcRoot, err := baseRoot.OpenRoot(fromID)
	if err != nil {
		return "", "", "", executor.ErrSessionUnavailable
	}
	defer srcRoot.Close()

	dstRoot, err := baseRoot.OpenRoot(attemptID)
	if err != nil {
		return "", "", "", errPrivateDir
	}
	defer dstRoot.Close()

	var copiedFiles int
	var copiedBytes int64
	buf := make([]byte, copyChunkBytes)

	var copyDir func(relDir string) error
	copyDir = func(relDir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		openPath := "."
		if relDir != "" {
			openPath = relDir
		}
		d, err := srcRoot.Open(openPath)
		if err != nil {
			return executor.ErrSessionUnavailable
		}
		entries, readErr := d.ReadDir(-1)
		_ = d.Close()
		if readErr != nil {
			return executor.ErrSessionUnavailable
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Name()
			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			if skipContinuedPath(rel) {
				continue
			}
			info, err := srcRoot.Lstat(rel)
			if err != nil {
				return executor.ErrSessionUnavailable
			}
			mode := info.Mode()
			if mode&fs.ModeSymlink != 0 {
				continue
			}
			if mode.IsDir() {
				if err := dstRoot.Mkdir(rel, 0o700); err != nil {
					return errPrivateDir
				}
				if err := copyDir(rel); err != nil {
					return err
				}
				continue
			}
			if !mode.IsRegular() {
				continue
			}
			copiedFiles++
			if copiedFiles > maxCopyFiles {
				return errCopyTooLarge
			}
			if copiedBytes+info.Size() > maxCopyBytes {
				return errCopyTooLarge
			}
			if err := copyRegularFile(ctx, srcRoot, dstRoot, rel, buf, &copiedBytes); err != nil {
				return err
			}
		}
		return nil
	}

	if err := copyDir(""); err != nil {
		return "", "", "", err
	}

	cwd, err = writePrivateConfig(targetDir, workspace, level, allowQuestions)
	if err != nil {
		return "", "", "", err
	}
	cleanupOnErr = false
	return targetDir, cwd, fromSession, nil
}

func copyRegularFile(ctx context.Context, srcRoot, dstRoot *os.Root, rel string, buf []byte, total *int64) error {
	src, err := srcRoot.Open(rel)
	if err != nil {
		return executor.ErrSessionUnavailable
	}
	defer src.Close()

	dst, err := dstRoot.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return errPrivateDir
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = dst.Close()
			return err
		}
		n, rErr := src.Read(buf)
		if n > 0 {
			*total += int64(n)
			if *total > maxCopyBytes {
				_ = dst.Close()
				return errCopyTooLarge
			}
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				_ = dst.Close()
				return errPrivateDir
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = dst.Close()
			return executor.ErrSessionUnavailable
		}
	}
	if err := dst.Close(); err != nil {
		return errPrivateDir
	}
	return nil
}
