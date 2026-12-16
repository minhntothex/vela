package artifacts_test

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func setup(t *testing.T) (*artifacts.Store, executor.Attempt) {
	t.Helper()
	store, err := artifacts.Open(t.TempDir(), 64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store, executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "one"},
		Workspace: t.TempDir(),
	}
}

func begin(t *testing.T, store *artifacts.Store, attempt executor.Attempt, outputs map[string]workflow.Output) *artifacts.Capture {
	t.Helper()
	capture, err := store.Begin(attempt, outputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { capture.Close() })
	return capture
}

func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func fileOutput(required bool) workflow.Output {
	return workflow.Output{Source: workflow.File, Filename: "files/result.txt", Path: "result.txt", Required: required}
}

func TestPublishAllSources(t *testing.T) {
	store, attempt := setup(t)
	outputs := map[string]workflow.Output{
		"plan": {Source: workflow.FinalResponse, Filename: "plan.md", Required: true},
		"log":  {Source: workflow.Stdout, Filename: "run.txt", Required: true},
		"file": fileOutput(true),
	}
	file := filepath.Join(attempt.Workspace, "result.txt")
	write(t, file, "old")
	capture := begin(t, store, attempt, outputs)
	delete(outputs, "plan") // The capture owns the original declarations.
	write(t, file, "new")
	input := artifacts.Input{
		FinalResponse: artifacts.Text{Value: " {{ inputs.literal }}\r\nΔ "},
		Stdout:        artifacts.Text{Value: "done\n"},
	}
	metadata, err := capture.Publish(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata) != 3 {
		t.Fatalf("got %d artifacts", len(metadata))
	}
	for i, want := range []struct {
		name, content string
		source        workflow.OutputSource
	}{
		{"file", "new", workflow.File},
		{"log", input.Stdout.Value, workflow.Stdout},
		{"plan", input.FinalResponse.Value, workflow.FinalResponse},
	} {
		meta := metadata[i]
		if meta.Name != want.name || meta.Key != attempt.Key || meta.Source != want.source ||
			meta.Size != int64(len(want.content)) || meta.SHA256 != sha256.Sum256([]byte(want.content)) {
			t.Fatalf("incorrect metadata: %+v", meta)
		}
		data, err := store.Read(meta)
		if err != nil || string(data) != want.content {
			t.Fatalf("read = %q, %v", data, err)
		}
		path, err := store.Path(meta)
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(path) || filepath.Base(path) != filepath.Base(meta.Filename) {
			t.Fatal("invalid artifact path")
		}
	}
	write(t, file, "later edit")
	if got, err := store.Read(metadata[0]); err != nil || string(got) != "new" {
		t.Fatalf("workspace edit changed stored artifact: %q, %v", got, err)
	}
	if _, err := capture.Publish(input); err == nil {
		t.Fatal("published attempt could be overwritten")
	}
}

func TestInvalidOutputCannotPublishPartOfBatch(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		out        workflow.Output
		value      artifacts.Text
	}{
		{"missing required file", "", fileOutput(true), artifacts.Text{}},
		{"blank required file", " \t\n", fileOutput(true), artifacts.Text{}},
		{"oversized file", string(make([]byte, 65)), fileOutput(true), artifacts.Text{}},
		{"blank final", "", workflow.Output{Source: workflow.FinalResponse, Filename: "result", Required: true}, artifacts.Text{Value: " \t"}},
		{"truncated final", "", workflow.Output{Source: workflow.FinalResponse, Filename: "result"}, artifacts.Text{Value: "text", Truncated: true}},
		{"truncated stdout", "", workflow.Output{Source: workflow.Stdout, Filename: "result"}, artifacts.Text{Value: "text", Truncated: true}},
		{"oversized stdout", "", workflow.Output{Source: workflow.Stdout, Filename: "result"}, artifacts.Text{Value: string(make([]byte, 65))}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, attempt := setup(t)
			outputs := map[string]workflow.Output{
				"a": {Source: workflow.Stdout, Filename: "first.txt", Required: true},
				"z": tc.out,
			}
			if tc.out.Source == workflow.Stdout {
				outputs["a"] = workflow.Output{Source: workflow.FinalResponse, Filename: "first.txt", Required: true}
			}
			capture := begin(t, store, attempt, outputs)
			if tc.file != "" {
				write(t, filepath.Join(attempt.Workspace, "result.txt"), tc.file)
			}
			input := artifacts.Input{FinalResponse: artifacts.Text{Value: "valid"}, Stdout: artifacts.Text{Value: "valid"}}
			if tc.out.Source == workflow.Stdout {
				input.Stdout = tc.value
			} else if tc.out.Source == workflow.FinalResponse {
				input.FinalResponse = tc.value
			}
			if meta, err := capture.Publish(input); err == nil || len(meta) != 0 {
				t.Fatalf("invalid output published: %v", err)
			}
			source := outputs["a"].Source
			if _, err := store.Read(artifacts.Metadata{Key: attempt.Key, Name: "a", Source: source,
				Filename: "first.txt", Size: 5, SHA256: sha256.Sum256([]byte("valid"))}); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("valid prefix became visible or got unexpected read error: %v", err)
			}
		})
	}
}

