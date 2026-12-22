package artifacts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestOutputValidationFailuresAreAtomic(t *testing.T) {
	for _, tc := range []struct {
		name     string
		file     bool
		baseline string
		text     Text
		want     OutputError
	}{
		{"missing", true, "", Text{}, OutputMissing},
		{"empty", false, "", Text{Value: " \t"}, OutputEmpty},
		{"truncated", false, "", Text{Value: "private", Truncated: true}, OutputTruncated},
		{"too large", false, "", Text{Value: strings.Repeat("x", 65)}, OutputTooLarge},
		{"unchanged", true, "same", Text{}, OutputUnchanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, workspace := t.TempDir(), t.TempDir()
			s, err := Open(dir, 64)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}
			out := workflow.Output{Source: workflow.FinalResponse, Filename: "second", Required: true}
			if tc.file {
				out.Source, out.Path = workflow.File, "private.txt"
			}
			if tc.baseline != "" {
				if err := os.WriteFile(filepath.Join(workspace, out.Path), []byte(tc.baseline), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := s.Begin(executor.Attempt{Key: key, Workspace: workspace}, map[string]workflow.Output{"a": {Source: workflow.Stdout, Filename: "first", Required: true}, "z": out})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			meta, err := c.Publish(Input{Stdout: Text{Value: "ok"}, FinalResponse: tc.text})
			if err != tc.want || len(meta) != 0 {
				t.Fatalf("got %v, metadata %v", err, meta)
			}
			if _, err := s.root.Lstat(attemptDir(key)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("published directory: %v", err)
			}
		})
	}
}

func TestOutputReadErrorsRemainUnclassified(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	s, err := Open(dir, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}
	c, err := s.Begin(executor.Attempt{Key: key, Workspace: workspace}, map[string]workflow.Output{"x": {Source: workflow.File, Path: "dir", Filename: "out", Required: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := os.Mkdir(filepath.Join(workspace, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = c.Publish(Input{})
	var validation OutputError
	if err == nil || errors.As(err, &validation) {
		t.Fatalf("I/O error classified as output failure: %v", err)
	}
}

func TestOutputStoreErrorsRemainUnclassified(t *testing.T) {
	for _, mode := range []string{"write", "root"} {
		t.Run(mode, func(t *testing.T) {
			s, err := Open(t.TempDir(), 64)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}
			outputs := map[string]workflow.Output{"a": {Source: workflow.Stdout, Filename: "file"}, "b": {Source: workflow.Stdout, Filename: "file/child"}}
			c, err := s.Begin(executor.Attempt{Key: key, Workspace: t.TempDir()}, outputs)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if mode == "root" {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			_, err = c.Publish(Input{Stdout: Text{Value: "ok"}})
			var validation OutputError
			if err == nil || errors.As(err, &validation) {
				t.Fatalf("store failure classified as output validation: %v", err)
			}
		})
	}
}

func TestOutputFileSizeClassificationByBoundary(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	s, err := Open(dir, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}
	attempt := executor.Attempt{Key: key, Workspace: workspace}
	outputs := map[string]workflow.Output{"result": {Source: workflow.File, Path: "result", Filename: "result", Required: true}}
	c, err := s.Begin(attempt, outputs)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := os.WriteFile(filepath.Join(workspace, "result"), []byte("123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Publish(Input{}); err != OutputTooLarge {
		t.Fatalf("oversized output: %v", err)
	}
	if _, err := s.root.Lstat(attemptDir(key)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("published directory: %v", err)
	}
	var output OutputError
	if _, err := s.Begin(attempt, outputs); err == nil || errors.As(err, &output) {
		t.Fatalf("baseline classified: %v", err)
	}
	key.AttemptID = "stored"
	c2, err := s.Begin(executor.Attempt{Key: key, Workspace: workspace}, map[string]workflow.Output{"text": {Source: workflow.Stdout, Filename: "result", Required: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	meta, err := c2.Publish(Input{Stdout: Text{Value: "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, attemptDir(key), "result"), []byte("123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = s.Read(meta[0])
	if err == nil || errors.As(err, &output) {
		t.Fatalf("damaged store classified as output error: %v", err)
	}
}

func TestOutputFailureRequiresExactError(t *testing.T) {
	for _, err := range []error{errors.Join(OutputEmpty, errors.New("log failure")), fmt.Errorf("wrapped: %w", OutputEmpty), OutputError("unknown")} {
		if _, ok := OutputFailure(err); ok {
			t.Fatalf("non-exact failure accepted: %v", err)
		}
	}
	if reason, ok := OutputFailure(OutputEmpty); !ok || reason != "empty output" {
		t.Fatalf("exact failure: %q %v", reason, ok)
	}
}
