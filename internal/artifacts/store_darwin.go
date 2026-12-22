// Package artifacts collects and verifies immutable output from one attempt.
package artifacts

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

type Metadata struct {
	Key      executor.AttemptKey
	Name     string
	Source   workflow.OutputSource
	Filename string
	Size     int64
	SHA256   [sha256.Size]byte
}

type Text struct {
	Value     string
	Truncated bool
}

type Input struct {
	FinalResponse Text
	Stdout        Text
	StepType      workflow.StepType
}

// OutputError identifies a deterministic output validation failure.
type OutputError string

const (
	OutputMissing        OutputError = "missing output"
	OutputEmpty          OutputError = "empty output"
	OutputTruncated      OutputError = "truncated output"
	OutputTooLarge       OutputError = "output too large"
	OutputUnchanged      OutputError = "unchanged output"
	OutputInvalidVerdict OutputError = "invalid verdict"
)

func (e OutputError) Error() string { return string(e) }

// OutputFailure matches only exact output errors, never wrapped or joined errors.
func OutputFailure(err error) (string, bool) {
	e, ok := err.(OutputError)
	if ok {
		switch e {
		case OutputMissing, OutputEmpty, OutputTruncated, OutputTooLarge, OutputUnchanged, OutputInvalidVerdict:
			return e.Error(), true
		}
	}
	return "", false
}

// Store owns a handle to an existing, app-controlled data directory.
type Store struct {
	root  *os.Root
	limit int64
}

func Open(dir string, maxBytes int64) (*Store, error) {
	if !filepath.IsAbs(dir) || maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return nil, errors.New("artifact store requires an absolute directory and a positive byte limit")
	}
	// Resolve symlinks before joining any filenames. Lexical cleaning
	// would change the meaning of a parent component after a symlink.
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	return &Store{root: root, limit: maxBytes}, nil
}

func (s *Store) Close() error { return s.root.Close() }

// Limit is the largest artifact the store accepts, in bytes.
func (s *Store) Limit() int64 { return s.limit }

// Capture retains the pre-dispatch workspace handle and hashes. Close it
// after publishing or when the attempt fails.
type Capture struct {
	store     *Store
	key       executor.AttemptKey
	outputs   map[string]workflow.Output
	workspace *os.Root
	baseline  map[string][sha256.Size]byte
}

// Begin freezes output declarations and snapshots existing file contents
// before dispatch. An absent file is expected when the attempt will create it.
func (s *Store) Begin(attempt executor.Attempt, outputs map[string]workflow.Output) (*Capture, error) {
	if !validKey(attempt.Key) || !filepath.IsAbs(attempt.Workspace) {
		return nil, errors.New("artifact capture requires an attempt identity and absolute workspace")
	}
	if err := validateOutputs(outputs); err != nil {
		return nil, err
	}
	c := &Capture{
		store: s, key: attempt.Key, outputs: maps.Clone(outputs),
		baseline: make(map[string][sha256.Size]byte),
	}
	for name, out := range c.outputs {
		out.Values = slices.Clone(out.Values)
		c.outputs[name] = out
		if out.Source != workflow.File {
			continue
		}
		if c.workspace == nil {
			root, err := os.OpenRoot(attempt.Workspace)
			if err != nil {
				return nil, err
			}
			c.workspace = root
		}
		data, err := readFile(c.workspace, out.Path, s.limit, nil)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("snapshot output %q: %w", name, err)
		}
		c.baseline[name] = sha256.Sum256(data)
	}
	return c, nil
}

func (c *Capture) Close() error {
	if c.workspace != nil {
		return c.workspace.Close()
	}
	return nil
}

// Publish validates the outputs of a successfully completed attempt and
// exposes the whole batch with one rename. The caller persists the returned
// metadata only after success. A published attempt cannot be overwritten.
func (c *Capture) Publish(input Input) (metadata []Metadata, err error) {
	if len(c.outputs) == 0 {
		return nil, nil
	}
	root := c.store.root
	parent := path.Dir(attemptDir(c.key))
	if err := makeDirs(root, parent); err != nil {
		return nil, err
	}
	dest := attemptDir(c.key)
	if _, err := root.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("attempt artifacts already exist")
	}
	stage := path.Join(parent, ".stage-"+rand.Text())
	if err := root.Mkdir(stage, 0700); err != nil {
		return nil, err
	}
	defer func() {
		if cleanupErr := root.RemoveAll(stage); cleanupErr != nil {
			metadata = nil
			err = errors.Join(err, fmt.Errorf("remove staging artifacts: %w", cleanupErr))
		}
	}()
	staging, err := root.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := staging.Close(); closeErr != nil {
			metadata = nil
			err = errors.Join(err, fmt.Errorf("close staging artifacts: %w", closeErr))
		}
	}()

	for _, name := range slices.Sorted(maps.Keys(c.outputs)) {
		out := c.outputs[name]
		data, err := c.content(name, out, input)
		if err != nil {
			if _, ok := err.(OutputError); ok {
				return nil, err
			}
			return nil, fmt.Errorf("output %q: %w", name, err)
		}
		if data == nil {
			continue
		}
		if err := staging.MkdirAll(path.Dir(out.Filename), 0700); err != nil {
			return nil, err
		}
		if err := writeNew(staging, out.Filename, data); err != nil {
			return nil, err
		}
		metadata = append(metadata, Metadata{
			Key: c.key, Name: name, Source: out.Source, Filename: out.Filename,
			Size: int64(len(data)), SHA256: sha256.Sum256(data),
		})
	}
	// An absent optional batch has no files or references to publish.
	if len(metadata) == 0 {
		return nil, nil
	}
	// Both directories are siblings. A competing publication leaves a
	// nonempty destination, which rename cannot replace.
	if err := root.Rename(stage, dest); err != nil {
		return nil, err
	}
	return metadata, nil
}