func TestWorkspaceFreshnessAndContainment(t *testing.T) {
	for _, mode := range []string{"unchanged", "same bytes rewritten", "outside file", "outside directory", "fifo", "inside link", "optional absent"} {
		t.Run(mode, func(t *testing.T) {
			store, attempt := setup(t)
			source := filepath.Join(attempt.Workspace, "result.txt")
			if mode == "unchanged" || mode == "same bytes rewritten" {
				write(t, source, "old")
			}
			output := fileOutput(mode != "optional absent")
			if mode == "outside directory" {
				output.Path = "linked/result.txt"
			}
			capture := begin(t, store, attempt, map[string]workflow.Output{"file": output})
			outside := t.TempDir()
			write(t, filepath.Join(outside, "result.txt"), "outside")
			switch mode {
			case "same bytes rewritten":
				write(t, source, "old")
			case "outside file":
				if err := os.Symlink(filepath.Join(outside, "result.txt"), source); err != nil {
					t.Fatal(err)
				}
			case "outside directory":
				target, err := filepath.Rel(attempt.Workspace, outside)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(attempt.Workspace, "linked")); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(source, 0600); err != nil {
					t.Fatal(err)
				}
			case "inside link":
				write(t, filepath.Join(attempt.Workspace, "local.txt"), "inside")
				if err := os.Symlink("local.txt", source); err != nil {
					t.Fatal(err)
				}
			}
			meta, err := capture.Publish(artifacts.Input{})
			switch mode {
			case "inside link":
				if err != nil || len(meta) != 1 {
					t.Fatalf("contained file not captured: %v", err)
				}
			case "optional absent":
				if err != nil || len(meta) != 0 {
					t.Fatalf("missing optional output: %v", err)
				}
			default:
				if err == nil || len(meta) != 0 {
					t.Fatal("unsafe workspace output accepted")
				}
			}
		})
	}
}

func TestReadRejectsChangedMissingAndAliasedFiles(t *testing.T) {
	store, attempt := setup(t)
	output := map[string]workflow.Output{"answer": {Source: workflow.FinalResponse, Filename: "answer.md", Required: true}}
	publish := func(a executor.Attempt) artifacts.Metadata {
		t.Helper()
		meta, err := begin(t, store, a, output).Publish(artifacts.Input{FinalResponse: artifacts.Text{Value: "same"}})
		if err != nil || len(meta) != 1 {
			t.Fatalf("publish: %v", err)
		}
		return meta[0]
	}
	first := publish(attempt)
	attempt.Key.AttemptID = "ONE"
	second := publish(attempt)
	p1, err := store.Path(first)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := store.Path(second)
	if err != nil || p1 == p2 {
		t.Fatalf("attempts not isolated: %v", err)
	}
	write(t, p1, "diff") // Same size, different hash.
	if _, err := store.Read(first); err == nil {
		t.Fatal("changed artifact accepted")
	}
	if _, err := store.Read(second); err != nil {
		t.Fatal(err)
	}
	unpublished := second
	unpublished.Key.AttemptID = "three"
	if _, err := store.Read(unpublished); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unpublished attempt must not fall back to earlier output: %v", err)
	}
	if err := os.Remove(p1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(first); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing artifact error = %v", err)
	}
	target, err := filepath.Rel(filepath.Dir(p1), p2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Path(first); err == nil {
		t.Fatal("symlink to another attempt passed verification")
	}
}

func publishPathFixture(t *testing.T, store *artifacts.Store) artifacts.Metadata {
	t.Helper()
	attempt := executor.Attempt{
		Key:       executor.AttemptKey{RunID: "run", StepID: "path", AttemptID: "one"},
		Workspace: t.TempDir(),
	}
	capture := begin(t, store, attempt, map[string]workflow.Output{
		"answer": {Source: workflow.FinalResponse, Filename: "answer.md", Required: true},
	})
	meta, err := capture.Publish(artifacts.Input{FinalResponse: artifacts.Text{Value: "right"}})
	if err != nil || len(meta) != 1 {
		t.Fatalf("publish path fixture: %v", err)
	}
	return meta[0]
}

func TestPathMatchesVerifiedFile(t *testing.T) {
	for _, mode := range []string{"normal", "replaced root", "symlink then parent"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "data")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			openPath := dir
			if mode == "symlink then parent" {
				dir = filepath.Join(base, "nested", "data")
				for _, name := range []string{dir, filepath.Join(base, "nested", "sub")} {
					if err := os.MkdirAll(name, 0700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink("nested/sub", filepath.Join(base, "alias")); err != nil {
					t.Fatal(err)
				}
				openPath = base + "/alias/../data"
			}
			store, err := artifacts.Open(openPath, 64)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			meta := publishPathFixture(t, store)
			if mode == "replaced root" {
				original, err := store.Path(meta)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(dir, filepath.Join(base, "moved")); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(original), 0700); err != nil {
					t.Fatal(err)
				}
				write(t, original, "wrong")
				if got, err := store.Read(meta); err != nil || string(got) != "right" {
					t.Fatalf("rooted read should still verify the original file: %q, %v", got, err)
				}
				if name, err := store.Path(meta); err == nil || name != "" {
					t.Fatal("replacement path was accepted")
				}
				// Content alone does not establish that the pathname names the same file.
				write(t, original, "right")
				if name, err := store.Path(meta); err == nil || name != "" {
					t.Fatal("same-content replacement path was accepted")
				}
				return
			}
			name, err := store.Path(meta)
			if err != nil || !filepath.IsAbs(name) {
				t.Fatalf("expected verified absolute path, got %q, %v", name, err)
			}
			expectedDir, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(expectedDir, name)
			if err != nil || !filepath.IsLocal(relative) {
				t.Fatalf("returned path escaped the directory selected by the original spelling: %q", name)
			}
			data, err := os.ReadFile(name)
			if err != nil || string(data) != "right" {
				t.Fatalf("returned path did not open verified bytes: %q, %v", data, err)
			}
		})
	}
}

func TestMetadataReopensStore(t *testing.T) {
	dir := t.TempDir()
	store, err := artifacts.Open(dir, 64)
	if err != nil {
		t.Fatal(err)
	}
	attempt := executor.Attempt{
		Key:       executor.AttemptKey{RunID: "r", StepID: "s", AttemptID: "a"},
		Workspace: t.TempDir(),
	}
	capture := begin(t, store, attempt, map[string]workflow.Output{
		"answer": {Source: workflow.FinalResponse, Filename: "answer", Required: true},
	})
	data := string(make([]byte, 63)) + "x"
	meta, err := capture.Publish(artifacts.Input{FinalResponse: artifacts.Text{Value: data}})
	if err != nil || len(meta) != 1 {
		t.Fatalf("publish exact byte limit: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := artifacts.Open(dir, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Read(meta[0]); err != nil || string(got) != data {
		t.Fatalf("reopen and verify failed: %v", err)
	}
}

func TestInvalidPaths(t *testing.T) {
	store, attempt := setup(t)
	for _, name := range []string{"../file", "/file", "a/../../file", "a/./file", "a\\file", "a:file"} {
		t.Run(name, func(t *testing.T) {
			for _, output := range []workflow.Output{
				{Source: workflow.Stdout, Filename: name},
				{Source: workflow.File, Filename: "file", Path: name},
			} {
				if _, err := store.Begin(attempt, map[string]workflow.Output{"file": output}); err == nil {
					t.Fatal("invalid path accepted")
				}
			}
		})
	}
}

func TestConcurrentPublishHasOneWinner(t *testing.T) {
	store, attempt := setup(t)
	capture := begin(t, store, attempt, map[string]workflow.Output{
		"answer": {Source: workflow.FinalResponse, Filename: "answer.md", Required: true},
	})
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := capture.Publish(artifacts.Input{FinalResponse: artifacts.Text{Value: "answer"}})
			done <- err
		}()
	}
	if errs := []error{<-done, <-done}; !slices.Contains(errs, nil) || (errs[0] == nil && errs[1] == nil) {
		t.Fatalf("expected one publication, got %v", errs)
	}
}