func (c *Capture) content(name string, out workflow.Output, input Input) ([]byte, error) {
	var data []byte
	if out.Source == workflow.File {
		var err error
		data, err = readFile(c.workspace, out.Path, c.store.limit, nil)
		if err == errFileTooLarge {
			return nil, OutputTooLarge
		}
		if errors.Is(err, fs.ErrNotExist) && !out.Required {
			return nil, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, OutputMissing
		}
		if err != nil {
			return nil, err
		}
		if old, exists := c.baseline[name]; exists && old == sha256.Sum256(data) {
			return nil, OutputUnchanged
		}
	} else {
		var text Text
		switch {
		case out.Source == workflow.FinalResponse, out.Source == workflow.FinalLine && input.StepType == workflow.Agent:
			text = input.FinalResponse
		case out.Source == workflow.Stdout, out.Source == workflow.FinalLine && input.StepType == workflow.Command:
			text = input.Stdout
		default:
			return nil, errors.New("artifact source does not match the step")
		}
		if text.Truncated {
			return nil, OutputTruncated
		}
		if out.Source == workflow.FinalLine {
			// Trimmed first, the text ends with its last nonblank line.
			rest := strings.TrimSpace(text.Value)
			text.Value = strings.TrimSpace(rest[strings.LastIndexByte(rest, '\n')+1:])
			if text.Value != "" && !slices.Contains(out.Values, text.Value) {
				return nil, OutputInvalidVerdict
			}
		}
		if int64(len(text.Value)) > c.store.limit {
			return nil, OutputTooLarge
		}
		data = []byte(text.Value)
	}
	if out.Required && len(bytes.TrimSpace(data)) == 0 {
		return nil, OutputEmpty
	}
	if len(data) == 0 && !out.Required {
		return nil, nil
	}
	return data, nil
}

// Read verifies the stored size and hash against metadata before returning bytes.
// Missing files, symlinks and mismatches are errors.
func (s *Store) Read(meta Metadata) ([]byte, error) {
	return s.verify(meta, nil)
}

func (s *Store) verify(meta Metadata, checkPath func(string, fs.FileInfo) error) ([]byte, error) {
	if !validKey(meta.Key) || meta.Name == "" || !relativeFile(meta.Filename) ||
		meta.Size <= 0 || meta.Size > s.limit {
		return nil, errors.New("invalid artifact metadata")
	}
	name := path.Join(attemptDir(meta.Key), meta.Filename)
	if err := plainPath(s.root, name); err != nil {
		return nil, err
	}
	return readFile(s.root, name, meta.Size, func(data []byte, verified fs.FileInfo) error {
		if int64(len(data)) != meta.Size || sha256.Sum256(data) != meta.SHA256 {
			return errors.New("artifact size or hash mismatch")
		}
		if checkPath != nil {
			return checkPath(name, verified)
		}
		return nil
	})
}

// Path verifies that the absolute filename identifies the artifact just read
// through the rooted handle. The caller must account for changes after return.
func (s *Store) Path(meta Metadata) (string, error) {
	var absolute string
	_, err := s.verify(meta, func(relative string, verified fs.FileInfo) error {
		name := filepath.Join(s.root.Name(), relative)
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil {
			return err
		}
		if resolved != name {
			return errors.New("symlink in artifact path")
		}
		named, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if !sameFile(verified, named) {
			return errors.New("artifact path does not identify the verified file")
		}
		absolute = name
		return nil
	})
	return absolute, err
}

func validKey(key executor.AttemptKey) bool {
	return strings.TrimSpace(key.RunID) != "" && strings.TrimSpace(key.StepID) != "" &&
		strings.TrimSpace(key.AttemptID) != ""
}

func attemptDir(key executor.AttemptKey) string {
	// Fixed lowercase names prevent IDs from aliasing by case or containing
	// path separators on case-insensitive volumes.
	id := func(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }
	return path.Join("runs", id(key.RunID), "steps", id(key.StepID), id(key.AttemptID), "artifacts")
}

func validateOutputs(outputs map[string]workflow.Output) error {
	seen := make(map[string]bool, len(outputs))
	for name, out := range outputs {
		if strings.TrimSpace(name) == "" || !relativeFile(out.Filename) || seen[out.Filename] {
			return errors.New("artifact outputs require names and unique relative filenames")
		}
		seen[out.Filename] = true
		switch out.Source {
		case workflow.FinalResponse, workflow.Stdout, workflow.FinalLine:
			if out.Path != "" {
				return errors.New("only file outputs may specify a workspace path")
			}
		case workflow.File:
			if !relativeFile(out.Path) {
				return errors.New("file output requires a relative workspace path")
			}
		default:
			return errors.New("invalid artifact source")
		}
	}
	return nil
}

func makeDirs(root *os.Root, name string) error {
	prefix := ""
	for part := range strings.SplitSeq(name, "/") {
		prefix = path.Join(prefix, part)
		if err := root.Mkdir(prefix, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		info, err := root.Lstat(prefix)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("artifact parent must be a real directory")
		}
	}
	return nil
}

func writeNew(root *os.Root, name string, data []byte) error {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}
